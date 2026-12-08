package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// extensionDir puts scripts named kb-<name> in a fresh folder on PATH.
func extensionDir(t *testing.T, te *testEnv, scripts map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(dir, "kb-"+name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	te.vars["PATH"] = "relative/dir:" + dir
	return dir
}

const echoScript = `#!/bin/sh
if [ "$1" = "--describe" ]; then
  echo '{"summary":"Echo the arguments","usage":"kb echo [args]","version":"1.2.3","input":"records","output":"text"}'
  exit 0
fi
if [ "$1" = "__complete" ]; then
  printf 'alpha\tfirst\nbeta\tsecond\n:4\n'
  exit 0
fi
echo "args:$*"
echo "bin:$KB_BIN"
exit 7
`

func TestExtensionDispatchAndExitCode(t *testing.T) {
	te := newTestEnv(t)
	extensionDir(t, te, map[string]string{
		"echo":   echoScript,
		"table":  "#!/bin/sh\necho shadowed\n",
		"die":    "#!/bin/sh\nkill -TERM $$\nsleep 5\n",
		"broken": "#!/nonexistent/interpreter\n",
	})
	r := te.run("echo", "a", "--json", "b")
	if r.code != 7 || !strings.Contains(r.stdout, "args:a --json b\n") || !strings.Contains(r.stdout, "bin:/usr/local/bin/kb\n") {
		t.Fatalf("echo = %+v", r)
	}
	// Leading global flags pass through with the rest.
	if r := te.run("--strict", "echo", "x"); !strings.Contains(r.stdout, "args:--strict x\n") {
		t.Fatalf("leading flags = %+v", r)
	}
	// A built-in always wins.
	te.stdin = strings.NewReader(`{"kind":"kb-key","name":"cve"}` + "\n")
	if r := te.run("table"); strings.Contains(r.stdout, "shadowed") || r.code != ExitOK {
		t.Fatalf("builtin should win: %+v", r)
	}
	if r := te.run("die"); r.code != 128+15 {
		t.Fatalf("signal exit = %+v", r)
	}
	if r := te.run("broken"); r.code != ExitCantRun || !strings.Contains(r.stderr, "can't run") {
		t.Fatalf("unstartable = %+v", r)
	}
	// Names that are not extension names are never looked up.
	if r := te.run("Echo"); r.code != ExitUsage {
		t.Fatalf("upper-case name = %+v", r)
	}
	// The name is taken out where it stands, even when a global flag's
	// value before it is the same word.
	if r := te.run("--server", "echo", "--strict", "echo", "x"); !strings.Contains(r.stdout, "args:--server echo --strict x\n") {
		t.Fatalf("name after a flag value = %+v", r)
	}
}

func TestExtensionAnswersHaveTimeLimits(t *testing.T) {
	te := newTestEnv(t)
	te.env.DescribeTimeout = 300 * time.Millisecond
	extensionDir(t, te, map[string]string{
		"slow": "#!/bin/sh\nsleep 5\necho late\n",
		"junk": "#!/bin/sh\nif [ \"$1\" = \"--help\" ]; then echo 'Usage: kb junk'; echo 'oops' >&2; exit 4; fi\necho 'not a completion'\n",
		"good": "#!/bin/sh\nread line\nprintf 'one\\ttwo\\n:4\\n'\n",
	})
	start := time.Now()
	r := te.run("__complete", "slow", "")
	if took := time.Since(start); took > 3*time.Second || r.stdout != ":0\n" {
		t.Fatalf("a slow completion = %+v after %s", r, took)
	}
	if r := te.run("__complete", "junk", ""); r.stdout != ":0\n" {
		t.Fatalf("a malformed completion = %+v", r)
	}
	// Completion answers are passed on as they are; stdin is /dev/null,
	// so an extension that reads it does not wait on the shell.
	te.stdin = strings.NewReader("should not be read\n")
	if r := te.run("__complete", "good", ""); r.stdout != "one\ttwo\n:4\n" {
		t.Fatalf("a good completion = %+v", r)
	}
	start = time.Now()
	r = te.run("help", "slow")
	if took := time.Since(start); took > 3*time.Second || r.code != ExitProblems || !strings.Contains(r.stderr, "--help took over 300ms") {
		t.Fatalf("a slow --help = %+v after %s", r, took)
	}
	r = te.run("help", "junk")
	if r.code != ExitProblems || r.stdout != "Usage: kb junk\n" || !strings.Contains(r.stderr, "oops") || !strings.Contains(r.stderr, "--help failed: exit status 4") {
		t.Fatalf("a failing --help = %+v", r)
	}
}

func TestHelpListsBuiltinsThenExtensions(t *testing.T) {
	te := newTestEnv(t)
	te.env.DescribeTimeout = 300 * time.Millisecond
	extensionDir(t, te, map[string]string{
		"echo":  echoScript,
		"table": "#!/bin/sh\necho '{\"summary\":\"A shadowed table\"}'\n",
		"slow":  "#!/bin/sh\nsleep 5\necho '{\"summary\":\"too late\"}'\n",
		"mute":  "#!/bin/sh\nexit 0\n",
	})
	start := time.Now()
	r := te.run("help")
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("help took %s; a slow extension must time out", took)
	}
	if r.code != ExitOK {
		t.Fatalf("help = %+v", r)
	}
	recs := records(t, r.stdout)
	var names []string
	for _, rec := range recs {
		names = append(names, rec["name"].(string)+":"+rec["source"].(string))
	}
	want := "cache clear:builtin,cache verify:builtin,change approve:builtin,change force:builtin," +
		"change get:builtin,change recheck:builtin,change reject:builtin,change withdraw:builtin," +
		"completion:builtin,config get:builtin,config set:builtin,config unset:builtin,entry add:builtin,entry get:builtin," +
		"entry history:builtin,entry pick:builtin,entry remove:builtin,entry revert:builtin,entry set:builtin,entry unset:builtin," +
		"help:builtin,key get:builtin,lifecycle get:builtin,log:builtin,match:builtin,mcp:builtin,render:builtin," +
		"server info:builtin,server login:builtin,server logout:builtin," +
		"status:builtin,sync:builtin,table:builtin,type get:builtin,version:builtin," +
		"echo:extension,mute:extension,slow:extension,table:extension"
	if strings.Join(names, ",") != want {
		t.Fatalf("help records = %v", names)
	}
	for _, rec := range recs {
		switch rec["name"] {
		case "echo":
			if rec["summary"] != "Echo the arguments" || rec["version"] != "1.2.3" || rec["output"] != "text" || rec["path"] == "" {
				t.Fatalf("echo record = %v", rec)
			}
		case "table":
			if rec["source"] == "extension" && rec["shadowed"] != true {
				t.Fatalf("shadowed record = %v", rec)
			}
		case "slow", "mute":
			if rec["summary"] != nil {
				t.Fatalf("%s record = %v", rec["name"], rec)
			}
		}
	}
	if !strings.Contains(r.stderr, "extension slow: --describe took over 300ms") || !strings.Contains(r.stderr, "extension mute: --describe printed nothing") {
		t.Fatalf("help warnings = %q", r.stderr)
	}
	// help <extension> shows its --help; help <unknown> is a usage error.
	te.env.DescribeTimeout = 2 * time.Second
	if r := te.run("help", "nope"); r.code != ExitUsage {
		t.Fatalf("help nope = %+v", r)
	}
}

