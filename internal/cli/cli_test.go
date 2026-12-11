package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// testEnv is an isolated world: its own HOME and XDG folders, an empty
// PATH, no colour and no terminal unless a test says so.
type testEnv struct {
	t      *testing.T
	vars   map[string]string
	stdin  io.Reader
	stdout bytes.Buffer
	stderr bytes.Buffer
	env    *Env
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	home := t.TempDir()
	te := &testEnv{t: t, vars: map[string]string{
		"HOME":            home,
		"XDG_CONFIG_HOME": filepath.Join(home, ".config"),
		"XDG_DATA_HOME":   filepath.Join(home, ".local", "share"),
		"PATH":            "",
	}}
	te.env = &Env{
		Stdin: strings.NewReader(""), Stdout: &te.stdout, Stderr: &te.stderr,
		RunExtension: runTestExtension,
		Getenv:       func(k string) string { return te.vars[k] },
		Environ: func() []string {
			out := []string{"PATH=" + os.Getenv("PATH")}
			for k, v := range te.vars {
				if k != "PATH" {
					out = append(out, k+"="+v)
				}
			}
			return out
		},
		Self: "/usr/local/bin/knowledgebase", Now: func() time.Time { return time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC) },
		Picker:          linePicker{},
		DescribeTimeout: 2 * time.Second,
	}
	return te
}

type result struct {
	code   int
	stdout string
	stderr string
}

func (te *testEnv) run(args ...string) result {
	te.t.Helper()
	te.stdout.Reset()
	te.stderr.Reset()
	if te.stdin != nil {
		te.env.Stdin = te.stdin
	}
	code := Run(context.Background(), te.env, args)
	return result{code: code, stdout: te.stdout.String(), stderr: te.stderr.String()}
}

func (te *testEnv) configDir() string {
	return filepath.Join(te.vars["XDG_CONFIG_HOME"], "knowledgebase")
}

func (te *testEnv) writeFile(path, content string, mode os.FileMode) string {
	te.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		te.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		te.t.Fatal(err)
	}
	return path
}

func records(t *testing.T, out string) []map[string]any {
	t.Helper()
	var recs []map[string]any
	for _, line := range strings.Split(strings.TrimSuffix(out, "\n"), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("not a record: %q (%v)", line, err)
		}
		recs = append(recs, m)
	}
	return recs
}

func TestBareUsageHelpAndNouns(t *testing.T) {
	te := newTestEnv(t)
	r := te.run()
	if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "Usage:") {
		t.Fatalf("bare knowledgebase = %+v", r)
	}
	for _, args := range [][]string{{"--help"}, {"-h"}, {"help", "table"}, {"table", "--help"}, {"config", "get", "-h"}} {
		r = te.run(args...)
		if r.code != ExitOK || r.stderr != "" || !strings.Contains(r.stdout, "knowledgebase") {
			t.Fatalf("%v = %+v", args, r)
		}
	}
	r = te.run("config")
	if r.code != ExitUsage || r.stdout != "" || !strings.Contains(r.stderr, "config") {
		t.Fatalf("bare noun = %+v", r)
	}
	r = te.run("config", "--help")
	if r.code != ExitOK || !strings.Contains(r.stdout, "get") || !strings.Contains(r.stdout, "unset") {
		t.Fatalf("noun help = %+v", r)
	}
	// The help text is generated from the command table: every flag shows.
	r = te.run("table", "--help")
	for _, want := range []string{"knowledgebase table [<file>...]", "--json", "--strict", "--data"} {
		if !strings.Contains(r.stdout, want) {
			t.Fatalf("table help lacks %q:\n%s", want, r.stdout)
		}
	}
}

func TestDescribeEveryCommand(t *testing.T) {
	te := newTestEnv(t)
	check := func(args ...string) map[string]any {
		t.Helper()
		start := time.Now()
		r := te.run(args...)
		if r.code != ExitOK || r.stderr != "" || strings.Count(r.stdout, "\n") != 1 || time.Since(start) > 2*time.Second {
			t.Fatalf("%v --describe = %+v", args, r)
		}
		var d map[string]any
		if err := json.Unmarshal([]byte(r.stdout), &d); err != nil || d["summary"] == "" || d["summary"] == nil {
			t.Fatalf("%v --describe = %q (%v)", args, r.stdout, err)
		}
		return d
	}
	check("--describe")
	check("config", "--describe")
	for _, c := range commands().commands {
		d := check(append(strings.Fields(c.Name), "--describe")...)
		if d["usage"] != "knowledgebase "+c.Usage {
			t.Fatalf("%s usage = %v", c.Name, d["usage"])
		}
	}
	if d := check("table", "--describe"); d["input"] != "records" || d["output"] != "records" {
		t.Fatalf("table describe = %v", d)
	}
	// --describe has no other effect: config set writes nothing.
	check("config", "set", "server.url", "https://kb.example.test", "--describe")
	if _, err := os.Stat(filepath.Join(te.configDir(), "config.yaml")); err == nil {
		t.Fatal("config set --describe wrote the settings file")
	}
}

