package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/jsonl"
)

// matchInput is hand-written nessus-result records: two hosts for one
// plugin, two other plugins, a missing plugin and a repeated first record.
const matchInput = `{"kind":"nessus-result","plugin_id":11219,"host":{"fqdn":"app.example.test","ip":"192.0.2.10"},"port":443,"protocol":"tcp"}
{"kind":"nessus-result","plugin_id":11219,"host":{"fqdn":"app2.example.test","ip":"192.0.2.11"},"port":443,"protocol":"tcp"}
{"kind":"nessus-result","plugin_id":57608,"host":{"name":"dc.example.test","ip":"192.0.2.20"},"port":445,"protocol":"tcp"}
{"kind":"nessus-result","plugin_id":104743,"host":{"fqdn":"web.example.test","ip":"192.0.2.30"},"port":443,"protocol":"tcp"}
{"kind":"nessus-result","plugin_id":99999,"host":{"fqdn":"stale.example.test","ip":"192.0.2.99"},"port":443,"protocol":"tcp"}
{"kind":"nessus-result","plugin_id":11219,"host":{"fqdn":"app.example.test","ip":"192.0.2.10"},"port":443,"protocol":"tcp"}
`

func matchFinding(t *testing.T, out string) []map[string]any {
	t.Helper()
	var findings []map[string]any
	for _, rec := range records(t, out) {
		if rec["kind"] == "finding" {
			findings = append(findings, rec)
		}
	}
	return findings
}

func findingTargets(t *testing.T, finding map[string]any) []string {
	t.Helper()
	var out []string
	for _, raw := range finding["targets"].([]any) {
		target := raw.(map[string]any)
		host, _ := target["host"].(string)
		if port, ok := target["port"]; ok {
			host += ":" + render(port)
		}
		out = append(out, host)
	}
	return out
}

func TestMatchEmitFinding(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	te.stdin = strings.NewReader(matchInput)

	r := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding")
	findings := matchFinding(t, r.stdout)
	if len(findings) != 3 {
		t.Fatalf("findings = %d\n%s", len(findings), r.stdout)
	}
	first := findings[0]
	if first["title"] != "Reflected cross-site scripting" || first["severity"] != "high" {
		t.Fatalf("first finding = %v", first)
	}
	targets := findingTargets(t, first)
	if strings.Join(targets, ",") != "app.example.test:443,app2.example.test:443,app.example.test:443" {
		t.Fatalf("targets = %v", targets)
	}
	sections := first["sections"].(map[string]any)
	if sections["remediation"] != "How to remediate reflected cross-site scripting." {
		t.Fatalf("sections = %v", sections)
	}
	xkb := first["x-kb"].(map[string]any)
	if xkb["slug"] != "reflected-xss" || xkb["id"] != entryID(1) {
		t.Fatalf("x-kb = %v", xkb)
	}
	if got := findingTargets(t, findings[1]); strings.Join(got, ",") != "192.0.2.20:445" {
		t.Fatalf("SMB targets = %v", got)
	}
	if got := findingTargets(t, findings[2]); strings.Join(got, ",") != "web.example.test:443" {
		t.Fatalf("TLS targets = %v", got)
	}
	if !strings.Contains(r.stderr, "knowledgebase: 1 value had no entry") {
		t.Fatalf("summary = %q", r.stderr)
	}

	// --dedupe drops the repeated record, so one target fewer.
	te.stdin = strings.NewReader(matchInput)
	r = mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding", "--dedupe")
	if targets := findingTargets(t, matchFinding(t, r.stdout)[0]); strings.Join(targets, ",") != "app.example.test:443,app2.example.test:443" {
		t.Fatalf("deduped targets = %v", targets)
	}

	// The entry record carries the matched values.
	te.stdin = strings.NewReader(matchInput)
	r = mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding")
	entries := records(t, r.stdout)
	if len(entries) != 3 || entries[0]["kind"] != "kb-entry" {
		t.Fatalf("entry records = %v", entries)
	}
	matched, _ := entries[0]["matched"].([]any)
	if len(matched) != 1 || matched[0] != "11219" {
		t.Fatalf("matched = %v", matched)
	}
	if entries[0]["status"] != "published" {
		t.Fatalf("status = %v", entries[0]["status"])
	}
}

