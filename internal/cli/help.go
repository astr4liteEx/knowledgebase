package cli

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"

	"github.com/astr4liteEx/kb/internal/jsonl"
	"github.com/astr4liteEx/kb/internal/version"
)

const (
	toolSummary = "Query, sync and propose changes to a knowledge base"
	toolUsage   = "kb <command> [flags] [args]"
)

// description is a --describe answer (chainable-tools §5).
type description struct {
	Summary string   `json:"summary"`
	Usage   string   `json:"usage,omitempty"`
	Version string   `json:"version,omitempty"`
	Input   string   `json:"input,omitempty"`
	Output  string   `json:"output,omitempty"`
	Roles   []string `json:"roles,omitempty"`
}

func toolDescribe() description {
	return description{Summary: toolSummary, Usage: toolUsage, Version: version.Get()}
}

func commandDescribe(c *Command) description {
	return description{
		Summary: c.Summary, Usage: "kb " + c.Usage, Version: version.Get(),
		Input: c.Input, Output: c.Output, Roles: c.Roles,
	}
}

// nounDescribe describes a noun as rpt describes one of its own (rpt's
// command schema): its usage is the noun's, then each action's, joined by
// " | ".
func nounDescribe(reg *registry, n *Noun) description {
	usage := []string{"kb " + n.Name + " <action>"}
	for _, c := range reg.actions(n.Name) {
		usage = append(usage, "kb "+c.Usage)
	}
	return description{Summary: n.Summary, Usage: strings.Join(usage, " | "), Version: version.Get()}
}

func printDescribe(env *Env, d description) int {
	if err := jsonl.NewWriter(env.Stdout).Encode(d); err != nil && !isBrokenPipe(err) {
		return ExitFailed
	}
	return ExitOK
}

// topLevel lists what can follow kb: commands and nouns, by name.
type topLevel struct {
	name, summary string
}