func TestUnknownCommandsAndFlags(t *testing.T) {
	te := newTestEnv(t)
	r := te.run("nonsense")
	if r.code != ExitUsage || !strings.Contains(r.stderr, `unknown command "nonsense"`) {
		t.Fatalf("unknown command = %+v", r)
	}
	r = te.run("config", "bogus")
	if r.code != ExitUsage || !strings.Contains(r.stderr, "config has no action bogus") {
		t.Fatalf("unknown action = %+v", r)
	}
	r = te.run("version", "--bogus")
	if r.code != ExitUsage || !strings.Contains(r.stderr, "unknown flag") || !strings.Contains(r.stderr, "knowledgebase --help") {
		t.Fatalf("unknown flag = %+v", r)
	}
	r = te.run("--bogus", "version")
	if r.code != ExitUsage || !strings.Contains(r.stderr, "unknown flag") {
		t.Fatalf("unknown leading flag = %+v", r)
	}
	r = te.run("version", "-x")
	if r.code != ExitUsage {
		t.Fatalf("short flag = %+v", r)
	}
	// A flag's value never shows in the message: it may be a secret typed in
	// the wrong place.
	r = te.run("version", "--token=kb_secretvalue")
	if r.code != ExitUsage || strings.Contains(r.stderr, "kb_secretvalue") {
		t.Fatalf("value echoed: %+v", r)
	}
	r = te.run("config", "get", "--data")
	if r.code != ExitUsage || !strings.Contains(r.stderr, "flag needs an argument") {
		t.Fatalf("missing value = %+v", r)
	}
	r = te.run("version", "--json=maybe")
	if r.code != ExitUsage {
		t.Fatalf("switch with a value = %+v", r)
	}
}

func TestVersion(t *testing.T) {
	te := newTestEnv(t)
	r := te.run("version")
	if r.code != ExitOK || !strings.HasPrefix(r.stdout, "knowledgebase 0.0.0-dev\nrecord schemas 1\n") {
		t.Fatalf("version = %+v", r)
	}
	// --version is chainkit's advertisement: the same version record as
	// `version --json`, even when stdout is not a terminal.
	r2 := te.run("--version")
	advert := records(t, r2.stdout)
	if r2.code != ExitOK || len(advert) != 1 || advert[0]["kind"] != "version" || advert[0]["version"] != "0.0.0-dev" {
		t.Fatalf("--version = %+v", r2)
	}
	for _, args := range [][]string{{"version", "--json"}, {"--json", "version"}} {
		r = te.run(args...)
		recs := records(t, r.stdout)
		if r.code != ExitOK || len(recs) != 1 || recs[0]["kind"] != "version" || recs[0]["name"] != "knowledgebase" || recs[0]["api"] != float64(1) {
			t.Fatalf("%v = %+v", args, r)
		}
		kinds, _ := recs[0]["schema_versions"].(map[string]any)
		if kinds["kb-entry"] != float64(1) || kinds["kb-config"] != float64(1) {
			t.Fatalf("schema versions = %v", kinds)
		}
		if _, ok := recs[0]["format"]; ok {
			t.Fatalf("%v advertises format; only report sets it", args)
		}
	}
	advert = records(t, te.run("--version").stdout)
	if _, ok := advert[0]["format"]; ok {
		t.Fatal("--version advertises format; only report sets it")
	}
}

func TestNounDescribeListsItsActions(t *testing.T) {
	te := newTestEnv(t)
	r := te.run("config", "--describe")
	var d map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &d); err != nil {
		t.Fatal(err)
	}
	want := "knowledgebase config <action> | knowledgebase config get [<path>] | knowledgebase config set <path> <value>... | knowledgebase config unset <path>..."
	if d["usage"] != want {
		t.Fatalf("noun usage = %q", d["usage"])
	}
}

func TestProblemsKeepTheirCommand(t *testing.T) {
	te := newTestEnv(t)
	c := contextFor(te)
	c.Problem(domain.Problem{Path: "-", Rule: "spell/SpellCheck", Level: domain.LevelWarning, Message: "from a check", Command: "prosecheck"})
	c.Problem(domain.Problem{Path: "-", Rule: "input", Level: domain.LevelError, Message: "knowledgebase's own"})
	_ = c.Out.finish()
	recs := records(t, te.stdout.String())
	if len(recs) != 2 || recs[0]["command"] != "prosecheck" || recs[1]["command"] != "knowledgebase" || recs[1]["kind"] != "problem" {
		t.Fatalf("problems = %v", recs)
	}
}

func TestCommandTableIsComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range commands().commands {
		if seen[c.Name] {
			t.Fatalf("command %s is listed twice", c.Name)
		}
		seen[c.Name] = true
		if c.Summary == "" || c.Usage == "" || c.Run == nil {
			t.Fatalf("command %s is incomplete", c.Name)
		}
		if strings.HasSuffix(c.Summary, ".") {
			t.Fatalf("summary of %s ends in a full stop", c.Name)
		}
		if !strings.HasPrefix(c.Usage, c.Name) {
			t.Fatalf("usage of %s does not start with its name: %s", c.Name, c.Usage)
		}
		if noun, _, ok := strings.Cut(c.Name, " "); ok && commands().noun(noun) == nil {
			t.Fatalf("command %s has no noun %s", c.Name, noun)
		}
		names := map[string]bool{}
		for _, f := range c.Flags {
			if names[f.Name] {
				t.Fatalf("%s lists --%s twice", c.Name, f.Name)
			}
			if _, global := globalFlag(f.Name); global {
				t.Fatalf("%s redefines the global --%s", c.Name, f.Name)
			}
			names[f.Name] = true
		}
	}
	var names []string
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	want := "backup,change apply,change check,change diff,change get,change rescue,change undo,change validate," +
		"config get,config set,config unset,entry add,entry extras,entry field,entry fields,entry get," +
		"entry history,entry pick,entry remove,entry revert,entry set,entry unset,export,import," +
		"key get,key new,key remove,key set,key undo,log,match,render,restore,search,status,table,tasks," +
		"type get,type new,type remove,type set,type undo,verify,version"
	if strings.Join(names, ",") != want {
		t.Fatalf("commands = %v", names)
	}
}