func TestMatchMissingModes(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	te.stdin = strings.NewReader(matchInput)

	te.stdin = strings.NewReader(matchInput)
	r := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--report-missing", "--emit", "finding")
	all := records(t, r.stdout)
	if len(all) != 4 || all[3]["kind"] != "problem" || all[3]["rule"] != "no-entry" {
		t.Fatalf("report-missing records = %v", all)
	}
	if all[3]["level"] != "warning" || all[3]["line"] != float64(5) {
		t.Fatalf("missing warning = %v", all[3])
	}
	if !strings.Contains(r.stderr, "warning: no report-finding for nessus.plugin_id 99999") {
		t.Fatalf("missing warning stderr = %q", r.stderr)
	}

	te.stdin = strings.NewReader(matchInput)
	r = te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding", "--require-all")
	if r.code != ExitProblems {
		t.Fatalf("require-all = %+v", r)
	}
	if all := records(t, r.stdout); all[len(all)-1]["level"] != "error" {
		t.Fatalf("require-all problem = %v", all[len(all)-1])
	}

	// --quiet drops the summary and warnings, not errors.
	te.stdin = strings.NewReader(matchInput)
	r = mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--quiet")
	if r.stderr != "" {
		t.Fatalf("quiet stderr = %q", r.stderr)
	}
	te.stdin = strings.NewReader(matchInput)
	r = te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding", "--require-all", "--quiet")
	if r.code != ExitProblems || !strings.Contains(r.stderr, "no report-finding") {
		t.Fatalf("quiet require-all = %+v", r)
	}
}

func TestMatchValues(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	te.stdin = strings.NewReader("11219\n57608\n99999\n")
	r := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding")
	findings := matchFinding(t, r.stdout)
	if len(findings) != 2 {
		t.Fatalf("values findings = %d\n%s", len(findings), r.stdout)
	}
	for _, finding := range findings {
		if targets, _ := finding["targets"].([]any); len(targets) != 0 {
			t.Fatalf("a bare value produced targets: %v", targets)
		}
	}
	if !strings.Contains(r.stderr, "targets and other record context are empty") {
		t.Fatalf("bare-values note = %q", r.stderr)
	}
	if !strings.Contains(r.stderr, "1 value had no entry") {
		t.Fatalf("values summary = %q", r.stderr)
	}

	// A JSON scalar line (as jq without -r writes) is decoded.
	te.stdin = strings.NewReader("\"11219\"\n")
	if r := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding"); len(records(t, r.stdout)) != 1 {
		t.Fatalf("quoted value = %s", r.stdout)
	}
}

func TestMatchProblems(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)

	// A malformed record is a problem; the others still come out.
	te.stdin = strings.NewReader(matchInput + "not a record\n")
	r := te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding")
	if r.code != ExitProblems || !strings.Contains(r.stderr, "-:7") {
		t.Fatalf("malformed line = %+v", r)
	}
	// A non-scalar value is a key problem.
	te.stdin = strings.NewReader(`{"plugin_id":[11219]}` + "\n")
	r = te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "key", "is an array") {
		t.Fatalf("non-scalar = %+v", r)
	}
	// A bad pattern is a key problem; a valid record still emits.
	te.stdin = strings.NewReader(`{"plugin_id":"abc"}` + "\n" +
		`{"plugin_id":11219,"host":{"fqdn":"app.example.test"},"port":443,"protocol":"tcp"}` + "\n")
	r = te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "key", "does not match") {
		t.Fatalf("pattern = %+v", r)
	}
	if findings := matchFinding(t, r.stdout); len(findings) != 1 {
		t.Fatalf("pattern good record = %v", findings)
	}
	// An empty value is a warning, not a failure, and --strict makes it one.
	te.stdin = strings.NewReader(`{"plugin_id":null}` + "\n")
	r = mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding")
	if !hasProblem(records(t, r.stdout), "key", "skipped") {
		t.Fatalf("empty = %+v", r)
	}
	te.stdin = strings.NewReader(`{"plugin_id":null}` + "\n")
	r = te.run("--strict", "match", "--key", "nessus.plugin_id", "--type", "report-finding")
	if r.code != ExitProblems {
		t.Fatalf("strict empty = %+v", r)
	}
	// An unknown key or type is exit 1, before reading.
	if r := te.run("match", "--key", "no.such_key", "--type", "report-finding"); r.code != ExitProblems {
		t.Fatalf("unknown key = %+v", r)
	}
	if r := te.run("match", "--key", "nessus.plugin_id", "--type", "no-such-type"); r.code != ExitProblems {
		t.Fatalf("unknown type = %+v", r)
	}
	// A missing emit is a render problem.
	te.stdin = strings.NewReader("11219\n")
	r = te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "nope")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "render", "no emit") {
		t.Fatalf("missing emit = %+v", r)
	}
}

