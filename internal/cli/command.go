package cli

import (
	"sort"
)

// Command is one entry of the command table. It is the only place that
// holds an entry's metadata: newtool.go makes one cobra command per entry and
// chainkit's shared cli generates help, --describe, the listing and completion
// from that tree, so they cannot drift apart (cli-tools §2).
type Command struct {
	// Name is the command as typed after knowledgebase: "table", or "config get" for a
	// noun's action.
	Name string
	// Summary is one line in sentence case without a full stop.
	Summary string
	// Usage is the one-line synopsis after "knowledgebase ".
	Usage string
	// Input and Output are records, <format> or empty (chainable-tools §5).
	Input  string
	Output string
	// Roles are the pipeline positions it can take.
	Roles []string
	// Flags are the command's own flags; the global flags apply too.
	Flags []Flag
	// Notes is the help text after the flags, in paragraphs.
	Notes string
	// Args says how positional arguments complete.
	Args Complete
	// FlagsFirst stops flag parsing at the first argument, for commands
	// whose values may start with "-" (entry set).
	FlagsFirst bool
	// NoTables keeps records as JSON Lines on a terminal too: a pipeline
	// source such as match must not draw a table.
	NoTables bool
	// Run does the work and returns the exit code.
	Run func(*Context) int
}

// Flag is one flag of a command.
type Flag struct {
	// Name is the long name without dashes.
	Name string
	// Value is the placeholder for a flag that takes a value, as "<file>";
	// empty for a switch.
	Value string
	// Help is one line.
	Help string
	// Repeat lets the flag be given more than once; every value is kept.
	Repeat bool
	// Short is a one-letter alias; only -h exists.
	Short string
	// Complete says how the flag's value completes.
	Complete Complete
}

// Complete is a kind of completion candidate.
type Complete string

// Completion kinds. Data kinds (types, tags, entries, formats, emits) come
// from the cache, read-only and with a short timeout; changes come in step
// 11.
const (
	CompleteNone     Complete = ""
	CompleteFiles    Complete = "files"
	CompleteCommands Complete = "commands"
	CompleteConfig   Complete = "config"
	CompleteType     Complete = "type"
	CompleteKey      Complete = "key"
	CompleteTag      Complete = "tag"
	CompleteEntry    Complete = "entry"
	CompleteChange   Complete = "change"
	CompleteStatus   Complete = "status"
	CompleteShell    Complete = "shell"
	CompleteFormat   Complete = "format"
	CompleteEmit     Complete = "emit"
)

// Noun groups the actions of one kind of thing.
type Noun struct {
	Name    string
	Summary string
}

// Global flags apply to every command (.design/10-cli.md).
var globalFlags = []Flag{
	{Name: "config", Value: "<file>", Help: "Settings file laid over the user's", Complete: CompleteFiles},
	{Name: "data", Value: "<dir>", Help: "Local data directory for the solo database", Complete: CompleteFiles},
	{Name: "server", Value: "<url>", Help: "Server URL, over the configured one"},
	{Name: "token-file", Value: "<file>", Help: "Token file, over the configured one", Complete: CompleteFiles},
	{Name: "cookie-file", Value: "<file>", Help: "Cookie header file, over the configured one (mode 0600)", Complete: CompleteFiles},
	{Name: "offline", Help: "Read from the cache only; never contact the server"},
	{Name: "json", Help: "JSON Lines on stdout even on a terminal"},
	{Name: "strict", Help: "Warnings make the exit code 1"},
	{Name: "help", Short: "h", Help: "Usage on stdout"},
	{Name: "describe", Help: "One JSON line describing the command"},
}

// registry is the command table.
type registry struct {
	nouns    []Noun
	commands []*Command
}

func (r *registry) add(c *Command) { r.commands = append(r.commands, c) }

// noun returns the noun with this name.
func (r *registry) noun(name string) *Noun {
	for i := range r.nouns {
		if r.nouns[i].Name == name {
			return &r.nouns[i]
		}
	}
	return nil
}

// sorted lists every command in name order.
func (r *registry) sorted() []*Command {
	out := append([]*Command(nil), r.commands...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// globalFlag returns the global flag with this long or short name.
func globalFlag(name string) (Flag, bool) {
	for _, f := range globalFlags {
		if f.Name == name || f.Short == name {
			return f, true
		}
	}
	return Flag{}, false
}

// flag finds a flag among the command's and the globals, by long or short
// name.
func (c *Command) flag(name string) (Flag, bool) {
	for _, f := range c.Flags {
		if f.Name == name || (f.Short != "" && f.Short == name) {
			return f, true
		}
	}
	for _, f := range globalFlags {
		if f.Name == name || (f.Short != "" && f.Short == name) {
			return f, true
		}
	}
	return Flag{}, false
}
