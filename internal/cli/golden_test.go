package cli

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

// A golden run is one knowledgebase invocation whose output is kept in
// testdata/golden: stdout as <name>.jsonl when it is a pipe or <name>.txt
// on a terminal, and stderr as <name>.err, each only when not empty.
// UPDATE_GOLDEN=1 rewrites them. A golden change is a contract change:
// review the diff and update the design and schemas with it.
type goldenRun struct {
	name string
	args []string
	// stdin or stdinFile is the run's input; a file keeps a larger fixture
	// out of Go source.
	stdin     string
	stdinFile string
	tty       bool
	// text is stdout that is not records, such as help.
	text bool
	code int
}

// input reads the run's input, from the string or the file.
func (r goldenRun) input(t *testing.T) string {
	t.Helper()
	if r.stdinFile == "" {
		return r.stdin
	}
	data, err := os.ReadFile(r.stdinFile)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// goldenInput mixes kinds knowledgebase draws, a kind it does not, a malformed line,
// a blank line and an upstream problem.
const goldenInput = `{"kind":"kb-entry","schema_version":1,"id":"kb_01jd0000000000000000000001","type":"report-finding","slug":"reflected-xss","title":"Reflected cross-site scripting","content":{"severity":"high"},"tags":["web","xss"],"keys":{"cve":["CVE-2024-0001"]},"links":[],"updated_at":"2026-11-28T12:00:00Z","status":"published"}
{"kind":"kb-entry","schema_version":1,"id":"kb_01jd0000000000000000000002","type":"command","slug":"git-branch-show","title":"Show the current branch","content":{"command":"git branch --show-current"},"tags":["git"],"keys":{},"links":[],"updated_at":"2026-11-27T08:30:00Z","status":"pending","pending_change":"chg_01jd0000000000000000000009","x-team":{"keep":true}}
{"kind":"kb-key","schema_version":1,"name":"nessus.plugin_id","title":"Nessus plugin ID","input":"plugin_id","normalize":"trim","pattern":"^[0-9]+$"}
not a record
{"kind":"nessus-item","plugin_id":"11219"}

{"kind":"kb-server-info","schema_version":1,"name":"knowledgebase","version":"0.1.0","api":1,"cursor":42,"capabilities":["lookup","sync"]}
{"kind":"problem","path":"scan.jsonl","line":7,"rule":"upstream","level":"warning","message":"a value had no entry","command":"other"}
`

// goldenSettings is the user's settings file in the config runs.
const goldenSettings = `# knowledgebase settings for the golden runs
server:
  url: https://kb.example.test
network:
  timeout: 10s
x-team:
  channel: kb-review
`

func goldenRuns() []goldenRun {
	return []goldenRun{
		{name: "usage", code: ExitUsage},
		{name: "unknown", args: []string{"nonsense"}, code: ExitUsage},
		{name: "help", args: []string{"help"}, text: true},
		{name: "help-json", args: []string{"help", "--json"}},
		{name: "help-tty", args: []string{"help"}, tty: true},
		{name: "table-help", args: []string{"table", "--help"}, text: true},
		{name: "version", args: []string{"version"}, text: true},
		{name: "version-json", args: []string{"version", "--json"}},
		{name: "table", args: []string{"table"}, stdin: goldenInput, code: ExitProblems},
		{name: "table-tty", args: []string{"table"}, stdin: goldenInput, tty: true, code: ExitProblems},
		{name: "config-get", args: []string{"config", "get"}},
		{name: "config-get-tty", args: []string{"config", "get"}, tty: true},
		{name: "config-set-refused", args: []string{"config", "set", "server.url", "ftp://kb.example.test"}, code: ExitProblems},
		{name: "status-offline", args: []string{"--offline", "status"}},
		{name: "status-offline-tty", args: []string{"--offline", "status"}, tty: true},
		{name: "entry-get-no-cache", args: []string{"--offline", "entry", "get"}, code: ExitFailed},
		{name: "entry-get-usage", args: []string{"entry", "get", "reflected-xss", "--type", "command"}, code: ExitUsage},
		{name: "sync-offline", args: []string{"--offline", "sync"}, code: ExitFailed},
	}
}

// goldenEnv is a test world with the golden settings file and KNOWLEDGEBASE_CACHE
// set. On a terminal it has no colour and 80 columns, and the paths a table
// shows do not depend on the temporary home, whose length would change how
// a table is cut.
func goldenEnv(t *testing.T, tty bool) *testEnv {
	te := newTestEnv(t)
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), goldenSettings, 0o600)
	te.vars["KNOWLEDGEBASE_DATA"] = "/var/lib/knowledgebase"
	te.vars["KNOWLEDGEBASE_CACHE"] = "~/knowledgebase/cache.sqlite"
	if tty {
		te.env.StdoutTTY, te.env.StderrTTY, te.env.Width = true, true, 80
		te.vars["NO_COLOR"] = "1"
		te.vars["KNOWLEDGEBASE_CACHE"] = "/var/cache/knowledgebase/cache.sqlite"
		te.vars["KNOWLEDGEBASE_TOKEN_FILE"] = "/run/secrets/knowledgebase-token"
	}
	return te
}