func TestMatchPassesUpstreamProblems(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)

	// Keep the original bytes, including whitespace, escapes and extensions.
	// The plugin_id must not turn the problem into another matched input.
	errorProblem := `  {"kind":"problem","path":"scan.nessus","line":7,"rule":"xml","level":"error","message":"truncated","command":"scanparse","plugin_id":57608,"x-detail":{"n":1e4,"text":"\u003c"}}  `
	warningProblem := `{"kind":"problem","path":"scan.nessus","rule":"upstream","level":"warning","message":"careful","command":"scanparse","x-unknown":[1,2]}`
	record := `{"kind":"nessus-result","plugin_id":11219,"host":{"fqdn":"app.example.test"},"port":443,"protocol":"tcp"}`

	tests := []struct {
		name, input, mode string
		target            string
	}{
		{"records detected", record + "\n" + errorProblem + "\n", "", "app.example.test:443"},
		{"records forced, problem first", errorProblem + "\n" + record + "\n", "records", "app.example.test:443"},
		{"values detected", "11219\n" + errorProblem + "\n", "", ""},
		{"values detected, problem first", errorProblem + "\n11219\n", "", ""},
		{"values forced", errorProblem + "\n11219\n", "values", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// Identical problems must not be lost to --dedupe; --quiet and
			// --strict must not change what is passed through or the exit.
			te.stdin = strings.NewReader(tc.input + warningProblem + "\n" + errorProblem + "\n")
			args := []string{"--strict", "match", "--key", "nessus.plugin_id", "--type", "report-finding",
				"--emit", "finding", "--dedupe", "--quiet"}
			if tc.mode != "" {
				args = append(args, "--input", tc.mode)
			}
			r := mustRun(t, te, ExitOK, args...)
			lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
			if len(lines) != 4 {
				t.Fatalf("want one finding and three problems, got %d lines:\n%s", len(lines), r.stdout)
			}
			finding := matchFinding(t, lines[0]+"\n")
			if len(finding) != 1 || finding[0]["title"] != "Reflected cross-site scripting" {
				t.Fatalf("first output is not the matched finding: %s", lines[0])
			}
			if got := strings.Join(findingTargets(t, finding[0]), ","); got != tc.target {
				t.Fatalf("finding targets = %q, want %q", got, tc.target)
			}
			want := []string{errorProblem, warningProblem, errorProblem}
			for i := range want {
				if lines[i+1] != want[i] {
					t.Errorf("problem %d = %q, want %q", i, lines[i+1], want[i])
				}
			}
			if r.stderr != "" {
				t.Fatalf("upstream problems produced knowledgebase diagnostics: %q", r.stderr)
			}
		})
	}

	te.stdin = strings.NewReader(errorProblem + "\n" + warningProblem + "\n")
	r := mustRun(t, te, ExitOK, "--strict", "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--quiet")
	if want := errorProblem + "\n" + warningProblem + "\n"; r.stdout != want || r.stderr != "" {
		t.Fatalf("problems-only output = %+v, want %q and no diagnostics", r, want)
	}
}

func TestMatchUpstreamProblemsAndOwnFailures(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	upstream := `{"kind":"problem","path":"scan.nessus","rule":"xml","level":"error","message":"truncated","command":"scanparse","x-detail":{"offset":123}}`
	good := `{"plugin_id":11219,"host":{"fqdn":"app.example.test"},"port":443,"protocol":"tcp"}`

	// An upstream error does not hide a genuine malformed-input failure.
	te.stdin = strings.NewReader(good + "\n" + upstream + "\nnot a record\n")
	r := te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding", "--quiet")
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if r.code != ExitProblems || len(lines) != 3 || lines[1] != upstream ||
		!hasProblem(records(t, lines[2]+"\n"), "input", "not a JSON object") {
		t.Fatalf("own input failure = %+v", r)
	}

	// --strict still applies to knowledgebase's own warnings.
	te.stdin = strings.NewReader(good + "\n" + upstream + "\n" + `{"plugin_id":null}` + "\n")
	r = te.run("--strict", "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--quiet")
	lines = strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if r.code != ExitProblems || len(lines) != 3 || lines[1] != upstream ||
		!hasProblem(records(t, lines[2]+"\n"), "key", "skipped") {
		t.Fatalf("strict own warning = %+v", r)
	}

	// Problems already read must survive a later failure to look up values.
	k.failWith(func(r *http.Request) bool { return r.URL.Path == "/api/v1/lookup" })
	te.stdin = strings.NewReader(good + "\n" + upstream + "\n")
	r = te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding", "--quiet")
	if r.code == ExitOK || !strings.Contains(r.stdout, upstream+"\n") {
		t.Fatalf("lookup failure lost upstream problem = %+v", r)
	}
}