func TestExtensionRecordsAreTablesOnATerminal(t *testing.T) {
	te := newTestEnv(t)
	extensionDir(t, te, map[string]string{"recs": `#!/bin/sh
if [ "$1" = "--describe" ]; then echo '{"summary":"Records","output":"records"}'; exit 0; fi
echo '{"kind":"kb-key","name":"cve","title":"CVE"}'
echo '{"kind":"problem","path":"-","rule":"x","level":"warning","message":"careful"}'
`, "text": `#!/bin/sh
if [ "$1" = "--describe" ]; then echo '{"summary":"Text","output":"records"}'; exit 0; fi
echo "plain help text"
`})
	te.env.StdoutTTY = true
	r := te.run("recs")
	if r.code != ExitOK || !strings.Contains(r.stdout, "╭") || !strings.Contains(r.stdout, "cve") || strings.Contains(r.stdout, "careful") {
		t.Fatalf("terminal = %+v", r)
	}
	r = te.run("recs", "--json")
	if !strings.HasPrefix(r.stdout, `{"kind":"kb-key"`) || !strings.Contains(r.stdout, "careful") {
		t.Fatalf("--json = %+v", r)
	}
	// Output that is not records passes through unchanged.
	if r := te.run("text"); r.stdout != "plain help text\n" {
		t.Fatalf("text output = %q", r.stdout)
	}
	te.env.StdoutTTY = false
	if r := te.run("recs"); !strings.HasPrefix(r.stdout, `{"kind":"kb-key"`) {
		t.Fatalf("pipe = %+v", r)
	}
}

func TestCompletion(t *testing.T) {
	te := newTestEnv(t)
	extensionDir(t, te, map[string]string{"echo": echoScript})
	check := func(want []string, directive string, args ...string) {
		t.Helper()
		r := te.run(append([]string{"__complete"}, args...)...)
		lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
		if r.code != ExitOK || lines[len(lines)-1] != directive {
			t.Fatalf("%v = %+v", args, r)
		}
		var got []string
		for _, l := range lines[:len(lines)-1] {
			name, _, _ := strings.Cut(l, "\t")
			got = append(got, name)
		}
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("%v = %v, want %v", args, got, want)
		}
	}
	check([]string{"cache", "change", "completion", "config", "entry", "help", "key", "lifecycle", "log", "match", "mcp", "render", "server", "status", "sync", "table", "type", "version", "echo"}, ":4", "")
	check([]string{"table"}, ":4", "ta")
	check([]string{"get", "set", "unset"}, ":4", "config", "")
	check([]string{"approve", "force", "get", "recheck", "reject", "withdraw"}, ":4", "change", "")
	check([]string{"server.url", "server.token_file", "server.cookie_file", "server.cookie_url", "server.cookie_managed", "server.ca_file"}, ":4", "config", "get", "server.")
	check(nil, ":0", "table", "")
	check([]string{"--json"}, ":4", "table", "--js")
	check(nil, ":0", "config", "get", "--config", "")
	check([]string{"cache", "change", "completion", "config", "entry", "help", "key", "lifecycle", "log", "match", "mcp", "render", "server", "status", "sync", "table", "type", "version", "echo"}, ":4", "help", "")
	check([]string{"get", "set", "unset"}, ":4", "help", "config", "")
	check(nil, ":4", "help", "config", "get", "")
	check([]string{"alpha", "beta"}, ":4", "echo", "")
	r := te.run("__completeNoDesc", "config", "")
	if strings.Contains(r.stdout, "\t") {
		t.Fatalf("no-desc completion has descriptions: %q", r.stdout)
	}
	r = te.run("__complete", "")
	if !strings.Contains(r.stdout, "config\tRead and change kb's settings\n") {
		t.Fatalf("descriptions = %q", r.stdout)
	}
}
