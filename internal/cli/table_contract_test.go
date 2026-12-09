package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// These command-level contracts must survive the shared CLI/terminal migration.
func TestTableUpstreamProblemsAreNotOwnFailures(t *testing.T) {
	const before = `{"kind":"kb-key","name":"before"}`
	const upstreamError = ` { "kind":"problem", "level":"error", "rule":"upstream", "message":"upstream error", "x-origin":{"seq":[1,2]} } `
	const upstreamWarning = `{"kind":"problem","level":"warning","rule":"upstream","message":"upstream warning"}`
	const after = `{"kind":"kb-key","name":"after"}`
	input := strings.Join([]string{before, upstreamError, upstreamWarning, after}, "\n") + "\n"

	for _, tc := range []struct {
		name   string
		tty    bool
		json   bool
		strict bool
		file   bool
	}{
		{name: "pipe"},
		{name: "pipe-strict", strict: true},
		{name: "pipe-file", file: true},
		{name: "tty", tty: true},
		{name: "tty-strict", tty: true, strict: true},
		{name: "tty-json", tty: true, json: true},
		{name: "tty-json-strict", tty: true, json: true, strict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			te := newTestEnv(t)
			te.env.StdoutTTY, te.env.StderrTTY = tc.tty, tc.tty
			te.vars["NO_COLOR"] = "1"
			te.stdin = strings.NewReader(input)
			args := []string{"table"}
			if tc.strict {
				args = append(args, "--strict")
			}
			if tc.json {
				args = append(args, "--json")
			}
			if tc.file {
				path := te.writeFile(filepath.Join(t.TempDir(), "input.jsonl"), input, 0o600)
				args = append(args, path)
			}
			r := te.run(args...)
			if r.code != ExitOK {
				t.Fatalf("upstream problems changed table's exit: %+v", r)
			}
			if !tc.tty || tc.json {
				if r.stdout != input || r.stderr != "" {
					t.Fatalf("record stream not passed through unchanged: %+v", r)
				}
				return
			}
			for _, want := range []string{"before", "after"} {
				if !strings.Contains(r.stdout, want) {
					t.Errorf("terminal output lacks %q: %q", want, r.stdout)
				}
			}
			if strings.Contains(r.stdout, "upstream error") || strings.Contains(r.stdout, "upstream warning") {
				t.Errorf("upstream problems appeared on stdout: %q", r.stdout)
			}
			for _, want := range []string{"error[upstream] upstream error", "warning[upstream] upstream warning", "1 error, 1 warning"} {
				if !strings.Contains(r.stderr, want) {
					t.Errorf("terminal stderr lacks %q: %q", want, r.stderr)
				}
			}
		})
	}
}

func TestTableStillFailsForItsOwnMalformedLine(t *testing.T) {
	const upstream = `{"kind":"problem","level":"error","rule":"upstream","message":"upstream error"}`
	const later = `{"kind":"kb-key","name":"after"}`
	for _, tty := range []bool{false, true} {
		name := "pipe"
		if tty {
			name = "tty"
		}
		t.Run(name, func(t *testing.T) {
			te := newTestEnv(t)
			te.env.StdoutTTY, te.env.StderrTTY = tty, tty
			te.vars["NO_COLOR"] = "1"
			te.stdin = strings.NewReader(upstream + "\nnot json\n" + later + "\n")
			r := te.run("table", "--strict")
			if r.code != ExitProblems || !strings.Contains(r.stdout, "after") {
				t.Fatalf("malformed line did not fail and continue: %+v", r)
			}
			if !strings.Contains(r.stderr, "line is not a JSON object") {
				t.Fatalf("missing malformed-line diagnostic: %+v", r)
			}
			if tty {
				if !strings.Contains(r.stderr, "2 errors") {
					t.Fatalf("terminal totals omitted an upstream or own problem: %+v", r)
				}
			} else if !strings.HasPrefix(r.stdout, upstream+"\n"+later+"\n") ||
				!strings.Contains(r.stdout, `"line":2`) {
				t.Fatalf("upstream, later record, and own problem not preserved: %+v", r)
			}
		})
	}
}