func TestMatchLargeStream(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	problem := ` {"kind":"problem","rule":"scan","level":"error","message":"truncated","x-info":1} `
	line := `{"plugin_id":11219,"host":{"fqdn":"app.example.test"},"unused":"` + strings.Repeat("x", 2000) + `"}` + "\n"
	const n = 9000
	if len(line)*n <= jsonl.MaxLine {
		t.Fatal("test input is not larger than the old total limit")
	}
	te.stdin = io.MultiReader(strings.NewReader(problem+"\n"), strings.NewReader(strings.Repeat(line, n)), strings.NewReader(problem+"\n"))
	r := te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding", "--quiet")
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if r.code != ExitOK || len(lines) != 3 || lines[1] != problem || lines[2] != problem {
		t.Fatalf("large stream: code=%d output lines=%d stderr=%q", r.code, len(lines), r.stderr)
	}
	findings := matchFinding(t, lines[0]+"\n")
	if len(findings) != 1 || len(findingTargets(t, findings[0])) != n {
		t.Fatalf("large stream lost input contexts")
	}
}

func TestMatchOversizedLinePreservesProblemsAndContinues(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	problem := ` {"kind":"problem","rule":"scan","level":"error","message":"truncated"} `
	good := `{"plugin_id":11219,"host":{"fqdn":"app.example.test"}}`
	atLimit := good + strings.Repeat(" ", jsonl.MaxLine-len(good))
	tooLong := strings.Repeat("x", jsonl.MaxLine+1)
	te.stdin = io.MultiReader(strings.NewReader(problem+"\n"+atLimit+"\r\n"+problem+"\n"),
		strings.NewReader(tooLong+"\n"), strings.NewReader(problem+"\n"+good))
	r := te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding", "--dedupe", "--quiet")
	recs := records(t, r.stdout)
	if r.code != ExitProblems || len(recs) != 5 || recs[0]["kind"] != "finding" ||
		recs[1]["rule"] != "scan" || recs[2]["rule"] != "scan" ||
		recs[3]["rule"] != "limit" || recs[3]["line"] != float64(4) || recs[4]["rule"] != "scan" {
		t.Fatalf("oversized line: code=%d records=%v stderr=%q", r.code, recs, r.stderr)
	}
	if n := len(findingTargets(t, recs[0])); n != 2 {
		t.Fatalf("got %d targets, want records before and after the oversized line", n)
	}
}

type matchReadError struct{}

func (matchReadError) Read([]byte) (int, error) { return 0, errors.New("test read failure") }

func TestMatchReadErrorPreservesPreviousProblems(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	problem := `{"kind":"problem","rule":"scan","level":"error","message":"truncated"}`
	te.stdin = io.MultiReader(strings.NewReader(problem+"\n11219\n"+problem+"\n"), matchReadError{})
	r := te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding", "--dedupe", "--quiet")
	recs := records(t, r.stdout)
	if r.code != ExitProblems || len(recs) != 4 || recs[0]["kind"] != "kb-entry" ||
		recs[1]["rule"] != "scan" || recs[2]["rule"] != "scan" || recs[3]["rule"] != "input" {
		t.Fatalf("read failure lost buffered records: %+v", r)
	}
}

func TestMatchProblemWithoutFinalNewline(t *testing.T) {
	k := newKBServer(t)
	te := k.clientEnv(t)
	problem := `{"kind":"problem","rule":"scan","level":"error","message":"truncated"} ` + "\r"
	te.stdin = strings.NewReader(problem)
	r := te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding", "--quiet")
	if r.code != ExitOK || r.stdout != problem+"\n" || r.stderr != "" {
		t.Fatalf("final problem lost bytes: code=%d stdout=%q stderr=%q", r.code, r.stdout, r.stderr)
	}
}

func TestMatchRetainsOnlyNeededInputFields(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields map[string]bool
		want   int
	}{
		{"selected", map[string]bool{"host": true}, 1},
		{"dynamic", nil, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			te := newTestEnv(t)
			te.env.Stdin = strings.NewReader(`{"plugin_id":"1","host":{"ip":"192.0.2.1"},"extra":"preserve if dynamic"}` + "\n")
			c := contextFor(te)
			groups, failed, code := c.readMatchInputs("", "plugin_id", &domain.KeyDef{Name: "plugin"}, nil, true, tc.fields)
			if failed || code != ExitOK || len(groups) != 1 || len(groups[0].inputs) != 1 {
				t.Fatalf("groups=%v failed=%t code=%d", groups, failed, code)
			}
			object := groups[0].inputs[0].(map[string]any)
			if len(object) != tc.want || object["host"] == nil {
				t.Fatalf("retained members = %v", object)
			}
		})
	}
}

