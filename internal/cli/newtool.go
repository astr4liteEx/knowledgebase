package cli

import (
	"context"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	ckcli "github.com/astr4liteEx/chainkit/cli"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

// toolSummary is the root help's one-line summary; toolLong is the rest.
const toolSummary = "Query, sync and propose changes to a knowledge base"

const toolLong = "Query, sync and propose changes to a knowledge base.\n\n" +
	"Records go to stdout as JSON Lines when it is a pipe, and as tables on a terminal. " +
	"Run chains with set -o pipefail. knowledgebase help --json lists the built-in commands and the " +
	"extensions on PATH; knowledgebase <command> --help gives a command's flags."

type envContextKey struct{}

// withEnv carries one invocation's Env to the command wrappers.
func withEnv(ctx context.Context, env *Env) context.Context {
	return context.WithValue(ctx, envContextKey{}, env)
}

// envFrom returns the Env Run put in ctx.
func envFrom(ctx context.Context) *Env {
	env, _ := ctx.Value(envContextKey{}).(*Env)
	return env
}

// newTool builds knowledgebase's shared chainkit command tree. Commands are made afresh
// for every run, as chainkit's cli.Tool expects.
func newTool(env *Env) *ckcli.Tool {
	return &ckcli.Tool{
		Name:            "knowledgebase",
		Summary:         toolSummary,
		Long:            toolLong,
		Version:         version.Get(),
		Format:          api.Version,
		SchemaVersions:  domain.SchemaVersions(),
		Commands:        cobraCommands(commands()),
		Globals:         registerGlobals,
		Env:             env.Environ,
		Path:            env.getenv("PATH"),
		DescribeTimeout: env.DescribeTimeout,
		Self:            env.Self,
		RunExtension:    env.RunExtension,
	}
}

// registerGlobals adds knowledgebase's flags to chainkit's root command. --json is
// already there.
func registerGlobals(root *cobra.Command) {
	f := root.PersistentFlags()
	f.String("config", "", "Settings file laid over the user's")
	f.String("data", "", "Local data directory for the solo database")
	f.String("server", "", "Server URL, over the configured one")
	f.String("token-file", "", "Token file, over the configured one")
	f.String("cookie-file", "", "Cookie header file, over the configured one (mode 0600)")
	f.Bool("offline", false, "Read from the cache only; never contact the server")
	f.Bool("strict", false, "Warnings make the exit code 1")
}

// cobraCommands turns the command table into one cobra entry per command,
// with a noun as the parent of its actions.
func cobraCommands(reg *registry) []*cobra.Command {
	var out []*cobra.Command
	byName := map[string]*cobra.Command{}
	for _, spec := range reg.commands {
		words := strings.Fields(spec.Name)
		if len(words) == 1 {
			c := commandFor(spec, spec.Usage)
			out = append(out, c)
			byName[spec.Name] = c
			continue
		}
		noun := words[0]
		parent := byName[noun]
		if parent == nil {
			summary := noun
			if n := reg.noun(noun); n != nil {
				summary = n.Summary
			}
			parent = &cobra.Command{
				Use:   noun,
				Short: summary,
				RunE:  nounRunE,
			}
			out = append(out, parent)
			byName[noun] = parent
		}
		use := strings.TrimPrefix(spec.Usage, noun+" ")
		var example string
		if i := strings.Index(use, " | "); i >= 0 {
			example = "knowledgebase " + spec.Usage
			use = use[:i]
		}
		c := commandFor(spec, use)
		if example != "" {
			c.Example = example
		}
		parent.AddCommand(c)
		byName[spec.Name] = c
	}
	return out
}

// nounRunE shows a bare noun's help on stderr and exits 2, as before. An
// unknown action is a usage error, not an argument to the noun.
func nounRunE(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return ckcli.Usagef("%s has no action %s", cmd.Name(), Clean(args[0]))
	}
	cmd.SetOut(cmd.ErrOrStderr())
	_ = cmd.Help()
	return ckcli.Exit(ExitUsage, nil)
}

