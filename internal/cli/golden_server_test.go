package cli

import (
	"os"
	"strings"
	"testing"
)

// serverGoldenRuns read from the fixture server, in order: the first syncs
// the cache the offline runs read. Their goldens are testdata/golden/
// server-<name>, with the server's URL shown as @server and the temporary
// home as @home.
func serverGoldenRuns() []goldenRun {
	return []goldenRun{
		{name: "server-sync", args: []string{"sync"}},
		{name: "server-entry-get", args: []string{"entry", "get"}},
		{name: "server-entry-get-tty", args: []string{"entry", "get"}, tty: true},
		{name: "server-entry-one-tty", args: []string{"entry", "get", "smb-signing-disabled"}, tty: true},
		{name: "server-entry-unknown", args: []string{"entry", "get", "no-such-entry", "reflected-xss"}, code: ExitProblems},
		{name: "server-entry-offline", args: []string{"--offline", "entry", "get", "--type", "command"}},
		{name: "server-entry-not-synced", args: []string{"--offline", "entry", "get", "no-such-entry"}, code: ExitProblems},
		{name: "server-entry-emit-tty", args: []string{"entry", "get", "--emit", "finding", "--type", "report-finding"}, tty: true},
		{name: "server-history", args: []string{"entry", "history", "reflected-xss"}},
		{name: "server-type-get", args: []string{"type", "get", "note"}},
		{name: "server-type-get-tty", args: []string{"type", "get"}, tty: true},
		{name: "server-key-get", args: []string{"key", "get", "cve", "nessus.plugin_id"}},
		{name: "server-log", args: []string{"log", "--limit", "2"}},
		{name: "server-log-tty", args: []string{"log"}, tty: true},
		{name: "server-status", args: []string{"status"}},
		{name: "server-status-tty", args: []string{"status"}, tty: true},
		{name: "server-info", args: []string{"server", "info"}},
		{name: "server-info-tty", args: []string{"server", "info"}, tty: true},
		{name: "server-cache-verify", args: []string{"cache", "verify"}},
		{name: "server-log-offline", args: []string{"--offline", "log"}, code: ExitFailed},
	}
}

// serverGoldenOutputs runs every server golden against one fixture world.
func serverGoldenOutputs(t *testing.T) map[string][2]string {
	t.Helper()
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	out := map[string][2]string{}
	for _, run := range serverGoldenRuns() {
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

func TestServerGoldenRuns(t *testing.T) {
	got := serverGoldenOutputs(t)
	for _, run := range serverGoldenRuns() {
		outPath, errPath := goldenFiles(run)
		if want := readGolden(t, outPath); got[run.name][0] != want {
			t.Errorf("stdout differs from %s; rerun with UPDATE_GOLDEN=1 and review the diff\n--- got ---\n%s\n--- want ---\n%s", outPath, got[run.name][0], want)
		}
		if want := readGolden(t, errPath); got[run.name][1] != want {
			t.Errorf("stderr differs from %s; rerun with UPDATE_GOLDEN=1 and review the diff\n--- got ---\n%s\n--- want ---\n%s", errPath, got[run.name][1], want)
		}
	}
}

func TestUpdateServerGoldenRuns(t *testing.T) {
	if os.Getenv("UPDATE_GOLDEN") == "" {
		t.Skip("set UPDATE_GOLDEN=1 to rewrite internal/cli/testdata/golden")
	}
	got := serverGoldenOutputs(t)
	for _, run := range serverGoldenRuns() {
		outPath, errPath := goldenFiles(run)
		writeGolden(t, outPath, got[run.name][0])
		writeGolden(t, errPath, got[run.name][1])
	}
}

// serverGoldenFiles are the server goldens' JSON Lines files.
func serverGoldenFiles() []string {
	var out []string
	for _, run := range serverGoldenRuns() {
		if path, _ := goldenFiles(run); strings.HasSuffix(path, ".jsonl") {
			out = append(out, path)
		}
	}
	return out
}