func TestMatchDistinctValueLimit(t *testing.T) {
	te := newTestEnv(t)
	var input strings.Builder
	for i := 0; i <= matchMaxValues; i++ {
		fmt.Fprintf(&input, "%d\n", i)
	}
	problem := `{"kind":"problem","rule":"scan","level":"error","message":"truncated"}`
	input.WriteString(problem + "\n" + problem + "\n")
	te.env.Stdin = strings.NewReader(input.String())
	c := contextFor(te)
	_, failed, code := c.readMatchInputs("values", "", &domain.KeyDef{Name: "id"}, nil, false, nil)
	if err := c.Out.finish(); err != nil {
		t.Fatal(err)
	}
	recs := records(t, te.stdout.String())
	if !failed || code != ExitProblems || len(recs) != 3 ||
		recs[0]["rule"] != "limit" || recs[0]["line"] != float64(matchMaxValues+1) ||
		recs[1]["rule"] != "scan" || recs[2]["rule"] != "scan" {
		t.Fatalf("distinct limit: failed=%t code=%d output=%s", failed, code, te.stdout.String())
	}
}

func TestMatchProblemsAcrossSourcesAndOffline(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")

	errorProblem := `{"kind":"problem","path":"first","rule":"upstream","level":"error","message":"truncated","command":"scanner"}`
	warningProblem := `{"kind":"problem","path":"second","rule":"upstream","level":"warning","message":"careful","command":"scanner"}`
	first := te.writeFile(filepath.Join(te.vars["HOME"], "values.txt"), errorProblem+"\n11219\n", 0o600)
	second := te.writeFile(filepath.Join(te.vars["HOME"], "records.jsonl"),
		`{"plugin_id":57608,"host":{"ip":"192.0.2.20"},"port":445,"protocol":"tcp"}`+"\n"+warningProblem+"\n", 0o600)
	args := []string{"match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding",
		"--quiet", first, second}
	online := mustRun(t, te, ExitOK, args...)
	offline := mustRun(t, te, ExitOK, append([]string{"--offline"}, args...)...)
	if online.stdout != offline.stdout {
		t.Fatalf("online and offline output differ\nonline:\n%s\noffline:\n%s", online.stdout, offline.stdout)
	}
	lines := strings.Split(strings.TrimSuffix(online.stdout, "\n"), "\n")
	if len(lines) != 4 || lines[2] != errorProblem || lines[3] != warningProblem ||
		len(matchFinding(t, lines[0]+"\n"+lines[1]+"\n")) != 2 {
		t.Fatalf("source outputs = %s", online.stdout)
	}
}

func TestMatchProblemBeforeMissingInputPath(t *testing.T) {
	te := newTestEnv(t)
	problem := `{"kind":"problem","rule":"upstream","level":"error","message":"truncated","command":"scanner"}`
	te.env.Stdin = strings.NewReader(problem + "\n")
	c := contextFor(te)
	groups, failed, code := c.readMatchInputs("records", "", &domain.KeyDef{Name: "bare"}, nil, false, nil)
	if err := c.Out.finish(); err != nil {
		t.Fatal(err)
	}
	if code != ExitOK || failed || len(groups) != 0 || te.stdout.String() != problem+"\n" || te.stderr.Len() != 0 {
		t.Fatalf("problem without a key input path: code=%d failed=%t groups=%v stdout=%q stderr=%q",
			code, failed, groups, te.stdout.String(), te.stderr.String())
	}
}

func TestMatchChunksLookups(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	var lookups atomic.Int32
	k.failWith(func(r *http.Request) bool {
		if r.URL.Path == "/api/v1/lookup" {
			lookups.Add(1)
		}
		return false
	})
	defer k.failWith(nil)

	var input strings.Builder
	for i := 0; i < 10; i++ {
		fmt.Fprintf(&input, "%d\n", 90000+i)
	}
	te.stdin = strings.NewReader(input.String())
	mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--quiet")
	if got := lookups.Load(); got != 1 {
		t.Fatalf("10 values took %d lookup requests", got)
	}

	old := lookupBatch
	lookupBatch = 3
	t.Cleanup(func() { lookupBatch = old })
	lookups.Store(0)
	te.stdin = strings.NewReader(input.String())
	mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--quiet")
	if got := lookups.Load(); got != 4 {
		t.Fatalf("10 values in batches of 3 took %d lookups", got)
	}
}

