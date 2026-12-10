package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

const tableInput = `{"kind":"kb-entry","schema_version":1,"id":"kb_01jd0000000000000000000001","type":"note","slug":"first-note","title":"The first note","tags":["web","xss"],"updated_at":"2026-11-28T12:00:00Z"}
not json at all
{"kind":"x-other","value":1}

{"kind":"kb-entry","schema_version":1,"id":"kb_01jd0000000000000000000002","type":"command","slug":"second","title":"Second","updated_at":"2026-11-29T08:00:00Z","x-extra":{"keep":true}}
{"kind":"problem","path":"up.jsonl","line":3,"rule":"upstream","level":"warning","message":"careful","command":"other"}
`

func TestTablePassesRecordsThroughOffATerminal(t *testing.T) {
	te := newTestEnv(t)
	te.stdin = strings.NewReader(tableInput)
	r := te.run("table")
	if r.code != ExitProblems {
		t.Fatalf("exit = %d, want 1 for the malformed line: %+v", r.code, r)
	}
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	inputLines := strings.Split(tableInput, "\n")
	// Good records byte for byte, in order, then the problem record.
	want := []string{inputLines[0], inputLines[2], inputLines[4], inputLines[5]}
	if len(lines) != 5 || strings.Join(lines[:4], "\n") != strings.Join(want, "\n") {
		t.Fatalf("stdout =\n%s", r.stdout)
	}
	if !strings.Contains(lines[4], `"kind":"problem"`) || !strings.Contains(lines[4], `"line":2`) || !strings.Contains(lines[4], `"command":"knowledgebase"`) {
		t.Fatalf("problem record = %s", lines[4])
	}
	if r.stderr != "knowledgebase: -:2: line is not a JSON object\n" {
		t.Fatalf("stderr = %q", r.stderr)
	}
	// Two runs give the same bytes.
	te.stdin = strings.NewReader(tableInput)
	if again := te.run("table"); again.stdout != r.stdout {
		t.Fatal("output differs between runs")
	}
}