func (r *registry) topLevel() []topLevel {
	var out []topLevel
	for _, n := range r.nouns {
		out = append(out, topLevel{n.Name, n.Summary})
	}
	for _, c := range r.commands {
		if !strings.Contains(c.Name, " ") && !strings.HasPrefix(c.Name, "__") {
			out = append(out, topLevel{c.Name, c.Summary})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func toolHelp(reg *registry, st Style) string {
	var b strings.Builder
	fmt.Fprintf(&b, "kb %s: %s\n\nusage: %s\n\ncommands:\n", version.Get(), strings.ToLower(toolSummary[:1])+toolSummary[1:], toolUsage)
	for _, t := range reg.topLevel() {
		fmt.Fprintf(&b, "  %-10s %s\n", t.name, t.summary)
	}
	b.WriteString("\nglobal flags:\n")
	writeFlags(&b, globalFlags)
	b.WriteString("\n" + wrap("kb help lists the extensions on PATH too, and kb <command> --help gives a command's flags. "+
		"Records go to stdout as JSON Lines when it is a pipe, and as tables on a terminal. "+
		"Run chains with set -o pipefail.", st.wrapWidth()) + "\n")
	return b.String()
}

func nounHelp(reg *registry, n *Noun, st Style) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s.\n\nusage: kb %s <action> [flags] [args]\n\nactions:\n", n.Summary, n.Name)
	for _, c := range reg.actions(n.Name) {
		fmt.Fprintf(&b, "  %-10s %s\n", strings.TrimPrefix(c.Name, n.Name+" "), c.Summary)
	}
	b.WriteString("\n" + wrap("kb "+n.Name+" <action> --help gives an action's flags.", st.wrapWidth()) + "\n")
	return b.String()
}

func commandHelp(c *Command, st Style) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s.\n\nusage: kb %s\n", c.Summary, c.Usage)
	if len(c.Flags) > 0 {
		b.WriteString("\nflags:\n")
		writeFlags(&b, c.Flags)
	}
	b.WriteString("\nglobal flags:\n")
	writeFlags(&b, globalFlags)
	if c.Notes != "" {
		b.WriteString("\n" + wrap(strings.TrimSpace(c.Notes), st.wrapWidth()) + "\n")
	}
	return b.String()
}

func writeFlags(w io.Writer, flags []Flag) {
	for _, f := range flags {
		name := "--" + f.Name
		if f.Short != "" {
			name = "-" + f.Short + ", " + name
		}
		if f.Value != "" {
			name += " " + f.Value
		}
		help := f.Help
		if f.Repeat {
			help += " (repeatable)"
		}
		fmt.Fprintf(w, "  %-24s %s\n", name, help)
	}
}

// commandRecord is rpt's command record, which kb help prints for each
// built-in and extension. rpt owns the kind; kb names its extensions
// "extension" as its glossary does, as nessie does.
type commandRecord struct {
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	Source   string   `json:"source"`
	Path     string   `json:"path,omitempty"`
	Shadowed bool     `json:"shadowed,omitempty"`
	Summary  string   `json:"summary,omitempty"`
	Usage    string   `json:"usage,omitempty"`
	Version  string   `json:"version,omitempty"`
	Input    string   `json:"input,omitempty"`
	Output   string   `json:"output,omitempty"`
	Roles    []string `json:"roles,omitempty"`
}

func helpCommand() *Command {
	return &Command{
		Name:    "help",
		Summary: "List the commands, built in and on PATH, or show one command's help",
		Usage:   "help [<command>]",
		Output:  "records",
		Roles:   []string{"source"},
		Args:    CompleteCommands,
		Notes: "With no command, prints a command record for each built-in, then each kb-<name> extension on PATH, " +
			"described by its own --describe (2 seconds each). An extension a built-in shadows is marked. " +
			"With a command, prints its help, or the extension's --help.",
		Run: runHelp,
	}
}

func runHelp(c *Context) int {
	reg := commands()
	if len(c.Args) > 0 {
		name := strings.Join(c.Args, " ")
		if cmd := reg.find(name); cmd != nil {
			io.WriteString(c.Env.Stdout, commandHelp(cmd, c.Out.Style()))
			return ExitOK
		}
		if n := reg.noun(name); n != nil {
			io.WriteString(c.Env.Stdout, nounHelp(reg, n, c.Out.Style()))
			return ExitOK
		}
		if len(c.Args) == 1 {
			if path, ok := lookupExtension(c.Env, c.Args[0]); ok {
				return extensionHelp(c, path)
			}
		}
		return c.Usage("no command or extension named %s", Clean(name))
	}
	for _, cmd := range reg.sorted() {
		if strings.HasPrefix(cmd.Name, "__") {
			continue
		}
		_ = c.Out.Record(commandRecord{
			Kind: "command", Name: cmd.Name, Source: "builtin", Summary: cmd.Summary,
			Usage: "kb " + cmd.Usage, Input: cmd.Input, Output: cmd.Output, Roles: cmd.Roles,
		})
	}
	exts := discoverExtensions(c.Env)
	described := make([]description, len(exts))
	errs := make([]error, len(exts))
	var wg sync.WaitGroup
	for i, ext := range exts {
		wg.Add(1)
		go func(i int, path string) {
			defer wg.Done()
			described[i], errs[i] = describeExtension(c.Ctx, c.Env, path)
		}(i, ext.path)
	}
	wg.Wait()
	for i, ext := range exts {
		rec := commandRecord{Kind: "command", Name: ext.name, Source: "extension", Path: ext.path, Shadowed: reg.builtin(ext.name)}
		if errs[i] != nil {
			c.Diag.Warnf("extension %s: %v", ext.name, errs[i])
		} else {
			d := described[i]
			rec.Summary, rec.Usage, rec.Version, rec.Input, rec.Output, rec.Roles = d.Summary, d.Usage, d.Version, d.Input, d.Output, d.Roles
		}
		if c.Out.Record(rec) != nil || c.Out.Broken() {
			break
		}
	}
	return ExitOK
}