func TestMatchOfflineEqualsOnlineAndPending(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")
	te.stdin = strings.NewReader("11219\n57608\n")
	online := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding", "--dedupe")
	te.stdin = strings.NewReader("11219\n57608\n")
	offline := mustRun(t, te, ExitOK, "--offline", "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding", "--dedupe")
	if online.stdout != offline.stdout || online.stdout == "" {
		t.Fatalf("online and offline differ\nonline:\n%s\noffline:\n%s", online.stdout, offline.stdout)
	}
	if !strings.Contains(offline.stderr, "cache is") {
		t.Fatalf("offline note = %q", offline.stderr)
	}

	// A pending add carrying a plugin ID is matched before it is published,
	// marked pending, and named on stderr.
	mustRun(t, te, ExitOK, "entry", "add", "--type", "report-finding", "--title", "Pending finding",
		"--field", "severity=high", "--field", "description=A pending description.",
		"--field", "remediation=A pending remediation.", "--key", "nessus.plugin_id=77777")
	te.stdin = strings.NewReader("77777\n")
	r := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding")
	entries := records(t, r.stdout)
	if len(entries) != 1 || entries[0]["slug"] != "pending-finding" || entries[0]["status"] != "pending" || entries[0]["pending"] != true {
		t.Fatalf("pending match = %v", entries)
	}
	if !strings.Contains(r.stderr, "has a pending change: pending-finding") {
		t.Fatalf("pending warning = %q", r.stderr)
	}
	published := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--published-only")
	if len(records(t, published.stdout)) != 0 {
		t.Fatalf("published-only pending = %s", published.stdout)
	}

	// A pending remove hides the published entry from the match, and
	// --published-only still sees it.
	if r := te.run("entry", "remove", "--yes", "tls-weak-protocols"); r.code != ExitOK {
		t.Fatalf("pending remove = %+v", r)
	}
	te.stdin = strings.NewReader("104743\n")
	r = mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding")
	if recs := records(t, r.stdout); len(recs) != 0 {
		t.Fatalf("pending remove match = %v", recs)
	}
	if !strings.Contains(r.stderr, "1 value had no entry") {
		t.Fatalf("pending remove summary = %q", r.stderr)
	}
	te.stdin = strings.NewReader("104743\n")
	published = mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--published-only")
	if recs := records(t, published.stdout); len(recs) != 1 || recs[0]["slug"] != "tls-weak-protocols" {
		t.Fatalf("published-only removed = %v", recs)
	}
}

func TestMatchFileAndForcedValues(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	path := te.writeFile(filepath.Join(te.vars["HOME"], "results.jsonl"), matchInput, 0o600)
	r := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding", path)
	if findings := matchFinding(t, r.stdout); len(findings) != 3 {
		t.Fatalf("file findings = %d\n%s", len(findings), r.stdout)
	}
	// --input-field overrides the key's input path.
	te.stdin = strings.NewReader(`{"plugin":{"id":11219}}` + "\n")
	r = mustRun(t, te, ExitOK, "match", "--input", "records", "--input-field", "plugin.id",
		"--key", "nessus.plugin_id", "--type", "report-finding")
	if recs := records(t, r.stdout); len(recs) != 1 || recs[0]["slug"] != "reflected-xss" {
		t.Fatalf("--input-field = %v", recs)
	}
	// Forcing values makes a JSON object line a key problem, not a record.
	te.stdin = strings.NewReader(`{"plugin_id":11219}` + "\n")
	r = te.run("match", "--input", "values", "--key", "nessus.plugin_id", "--type", "report-finding")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "key", "is an object") {
		t.Fatalf("forced values = %+v", r)
	}
}

func TestMatchGrouping(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	// One entry with two plugin IDs, and a second entry for one of them.
	k.update(entryID(1), func(e *domain.Entry) {
		e.Keys["nessus.plugin_id"] = []string{"11219", "10231"}
	})
	k.add(finding(6, "reflected-xss-twin", "Reflected XSS, twin", "high", []string{"web"},
		map[string][]string{"nessus.plugin_id": {"11219"}}))
	te := k.clientEnv(t)
	te.stdin = strings.NewReader(
		`{"plugin_id":11219,"host":{"fqdn":"app.example.test"},"port":443,"protocol":"tcp"}` + "\n" +
			`{"plugin_id":10231,"host":{"fqdn":"api.example.test"},"port":8443,"protocol":"tcp"}` + "\n" +
			`{"plugin_id":11219,"host":{"fqdn":"www.example.test"},"port":443,"protocol":"tcp"}` + "\n")
	r := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding")
	findings := matchFinding(t, r.stdout)
	if len(findings) != 2 {
		t.Fatalf("findings = %d\n%s", len(findings), r.stdout)
	}
	if findings[0]["title"] != "Reflected cross-site scripting" || findings[1]["title"] != "Reflected XSS, twin" {
		t.Fatalf("finding order = %v, %v", findings[0]["title"], findings[1]["title"])
	}
	if targets := findingTargets(t, findings[0]); strings.Join(targets, ",") != "app.example.test:443,www.example.test:443,api.example.test:8443" {
		t.Fatalf("grouped targets = %v", targets)
	}
	if targets := findingTargets(t, findings[1]); strings.Join(targets, ",") != "app.example.test:443,www.example.test:443" {
		t.Fatalf("twin targets = %v", targets)
	}
	// The entry record lists both matched values in input order.
	te.stdin = strings.NewReader(
		`{"plugin_id":11219}` + "\n" + `{"plugin_id":10231}` + "\n")
	r = mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding")
	entries := records(t, r.stdout)
	if len(entries) != 2 || entries[0]["slug"] != "reflected-xss" {
		t.Fatalf("entry order = %v", entries)
	}
	matched, _ := entries[0]["matched"].([]any)
	if len(matched) != 2 || matched[0] != "11219" || matched[1] != "10231" {
		t.Fatalf("matched = %v", matched)
	}
}