func TestTableDrawsOnATerminal(t *testing.T) {
	te := newTestEnv(t)
	te.env.StdoutTTY, te.env.StderrTTY = true, true
	te.vars["NO_COLOR"] = "1"
	te.stdin = strings.NewReader(tableInput)
	r := te.run("table")
	if r.code != ExitProblems {
		t.Fatalf("exit = %d", r.code)
	}
	for _, want := range []string{"╭", "TYPE", "SLUG", "first-note", "web, xss", "2026-11-28", "2 entries", `{"kind":"x-other","value":1}`} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("table lacks %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "\x1b[") {
		t.Fatal("NO_COLOR output has escape codes")
	}
	if strings.Contains(r.stdout, `"kind":"problem"`) {
		t.Fatal("a problem record was drawn on stdout")
	}
	for _, want := range []string{"error[input] line is not a JSON object\n  --> -:2\n\n", "warning[upstream] careful\n  --> up.jsonl:3\n\n", "1 error, 1 warning\n"} {
		if !strings.Contains(r.stderr, want) {
			t.Fatalf("stderr lacks %q:\n%s", want, r.stderr)
		}
	}
	// --json keeps records on a terminal.
	te.stdin = strings.NewReader(tableInput)
	if r := te.run("table", "--json"); strings.Contains(r.stdout, "╭") || !strings.HasPrefix(r.stdout, `{"kind":"kb-entry"`) {
		t.Fatalf("--json on a terminal = %s", r.stdout)
	}
	// Colour when allowed.
	delete(te.vars, "NO_COLOR")
	te.stdin = strings.NewReader(tableInput)
	if r := te.run("table"); !strings.Contains(r.stdout, "\x1b[90m") || !strings.Contains(r.stdout, "\x1b[1m") {
		t.Fatal("no colour on a terminal")
	}
	te.vars["TERM"] = "dumb"
	te.stdin = strings.NewReader(tableInput)
	if r := te.run("table"); strings.Contains(r.stdout, "\x1b[") {
		t.Fatal("TERM=dumb output has escape codes")
	}
}

func TestTableFilesAndTerminalStdin(t *testing.T) {
	te := newTestEnv(t)
	te.env.StdinTTY = true
	r := te.run("table")
	if r.code != ExitUsage || !strings.Contains(r.stderr, "no input") {
		t.Fatalf("terminal stdin = %+v", r)
	}
	path := te.writeFile(filepath.Join(t.TempDir(), "in.jsonl"), `{"kind":"kb-key","name":"cve"}`+"\n", 0o600)
	r = te.run("table", path, filepath.Join(t.TempDir(), "missing.jsonl"))
	if r.code != ExitProblems || !strings.HasPrefix(r.stdout, `{"kind":"kb-key","name":"cve"}`) || !strings.Contains(r.stderr, "missing.jsonl") {
		t.Fatalf("files = %+v", r)
	}
	// An upstream error-level problem passes through without changing our exit.
	te.env.StdinTTY = false
	te.stdin = strings.NewReader(`{"kind":"problem","path":"-","rule":"x","level":"error","message":"bad"}` + "\n")
	if r := te.run("table"); r.code != ExitOK || !strings.Contains(r.stdout, `"message":"bad"`) || r.stderr != "" {
		t.Fatalf("upstream error = %+v", r)
	}
}

// epipeWriter fails like a pipe whose reader has gone, after some bytes.
type epipeWriter struct {
	room int
	buf  bytes.Buffer
}

func (w *epipeWriter) Write(p []byte) (int, error) {
	if w.room <= 0 {
		return 0, syscall.EPIPE
	}
	n := len(p)
	if n > w.room {
		n = w.room
	}
	w.buf.Write(p[:n])
	w.room -= n
	if n < len(p) {
		return n, syscall.EPIPE
	}
	return n, nil
}

func TestBrokenPipeIsQuiet(t *testing.T) {
	te := newTestEnv(t)
	var big strings.Builder
	for i := 0; i < 2000; i++ {
		big.WriteString(`{"kind":"kb-key","name":"key-` + strings.Repeat("x", 40) + `"}` + "\n")
	}
	w := &epipeWriter{room: 100}
	te.env.Stdout = w
	te.stdin = strings.NewReader(big.String())
	code := runWith(te, "table")
	if code != ExitOK || te.stderr.Len() != 0 {
		t.Fatalf("broken pipe: exit %d, stderr %q", code, te.stderr.String())
	}
	// A real pipe whose reader has closed gives EPIPE too.
	rd, wr, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	rd.Close()
	te.env.Stdout = wr
	te.stdin = strings.NewReader(big.String())
	if code := runWith(te, "table"); code != ExitOK || te.stderr.Len() != 0 {
		t.Fatalf("closed pipe: exit %d, stderr %q", code, te.stderr.String())
	}
	wr.Close()
	if !isBrokenPipe(syscall.EPIPE) || isBrokenPipe(errors.New("other")) {
		t.Fatal("isBrokenPipe")
	}
}

func runWith(te *testEnv, args ...string) int {
	te.stderr.Reset()
	te.env.Stdin = te.stdin
	return Run(t0(), te.env, args)
}

func TestDrawTableCutsAlignsAndCleans(t *testing.T) {
	st := Style{Width: 60}
	rows := [][]cell{
		{{text: "short"}, {text: strings.Repeat("long title ", 10)}, {text: "7"}},
		{{text: "日本語"}, {text: "wide"}, {text: "1234"}},
	}
	out := drawTable(st, []string{"NAME", "TITLE", "N"}, rows, []int{1}, []bool{false, false, true})
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if w := displayWidth(line); w > 60 {
			t.Fatalf("line is %d columns: %q", w, line)
		}
	}
	if !strings.Contains(out, "…") {
		t.Fatalf("nothing was cut:\n%s", out)
	}
	if !strings.Contains(out, "│    7 │") {
		t.Fatalf("numbers are not right-aligned:\n%s", out)
	}
	// Control characters from data never reach the terminal.
	tables := NewTables()
	tables.Add([]byte(`{"kind":"kb-key","name":"evil\u001b[31mred","title":"line\nbreak"}`))
	drawn := tables.Render(Style{})
	if strings.Contains(drawn, "\x1b") || strings.Contains(drawn, "line\nbreak") {
		t.Fatalf("control characters leaked: %q", drawn)
	}
	if got := cut("abcdef", 4); got != "abc…" {
		t.Fatalf("cut = %q", got)
	}
	if got := wrap("one two three four five", 9); got != "one two\nthree\nfour five" {
		t.Fatalf("wrap = %q", got)
	}
}

