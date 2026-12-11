package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/jsonl"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

// commands is the command table. Commands are built by functions rather
// than package variables because help refers back to the table.
func commands() *registry {
	r := &registry{nouns: []Noun{
		{Name: "cache", Summary: "Check and empty the local cache"},
		{Name: "change", Summary: "Read changes and decide on them"},
		{Name: "config", Summary: "Read and change knowledgebase's settings"},
		{Name: "entry", Summary: "Read entries, propose changes and see their history"},
		{Name: "key", Summary: "Read and author key definitions"},
		{Name: "lifecycle", Summary: "Look up hardware and software lifecycle evidence"},
		{Name: "server", Summary: "Log in to a knowledgebase-server and show it"},
		{Name: "type", Summary: "Read and author type definitions"},
	}}
	for _, c := range []*Command{
		cacheClearCommand(), cacheVerifyCommand(),
		changeApproveCommand(), changeForceCommand(), changeGetCommand(),
		changeRecheckCommand(), changeRejectCommand(), changeWithdrawCommand(),
		configGetCommand(), configSetCommand(), configUnsetCommand(),
		entryAddCommand(), entryGetCommand(), entryHistoryCommand(), entryPickCommand(),
		entryRemoveCommand(), entryRevertCommand(), entrySetCommand(),
		entryUnsetCommand(),
		keyGetCommand(), keyRemoveCommand(), keySetCommand(), lifecycleGetCommand(), logCommand(), matchCommand(), renderCommand(),
		serverInfoCommand(), serverLoginCommand(), serverLogoutCommand(),
		statusCommand(), syncCommand(), tableCommand(), typeGetCommand(), typeRemoveCommand(), typeSetCommand(), versionCommand(),
	} {
		r.add(c)
	}
	return r
}

func tableCommand() *Command {
	return &Command{
		Name:    "table",
		Summary: "Draw records as tables on a terminal, and pass them on unchanged elsewhere",
		Usage:   "table [<file>...]",
		Input:   "records",
		Output:  "records",
		Roles:   []string{"filter"},
		Args:    CompleteFiles,
		Notes: "Reads records from the files named, or from stdin. On a terminal each kind knowledgebase knows becomes a table, " +
			"other records follow as lines, and problem records are shown on stderr. Anywhere else every record passes " +
			"through byte for byte. Upstream problems do not change this command's exit status, even with --strict. " +
			"A malformed line is reported with its line number and makes the exit code 1; the other records still come out. " +
			"Example: knowledgebase entry get --json | jq -c 'select(.type==\"command\")' | knowledgebase table",
		Run: runTable,
	}
}

func runTable(c *Context) int {
	if len(c.Args) == 0 && c.Env.StdinTTY {
		return c.Usage("no input: pipe records in, or name a file")
	}
	inputs := c.Args
	if len(inputs) == 0 {
		inputs = []string{"-"}
	}
	if countOf(inputs, "-") > 1 {
		return c.Usage("- (stdin) may be given once")
	}
	failed := false
	for _, name := range inputs {
		var r io.Reader = c.Env.Stdin
		if name != "-" {
			f, err := os.Open(name)
			if err != nil {
				c.Problem(domain.Problem{Path: name, Rule: domain.RuleInput, Level: domain.LevelError, Message: err.Error()})
				failed = true
				continue
			}
			defer f.Close()
			r = f
		}
		if c.tableStream(name, r) {
			failed = true
		}
		if c.Out.Broken() {
			break
		}
	}
	if failed {
		return ExitProblems
	}
	return ExitOK
}

func countOf(list []string, s string) int {
	n := 0
	for _, item := range list {
		if item == s {
			n++
		}
	}
	return n
}

// tableStream shows one stream's records and reports errors it found itself.
func (c *Context) tableStream(name string, r io.Reader) bool {
	failed := false
	reader := jsonl.NewReader(r)
	for {
		line, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return failed
		}
		var malformed *jsonl.LineError
		if errors.As(err, &malformed) {
			failed = true
			c.Problem(domain.Problem{Path: name, Line: malformed.Line, Rule: domain.RuleInput, Level: domain.LevelError, Message: malformed.Err.Error()})
			continue
		}
		if err != nil {
			c.Diag.Errorf("read %s: %v", name, err)
			return true
		}
		if line.Kind == domain.KindProblem {
			var p domain.Problem
			if json.Unmarshal(line.Raw, &p) == nil {
				if c.Out.Tables() {
					// On a terminal a problem is stderr text, as knowledgebase's own are.
					c.Diag.forwardedProblem(p)
					continue
				}
			}
		}
		if err := c.Out.Raw(line.Raw); err != nil {
			c.Diag.Errorf("write: %v", err)
			return true
		}
		if c.Out.Broken() {
			return failed
		}
	}
}

func versionCommand() *Command {
	return &Command{
		Name:    "version",
		Summary: "Print knowledgebase's version, its API version and its record schema versions",
		Usage:   "version [--json]",
		Output:  "records",
		Roles:   []string{"source"},
		Notes: "--json prints report's version record: version, schema_version, format (the API version knowledgebase speaks), " +
			"and knowledgebase's name, api and the schema_version of each record kind it owns.",
		Run: runVersion,
	}
}

// versionRecord is report's version record as knowledgebase fills it (scanparse does the
// same): format is the API version knowledgebase reads.
type versionRecord struct {
	Kind           string         `json:"kind"`
	Name           string         `json:"name"`
	Version        string         `json:"version"`
	SchemaVersion  int            `json:"schema_version"`
	Format         int            `json:"format"`
	API            int            `json:"api"`
	SchemaVersions map[string]int `json:"schema_versions"`
}

func runVersion(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("version takes no arguments")
	}
	if !c.JSON {
		fmt.Fprintf(c.Env.Stdout, "knowledgebase %s\napi %d, record schemas %d\n", version.Get(), api.Version, domain.SchemaVersion)
		return ExitOK
	}
	kinds := domain.SchemaVersions()
	// knowledgebase also newly produces the shared command and version records, and
	// the problems it finds itself. Advertise their schema versions too;
	// version's own is fixed at 1 by the chainkit schema.
	for kind, v := range map[string]int{"command": 1, "problem": 1, "version": 1} {
		kinds[kind] = v
	}
	names := make([]string, 0, len(kinds))
	for kind := range kinds {
		names = append(names, kind)
	}
	sort.Strings(names)
	_ = c.Out.Record(versionRecord{
		Kind: "version", Name: "knowledgebase", Version: version.Get(), SchemaVersion: domain.SchemaVersion,
		Format: api.Version, API: api.Version, SchemaVersions: kinds,
	})
	return ExitOK
}