func TestLargeNessusKeyList(t *testing.T) {
	k := newKBServer(t)
	te := k.clientEnv(t)
	values := make([]string, 500)
	var input strings.Builder
	for i := range values {
		values[i] = fmt.Sprint(100000 + i)
		fmt.Fprintln(&input, values[i])
	}
	entry := finding(1, "outdated-software", "Outdated software", "medium", []string{"software"},
		map[string][]string{"nessus.plugin_id": values})

	// The same entry passes the client's local validation when proposed.
	data, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	te.stdin = strings.NewReader(string(data) + "\n")
	dryRun := mustRun(t, te, ExitOK, "entry", "add", "--dry-run")
	change := readyChange(t, dryRun.stdout)
	after := change["ops"].([]any)[0].(map[string]any)["after"].(map[string]any)
	if got := len(after["keys"].(map[string]any)["nessus.plugin_id"].([]any)); got != len(values) {
		t.Fatalf("dry-run retained %d values, want %d", got, len(values))
	}

	k.add(entry)
	mustRun(t, te, ExitOK, "sync")
	te.stdin = strings.NewReader(input.String())
	online := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding")
	te.stdin = strings.NewReader(input.String())
	offline := mustRun(t, te, ExitOK, "--offline", "match", "--key", "nessus.plugin_id", "--type", "report-finding")
	if online.stdout != offline.stdout {
		t.Fatal("online and offline matches differ")
	}
	entries := records(t, online.stdout)
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want one", len(entries))
	}
	matched := entries[0]["matched"].([]any)
	if len(matched) != len(values) || matched[0] != values[0] || matched[len(matched)-1] != values[len(values)-1] {
		t.Fatalf("matched %d values, want all %d in input order", len(matched), len(values))
	}
}

// observationRecord is one shared observation as scanparse emits it. The
// check_id is the only value match may read; extra members are ignored.
func observationRecord(scanner, checkID, host string) string {
	return fmt.Sprintf(`{"kind":"observation","schema_version":1,"scanner":%q,"check_id":%q,"title":"Invented check","target":{"host":%q,"ip":"192.0.2.10","port":443,"protocol":"tcp"}}`,
		scanner, checkID, host)
}

func TestMatchObservationPicksKeyFromScanner(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	// The same value under each scanner's key must reach its own entry:
	// choosing the key by name alone would mix them up.
	k.add(finding(6, "nuclei-template", "Invented nuclei template", "medium", []string{"web"},
		map[string][]string{"nuclei.template_id": {"11219"}}))
	te := k.clientEnv(t)

	te.stdin = strings.NewReader(
		observationRecord("nessus", "11219", "app.example.test") + "\n" +
			observationRecord("nuclei", "11219", "web.example.test") + "\n")
	r := mustRun(t, te, ExitOK, "match", "--type", "report-finding")
	entries := records(t, r.stdout)
	if len(entries) != 2 || entries[0]["slug"] != "reflected-xss" || entries[1]["slug"] != "nuclei-template" {
		t.Fatalf("scanner-selected keys = %v", entries)
	}
	for _, entry := range entries {
		matched, _ := entry["matched"].([]any)
		if len(matched) != 1 || matched[0] != "11219" {
			t.Fatalf("%v matched = %v", entry["slug"], matched)
		}
	}

	// An explicit --key that agrees with the scanner is still accepted, so
	// existing pipelines keep working.
	te.stdin = strings.NewReader(observationRecord("nessus", "11219", "app.example.test") + "\n")
	r = mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding")
	if entries := records(t, r.stdout); len(entries) != 1 || entries[0]["slug"] != "reflected-xss" {
		t.Fatalf("explicit key = %v", entries)
	}

	// Online and offline choose the same keys and values.
	mustRun(t, te, ExitOK, "sync")
	te.stdin = strings.NewReader(
		observationRecord("nessus", "11219", "app.example.test") + "\n" +
			observationRecord("nuclei", "11219", "web.example.test") + "\n")
	online := mustRun(t, te, ExitOK, "match", "--type", "report-finding")
	te.stdin = strings.NewReader(
		observationRecord("nessus", "11219", "app.example.test") + "\n" +
			observationRecord("nuclei", "11219", "web.example.test") + "\n")
	offline := mustRun(t, te, ExitOK, "--offline", "match", "--type", "report-finding")
	if online.stdout != offline.stdout {
		t.Fatalf("online and offline differ\nonline:\n%s\noffline:\n%s", online.stdout, offline.stdout)
	}
}