// goldenOutput runs one case; the temporary home shows as @home.
func goldenOutput(t *testing.T, run goldenRun) (stdout, stderr string) {
	t.Helper()
	te := goldenEnv(t, run.tty)
	te.stdin = strings.NewReader(run.input(t))
	r := te.run(run.args...)
	if r.code != run.code {
		t.Fatalf("%s: exit %d, want %d\nstdout:\n%s\nstderr:\n%s", run.name, r.code, run.code, r.stdout, r.stderr)
	}
	home := te.vars["HOME"]
	return strings.ReplaceAll(r.stdout, home, "@home"), strings.ReplaceAll(r.stderr, home, "@home")
}

// describeOutput is every --describe answer: the tool's, the nouns', then
// each command's in name order.
func describeOutput(t *testing.T) string {
	t.Helper()
	te := newTestEnv(t)
	reg := commands()
	argsList := [][]string{{"--describe"}}
	for _, n := range reg.nouns {
		argsList = append(argsList, []string{n.Name, "--describe"})
	}
	for _, c := range reg.sorted() {
		argsList = append(argsList, append(strings.Fields(c.Name), "--describe"))
	}
	var b strings.Builder
	for _, args := range argsList {
		r := te.run(args...)
		if r.code != ExitOK || r.stderr != "" {
			t.Fatalf("%v = %+v", args, r)
		}
		b.WriteString(r.stdout)
	}
	return b.String()
}

func goldenFiles(run goldenRun) (stdout, stderr string) {
	ext := ".jsonl"
	if run.tty || run.text {
		ext = ".txt"
	}
	dir := filepath.Join("testdata", "golden")
	return filepath.Join(dir, run.name+ext), filepath.Join(dir, run.name+".err")
}