// commandFor builds one runnable entry and its flags.
func commandFor(spec *Command, use string) *cobra.Command {
	c := &cobra.Command{
		Use:         use,
		Short:       spec.Summary,
		Long:        strings.TrimSpace(spec.Notes),
		Annotations: annotations(spec),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runSpec(spec, cmd, args)
		},
	}
	for _, f := range spec.Flags {
		registerFlag(c, f)
	}
	if spec.FlagsFirst {
		c.Flags().SetInterspersed(false)
	}
	if spec.Args != CompleteNone {
		c.ValidArgsFunction = completionFor(spec.Args)
	}
	return c
}

// annotations are a command's pipeline metadata for --describe and help.
func annotations(spec *Command) map[string]string {
	a := map[string]string{}
	if spec.Input != "" {
		a[ckcli.InputAnnotation] = spec.Input
	}
	if spec.Output != "" {
		a[ckcli.OutputAnnotation] = spec.Output
	}
	if len(spec.Roles) > 0 {
		a[ckcli.RolesAnnotation] = strings.Join(spec.Roles, ",")
	}
	return a
}

// registerFlag adds one command flag. A flag with no value is a switch.
func registerFlag(c *cobra.Command, f Flag) {
	help := f.Help
	if f.Repeat {
		help += " (repeatable)"
	}
	switch {
	case f.Value == "":
		c.Flags().Bool(f.Name, false, help)
	case f.Repeat:
		c.Flags().StringArray(f.Name, nil, help)
	default:
		c.Flags().String(f.Name, "", help)
	}
	if f.Complete != CompleteNone {
		_ = c.RegisterFlagCompletionFunc(f.Name, completionFor(f.Complete))
	}
}

// runSpec runs one command with a Context built from its cobra invocation,
// and maps knowledgebase's exit codes to chainkit's.
func runSpec(spec *Command, cmd *cobra.Command, args []string) error {
	env := envFrom(cmd.Context())
	flags := flagsFrom(cmd, spec)
	jsonOut := flags.Bool("json")
	tables := env.StdoutTTY && !jsonOut && spec.Output == "records" && !spec.NoTables
	c := &Context{
		Ctx: cmd.Context(), Env: env, Cmd: spec, Args: args, Flags: flags,
		Out:  newOutput(cmd.OutOrStdout(), env.stdoutStyle(), tables),
		Diag: newDiag(cmd.ErrOrStderr(), env.stderrStyle(), env.StderrTTY),
		JSON: jsonOut, Strict: flags.Bool("strict"), Offline: flags.Bool("offline"),
	}
	code := spec.Run(c)
	if err := c.Out.finish(); err != nil {
		c.Diag.Errorf("write output: %v", err)
		code = ExitFailed
	}
	c.Diag.totals()
	if code == ExitOK && (c.Diag.Errors() > 0 || (c.Strict && c.Diag.Warnings() > 0)) {
		code = ExitProblems
	}
	switch code {
	case ExitOK:
		return nil
	case ExitProblems:
		return ckcli.ErrProblems
	default:
		return ckcli.Exit(code, nil)
	}
}

// flagsFrom collects the given command and global flags by name, as the
// command bodies read them.
func flagsFrom(cmd *cobra.Command, spec *Command) *Flags {
	flags := &Flags{values: map[string][]string{}}
	add := func(f Flag) {
		if !cmd.Flags().Changed(f.Name) {
			return
		}
		switch {
		case f.Value == "":
			v, _ := cmd.Flags().GetBool(f.Name)
			flags.values[f.Name] = []string{strconv.FormatBool(v)}
		case f.Repeat:
			vs, _ := cmd.Flags().GetStringArray(f.Name)
			flags.values[f.Name] = vs
		default:
			v, _ := cmd.Flags().GetString(f.Name)
			flags.values[f.Name] = []string{v}
		}
	}
	for _, f := range spec.Flags {
		add(f)
	}
	for _, f := range globalFlags {
		add(f)
	}
	return flags
}
