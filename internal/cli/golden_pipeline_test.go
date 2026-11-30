package cli

import (
	"os"
	"strings"
	"testing"
)

// serverPipelineGoldenRuns exercise match and render against the fixture
// server. The Nessus-shaped input is a hand-written file of documentation
// addresses and example.test names, never a real scan.
func serverPipelineGoldenRuns() []goldenRun {
	results := "testdata/nessus-results.jsonl"
	return []goldenRun{
		{name: "server-match-finding", args: []string{"match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding"}, stdinFile: results},
		{name: "server-match-entry", args: []string{"match", "--key", "nessus.plugin_id", "--type", "report-finding"}, stdinFile: results},
		{name: "server-match-dedupe", args: []string{"match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding", "--dedupe"}, stdinFile: results},
		{name: "server-match-report-missing", args: []string{"match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding", "--report-missing"}, stdinFile: results},
		{name: "server-match-require-all", args: []string{"match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding", "--require-all"}, stdinFile: results, code: ExitProblems},
		{name: "server-match-values", args: []string{"match", "--key", "nessus.plugin_id", "--type", "report-finding", "--emit", "finding"}, stdin: "11219\n57608\n99999\n"},
		{name: "server-match-non-scalar", args: []string{"match", "--key", "nessus.plugin_id", "--type", "report-finding"}, stdin: `{"plugin_id":[11219,10231]}` + "\n", code: ExitProblems},
		{name: "server-match-malformed", args: []string{"match", "--input", "records", "--key", "nessus.plugin_id", "--type", "report-finding"}, stdin: "{bad\n", code: ExitProblems},
		{name: "server-render-navi", args: []string{"render", "--type", "command", "--format", "navi"}, text: true},
		{name: "server-render-arsenal", args: []string{"render", "--type", "command", "--format", "arsenal"}, text: true},
		{name: "server-render-markdown", args: []string{"render", "reflected-xss"}, text: true},
		{name: "server-render-json", args: []string{"render", "--type", "command", "--format", "json"}},
		{name: "server-render-navi-json", args: []string{"--json", "render", "--type", "command", "--format", "navi"}},
		{name: "server-render-arsenal-json", args: []string{"--json", "render", "--type", "command", "--format", "arsenal"}},
		{name: "server-render-mixed", args: []string{"render", "--type", "command", "--type", "report-finding"}, text: true},
		{name: "server-render-missing-entry", args: []string{"render", "no-such-entry", "--format", "markdown"}, code: ExitProblems},
		{name: "server-render-bad-format", args: []string{"render", "--type", "command", "--format", "nope"}, code: ExitProblems},
		{name: "server-render-mixed-arsenal", args: []string{"render", "--type", "command", "--type", "report-finding", "--format", "arsenal"}, code: ExitUsage},
	}
}

func serverPipelineGoldenOutputs(t *testing.T) map[string][2]string {
	t.Helper()
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	out := map[string][2]string{}
	for _, run := range serverPipelineGoldenRuns() {
		te.stdin = strings.NewReader(run.input(t))
		te.env.StdoutTTY, te.env.StderrTTY, te.env.Width = run.tty, run.tty, 0
		delete(te.vars, "NO_COLOR")
		if run.tty {
			te.env.Width = 80
			te.vars["NO_COLOR"] = "1"
		}
		r := te.run(run.args...)
		if r.code != run.code {
			t.Fatalf("%s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", run.name, r.code, run.code, r.stdout, r.stderr)
		}
		mask := strings.NewReplacer(k.url, "@server", te.vars["HOME"], "@home")
		out[run.name] = [2]string{mask.Replace(r.stdout), mask.Replace(r.stderr)}
	}
	return out
}

func TestServerPipelineGoldenRuns(t *testing.T) {
	got := serverPipelineGoldenOutputs(t)
	for _, run := range serverPipelineGoldenRuns() {
		outPath, errPath := goldenFiles(run)
		if want := readGolden(t, outPath); got[run.name][0] != want {
			t.Errorf("stdout differs from %s; rerun with UPDATE_GOLDEN=1 and review the diff\n--- got ---\n%s\n--- want ---\n%s", outPath, got[run.name][0], want)
		}
		if want := readGolden(t, errPath); got[run.name][1] != want {
			t.Errorf("stderr differs from %s; rerun with UPDATE_GOLDEN=1 and review the diff\n--- got ---\n%s\n--- want ---\n%s", errPath, got[run.name][1], want)
		}
	}
}

func TestUpdateServerPipelineGoldenRuns(t *testing.T) {
	if os.Getenv("UPDATE_GOLDEN") == "" {
		t.Skip("set UPDATE_GOLDEN=1 to rewrite internal/cli/testdata/golden")
	}
	got := serverPipelineGoldenOutputs(t)
	for _, run := range serverPipelineGoldenRuns() {
		outPath, errPath := goldenFiles(run)
		writeGolden(t, outPath, got[run.name][0])
		writeGolden(t, errPath, got[run.name][1])
	}
}

// serverPipelineGoldenFiles are the pipeline goldens' JSON Lines files.
func serverPipelineGoldenFiles() []string {
	var out []string
	for _, run := range serverPipelineGoldenRuns() {
		if path, _ := goldenFiles(run); strings.HasSuffix(path, ".jsonl") {
			out = append(out, path)
		}
	}
	return out
}