func TestDetailViews(t *testing.T) {
	entry := map[string]any{
		"kind": "kb-entry", "type": "report-finding", "slug": "reflected-xss", "title": "Reflected cross-site scripting",
		"tags": []any{"web", "xss"}, "keys": map[string]any{"cve": []any{"CVE-2024-0001"}, "nessus.plugin_id": []any{"11219"}},
		"links":   []any{map[string]any{"relation": "related", "target": "kb_01jd0000000000000000000002"}},
		"summary": "User input is reflected \x1b[2Jwithout encoding.",
	}
	view := EntryDetail(Style{Width: 80}, entry, "")
	for _, want := range []string{"Reflected cross-site scripting\n", "report-finding · reflected-xss · published", "tags: web, xss", "keys: cve CVE-2024-0001; nessus.plugin_id 11219", "links: related → kb_01jd0000000000000000000002", "User input is reflected"} {
		if !strings.Contains(view, want) {
			t.Fatalf("entry view lacks %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "\x1b") {
		t.Fatal("entry view kept an escape from data")
	}
	if rendered := EntryDetail(Style{}, entry, "# Rendered\n\nBody."); !strings.HasSuffix(rendered, "# Rendered\n\nBody.\n") {
		t.Fatalf("rendered document = %q", rendered)
	}
	change := map[string]any{
		"kind": "kb-change", "id": "chg_01jd0000000000000000000001", "status": "ready", "message": "Fix remediation wording",
		"author": map[string]any{"name": "laptop"}, "updated_at": "2026-11-28T12:04:11Z",
		"ops": []any{map[string]any{
			"op":     "set",
			"before": map[string]any{"type": "report-finding", "slug": "reflected-xss", "content": map[string]any{"remediation": "Validate input."}},
			"after":  map[string]any{"type": "report-finding", "slug": "reflected-xss", "content": map[string]any{"remediation": "Encode all output."}},
		}},
		"checks": []any{map[string]any{"name": "spell", "status": "passed"}, map[string]any{"name": "secrets", "status": "failed", "problems": []any{map[string]any{}}}},
	}
	view = ChangeDetail(Style{}, change)
	for _, want := range []string{"Change chg_01jd0000000000000000000001", "ready · laptop · 2026-11-28T12:04:11Z", `"Fix remediation wording"`,
		"set report-finding reflected-xss", "content.remediation", "- Validate input.", "+ Encode all output.", "spell", "passed", "1 problem"} {
		if !strings.Contains(view, want) {
			t.Fatalf("change view lacks %q:\n%s", want, view)
		}
	}
	colored := ChangeDetail(Style{Color: true}, change)
	if !strings.Contains(colored, "\x1b[32m+ Encode all output.") || !strings.Contains(colored, "\x1b[31m- Validate input.") {
		t.Fatalf("diff colours missing:\n%q", colored)
	}
}

func TestCleanEscapesWhatCouldDriveTheTerminal(t *testing.T) {
	// The bidirectional override and the escape are built at run time, so
	// this file holds no invisible characters.
	rlo, esc := string(rune(0x202e)), string(rune(0x1b))
	cases := map[string]string{
		"plain words":                "plain words",
		"red " + esc + "[31mtext":    `red \x1b[31mtext`,
		"bell\a and del\x7f":         `bell\x07 and del\x7f`,
		"c1 \u0085 next":             `c1 \x85 next`,
		"name" + rlo + "txt.exe":     `name\u202etxt.exe`,
		"bad \xff byte":              `bad \xff byte`,
		"two\nlines\tand\r\nmore\r!": "two lines and more !",
		"wide 日本語 stays":             "wide 日本語 stays",
		"sep" + string(rune(0x2028)): `sep\u2028`,
	}
	for in, want := range cases {
		if got := Clean(in); got != want {
			t.Errorf("Clean(%q) = %q, want %q", in, got, want)
		}
	}
	if got := cleanBlock("# Title\r\n\n\tcode " + esc + "[2J\r\nend\r"); got != "# Title\n\n\tcode \\x1b[2J\nend\\x0d" {
		t.Errorf("cleanBlock = %q", got)
	}
	if displayWidth("a"+string(rune(0x200b))+"b") != 2 || displayWidth("日本") != 4 {
		t.Error("displayWidth")
	}
}

func TestVerticalTablesOnePerRecord(t *testing.T) {
	tables := NewTables()
	tables.Add([]byte(`{"kind":"version","name":"knowledgebase","version":"1.0.0","schema_version":1}`))
	tables.Add([]byte(`{"kind":"version","name":"other` + "\\u001b[31m" + `","version":"2.0.0","schema_version":1}`))
	out := tables.Render(Style{})
	if strings.Count(out, "╭") != 2 {
		t.Fatalf("two version records should be two tables:\n%s", out)
	}
	if strings.Contains(out, "\x1b") || !strings.Contains(out, `other\x1b[31m`) {
		t.Fatalf("a vertical value was not cleaned:\n%q", out)
	}
	// Members show in the record's own order, not name order.
	if strings.Index(out, "name") > strings.Index(out, "version ") {
		t.Fatalf("member order lost:\n%s", out)
	}
}

func TestTableTakesStdinOnce(t *testing.T) {
	te := newTestEnv(t)
	if r := te.run("table", "-", "-"); r.code != ExitUsage || !strings.Contains(r.stderr, "may be given once") {
		t.Fatalf("table - - = %+v", r)
	}
}

func TestDetailViewsKeepTheirColours(t *testing.T) {
	st := Style{Color: true}
	entry := map[string]any{"kind": "kb-entry", "type": "note", "slug": "a-note", "title": "A note", "status": "pending"}
	view := EntryDetail(st, entry, "")
	if !strings.Contains(view, "note\x1b[2m · \x1b[0ma-note\x1b[2m · \x1b[0m\x1b[34mpending\x1b[0m") {
		t.Fatalf("entry meta lost its colours:\n%q", view)
	}
	change := map[string]any{"kind": "kb-change", "id": "chg_x", "status": "blocked", "checks": []any{
		map[string]any{"name": "spell", "status": "passed"}, map[string]any{"name": "secrets", "status": "failed"},
	}}
	view = ChangeDetail(st, change)
	for _, want := range []string{"\x1b[33mblocked\x1b[0m", "\x1b[32mpassed\x1b[0m    ", "\x1b[31mfailed\x1b[0m    "} {
		if !strings.Contains(view, want) {
			t.Fatalf("change view lacks %q:\n%q", want, view)
		}
	}
	if strings.Contains(view, `\x1b`) {
		t.Fatalf("a styled part was cleaned as data:\n%q", view)
	}
}

func t0() context.Context { return context.Background() }
