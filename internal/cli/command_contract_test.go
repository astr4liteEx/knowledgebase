package cli

import (
	"encoding/json"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestCommandMetadataForPipelineStages(t *testing.T) {
	te := newTestEnv(t)
	for _, tc := range []struct {
		name   string
		input  string
		output string
		roles  []string
	}{
		{name: "table", input: "records", output: "records", roles: []string{"filter"}},
		{name: "completion", output: "text", roles: []string{"source"}},
		// Render's output is selected at runtime: documents, or records with
		// --json/--format json. A scalar description cannot name both.
		{name: "render", roles: []string{"source"}},
		{name: "match", input: "records", output: "records", roles: []string{"source", "converter"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := te.run(tc.name, "--describe")
			if r.code != ExitOK || r.stderr != "" {
				t.Fatalf("describe = %+v", r)
			}
			var desc struct {
				Input  string   `json:"input"`
				Output string   `json:"output"`
				Roles  []string `json:"roles"`
			}
			if err := json.Unmarshal([]byte(r.stdout), &desc); err != nil {
				t.Fatal(err)
			}
			if desc.Input != tc.input || desc.Output != tc.output || !reflect.DeepEqual(desc.Roles, tc.roles) {
				t.Fatalf("describe = %+v; want input=%q output=%q roles=%v", desc, tc.input, tc.output, tc.roles)
			}
		})
	}
}

// Metadata and help must describe the same built-in commands after the CLI
// moves to a new command implementation. No registry internals are used.
func TestCommandMetadataAndHelpAgree(t *testing.T) {
	te := newTestEnv(t)
	te.stdin = forbiddenRead{}
	listing := te.run("help", "--json")
	if listing.code != ExitOK || listing.stderr != "" {
		t.Fatalf("help --json = %+v", listing)
	}
	commands := records(t, listing.stdout)
	if len(commands) < 20 {
		t.Fatalf("help omitted built-ins: %s", listing.stdout)
	}
	seen := make(map[string]bool)
	for _, rec := range commands {
		if rec["kind"] != "command" || rec["source"] != "builtin" {
			t.Fatalf("not a built-in command record: %v", rec)
		}
		name, ok := rec["name"].(string)
		if !ok || name == "" || seen[name] {
			t.Fatalf("missing or duplicate command name: %v", rec)
		}
		seen[name] = true
		t.Run(name, func(t *testing.T) {
			words := strings.Fields(name)
			r := te.run(append(append([]string{}, words...), "--describe")...)
			if r.code != ExitOK || r.stderr != "" || strings.Count(r.stdout, "\n") != 1 {
				t.Fatalf("--describe = %+v", r)
			}
			var desc map[string]any
			if err := json.Unmarshal([]byte(r.stdout), &desc); err != nil {
				t.Fatalf("--describe is not JSON: %v", err)
			}
			for _, key := range []string{"summary", "usage", "input", "output", "roles"} {
				if !reflect.DeepEqual(rec[key], desc[key]) {
					t.Errorf("%s differs: help=%v, describe=%v", key, rec[key], desc[key])
				}
			}

			direct := te.run(append(append([]string{}, words...), "--help")...)
			viaHelp := te.run(append([]string{"help"}, words...)...)
			want := "knowledgebase " + name
			if direct.code != ExitOK || viaHelp.code != ExitOK ||
				direct.stderr != "" || viaHelp.stderr != "" ||
				!strings.Contains(direct.stdout, want) || !strings.Contains(viaHelp.stdout, want) {
				t.Fatalf("help entry points differ: direct=%+v via help=%+v", direct, viaHelp)
			}
		})
	}
	entries, err := os.ReadDir(te.vars["HOME"])
	if err != nil || len(entries) != 0 {
		t.Fatalf("help or describe modified the empty home: %v, %v", entries, err)
	}
}

// Help and descriptions must not consume input, including when stdin is open.
type forbiddenRead struct{}

func (forbiddenRead) Read([]byte) (int, error) {
	panic("metadata command read stdin")
}

var _ io.Reader = forbiddenRead{}