// readGolden reads a golden file; a missing one is empty output.
func readGolden(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func writeGolden(t *testing.T, path, content string) {
	t.Helper()
	if content == "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
		return
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestGoldenRuns(t *testing.T) {
	for _, run := range goldenRuns() {
		t.Run(run.name, func(t *testing.T) {
			stdout, stderr := goldenOutput(t, run)
			outPath, errPath := goldenFiles(run)
			if want := readGolden(t, outPath); stdout != want {
				t.Errorf("stdout differs from %s; rerun with UPDATE_GOLDEN=1 and review the diff\n--- got ---\n%s\n--- want ---\n%s", outPath, stdout, want)
			}
			if want := readGolden(t, errPath); stderr != want {
				t.Errorf("stderr differs from %s; rerun with UPDATE_GOLDEN=1 and review the diff\n--- got ---\n%s\n--- want ---\n%s", errPath, stderr, want)
			}
		})
	}
	path := filepath.Join("testdata", "golden", "describe.jsonl")
	if got, want := describeOutput(t), readGolden(t, path); got != want {
		t.Errorf("--describe answers differ from %s; rerun with UPDATE_GOLDEN=1\n--- got ---\n%s\n--- want ---\n%s", path, got, want)
	}
}

func TestUpdateGoldenRuns(t *testing.T) {
	if os.Getenv("UPDATE_GOLDEN") == "" {
		t.Skip("set UPDATE_GOLDEN=1 to rewrite internal/cli/testdata/golden")
	}
	for _, run := range goldenRuns() {
		stdout, stderr := goldenOutput(t, run)
		outPath, errPath := goldenFiles(run)
		writeGolden(t, outPath, stdout)
		writeGolden(t, errPath, stderr)
	}
	writeGolden(t, filepath.Join("testdata", "golden", "describe.jsonl"), describeOutput(t))
}

// tokenRE is a knowledgebase token's shape, kb_<prefix>_<secret>; an entry ID
// (kb_ and 26 characters) never matches it.
var tokenRE = regexp.MustCompile(`kb_[0-9A-Za-z]{8}_[0-9A-Za-z_-]+`)

// TestGoldensHoldNoSecrets: a golden is committed, so it may hold no token
// and no Authorization header.
func TestGoldensHoldNoSecrets(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "golden", "*"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no goldens: %v", err)
	}
	for _, file := range files {
		data := readGolden(t, file)
		if tokenRE.MatchString(data) || strings.Contains(data, "Bearer ") {
			t.Errorf("%s holds a token", file)
		}
	}
	if !tokenRE.MatchString("kb_"+strings.Repeat("a", 8)+"_"+strings.Repeat("s", 43)) || tokenRE.MatchString("kb_01jd0000000000000000000001") {
		t.Fatal("tokenRE")
	}
}

// recordSchemas compiles knowledgebase's schemas from schema/ and the report schemas kept
// in testdata/report, by kind.
func recordSchemas(t *testing.T) map[string]*jsonschema.Schema {
	t.Helper()
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	ids := map[string]string{}
	for _, pattern := range []string{filepath.Join("..", "..", "schema", "*.schema.json"), filepath.Join("testdata", "report", "*.schema.json")} {
		files, err := filepath.Glob(pattern)
		if err != nil || len(files) == 0 {
			t.Fatalf("no schemas match %s: %v", pattern, err)
		}
		for _, file := range files {
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
			if err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			id, _ := doc.(map[string]any)["$id"].(string)
			if id == "" {
				t.Fatalf("%s has no $id", file)
			}
			if err := compiler.AddResource(id, doc); err != nil {
				t.Fatalf("%s: %v", file, err)
			}
			ids[strings.TrimSuffix(filepath.Base(file), ".schema.json")] = id
		}
	}
	out := map[string]*jsonschema.Schema{}
	for kind, id := range ids {
		sch, err := compiler.Compile(id)
		if err != nil {
			t.Fatalf("%s: %v", id, err)
		}
		out[kind] = sch
	}
	return out
}

// TestGoldenRecordsValidate checks the records knowledgebase prints in the JSON Lines
// goldens against their kinds' schemas: knowledgebase's own, and report's problem and
// version. Records knowledgebase table passed through are the input's, kept byte for
// byte, so only knowledgebase's own problems among them are checked. report's command
// schema lags chainable-tools §5 (see testdata/report), so a command record is
// checked for the members it requires.
func TestGoldenRecordsValidate(t *testing.T) {
	schemas := recordSchemas(t)
	files := []string{filepath.Join("testdata", "golden", "describe.jsonl")}
	passThrough := map[string]bool{}
	for _, run := range goldenRuns() {
		if out, _ := goldenFiles(run); strings.HasSuffix(out, ".jsonl") {
			files = append(files, out)
			passThrough[out] = run.stdin != ""
		}
	}
	files = append(files, serverGoldenFiles()...)
	files = append(files, serverWriteGoldenFiles()...)
	files = append(files, serverPipelineGoldenFiles()...)
	files = append(files, lifecycleGoldenFiles()...)
	seen := map[string]bool{}
	for _, file := range files {
		content := readGolden(t, file)
		if content == "" {
			continue // a run with nothing on stdout
		}
		for i, line := range strings.Split(strings.TrimSuffix(content, "\n"), "\n") {
			doc, err := jsonschema.UnmarshalJSON(strings.NewReader(line))
			if err != nil {
				t.Fatalf("%s:%d: %v", file, i+1, err)
			}
			obj, ok := doc.(map[string]any)
			if !ok {
				t.Fatalf("%s:%d: not an object", file, i+1)
			}
			kind, _ := obj["kind"].(string)
			if _, isDescribe := obj["summary"]; kind == "" && isDescribe {
				continue // a --describe answer is not a record
			}
			if passThrough[file] && (kind != "problem" || obj["command"] != "knowledgebase") {
				continue
			}
			seen[kind] = true
			if kind == "command" {
				source, _ := obj["source"].(string)
				if obj["name"] == nil || obj["summary"] == nil || (source != "builtin" && source != "extension") {
					t.Errorf("%s:%d: command record = %s", file, i+1, line)
				}
				continue
			}
			sch := schemas[kind]
			if sch == nil {
				t.Errorf("%s:%d: no schema for kind %q", file, i+1, kind)
				continue
			}
			if err := sch.Validate(doc); err != nil {
				t.Errorf("%s:%d: %s does not validate: %v", file, i+1, kind, err)
			}
		}
	}
	for _, kind := range []string{
		"problem", "version", "command", "kb-config", "kb-entry", "kb-type", "kb-key", "kb-revision",
		"kb-log", "kb-status", "kb-sync", "kb-server-info", "kb-cache", "kb-render", "finding",
	} {
		if !seen[kind] {
			t.Errorf("no golden holds a %s record", kind)
		}
	}
}