func TestMatchObservationReadsCheckID(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)

	// plugin_id belongs to the scanner's lossless kind and must not win.
	te.stdin = strings.NewReader(`{"kind":"observation","scanner":"nessus","check_id":"11219","plugin_id":99999,"title":"Invented check","target":{"host":"app.example.test"}}` + "\n")
	r := mustRun(t, te, ExitOK, "match", "--type", "report-finding")
	if entries := records(t, r.stdout); len(entries) != 1 || entries[0]["slug"] != "reflected-xss" {
		t.Fatalf("check_id = %v", entries)
	}

	// A missing check_id is the usual empty-value warning, not a match on
	// another member.
	te.stdin = strings.NewReader(`{"kind":"observation","scanner":"nessus","plugin_id":11219,"target":{"host":"app.example.test"}}` + "\n")
	r = mustRun(t, te, ExitOK, "match", "--type", "report-finding")
	if recs := records(t, r.stdout); len(recs) != 1 || !hasProblem(recs, "key", "check_id") {
		t.Fatalf("missing check_id = %v", recs)
	}

	// A record that is not an observation cannot choose a key; --key is
	// still how a raw scanner kind says which key it carries.
	te.stdin = strings.NewReader(`{"kind":"nessus-result","plugin_id":11219,"host":{"fqdn":"app.example.test"}}` + "\n")
	r = te.run("match", "--type", "report-finding")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "key", "--key") {
		t.Fatalf("raw record without --key = %+v", r)
	}
	te.stdin = strings.NewReader(`{"kind":"nessus-result","plugin_id":11219,"host":{"fqdn":"app.example.test"}}` + "\n")
	r = mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding")
	if entries := records(t, r.stdout); len(entries) != 1 || entries[0]["slug"] != "reflected-xss" {
		t.Fatalf("raw record with --key = %v", entries)
	}

	// A value has no scanner to choose from either.
	te.stdin = strings.NewReader("11219\n")
	if r := te.run("match", "--type", "report-finding"); r.code != ExitUsage {
		t.Fatalf("values without --key = %+v", r)
	}
}

func TestMatchObservationScannerProblems(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)

	// An explicit key that disagrees with the scanner is an error, not a
	// silent fallback to the key's input path.
	te.stdin = strings.NewReader(observationRecord("nuclei", "11219", "web.example.test") + "\n")
	r := te.run("match", "--key", "nessus.plugin_id", "--type", "report-finding")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "key", "scanner") {
		t.Fatalf("mismatched key = %+v", r)
	}
	if records(t, r.stdout)[0]["kind"] == "kb-entry" {
		t.Fatalf("mismatched key emitted an entry: %s", r.stdout)
	}

	// An unknown scanner cannot choose a key.
	te.stdin = strings.NewReader(observationRecord("invented", "11219", "web.example.test") + "\n")
	r = te.run("match", "--type", "report-finding")
	if r.code != ExitProblems || !hasProblem(records(t, r.stdout), "key", "invented") {
		t.Fatalf("unknown scanner = %+v", r)
	}

	// A missing or empty scanner is skipped with a warning, like an empty
	// key value; nothing is looked up for it.
	te.stdin = strings.NewReader(`{"kind":"observation","check_id":"11219","target":{"host":"app.example.test"}}` + "\n")
	r = mustRun(t, te, ExitOK, "match", "--type", "report-finding")
	recs := records(t, r.stdout)
	if len(recs) != 1 || !hasProblem(recs, "key", "scanner") {
		t.Fatalf("missing scanner = %v", recs)
	}
}

func TestMatchTenThousandValuesOneLookup(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	var lookups atomic.Int32
	k.failWith(func(r *http.Request) bool {
		if r.URL.Path == "/api/v1/lookup" {
			lookups.Add(1)
		}
		return false
	})
	defer k.failWith(nil)
	var input strings.Builder
	for i := 0; i < 10000; i++ {
		fmt.Fprintf(&input, "9%05d\n", i)
	}
	te.stdin = strings.NewReader(input.String())
	r := mustRun(t, te, ExitOK, "match", "--key", "nessus.plugin_id", "--type", "report-finding", "--quiet")
	if got := lookups.Load(); got != 1 {
		t.Fatalf("10,000 values took %d lookup requests, want one batch", got)
	}
	if r.stdout != "" {
		t.Fatalf("unexpected output: %s", r.stdout)
	}
}
