package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/astr4liteEx/kb/internal/domain"
	"github.com/astr4liteEx/kb/internal/term"
)

// Env is one invocation's world: its streams and what kb knows about them,
// the environment and the clock. Tests build one directly.
type Env struct {
	Stdin     io.Reader
	Stdout    io.Writer
	Stderr    io.Writer
	StdinTTY  bool
	StdoutTTY bool
	StderrTTY bool
	// Width is stdout's terminal width in columns; 0 is unknown.
	Width int
	// Getenv reads the environment; Environ lists it for an extension.
	Getenv  func(string) string
	Environ func() []string
	// Self is this binary's absolute path, given to extensions as KB_BIN.
	Self string
	Now  func() time.Time
	// DescribeTimeout is how long an extension gets to answer --describe.
	DescribeTimeout time.Duration
	// ReadSecret shows prompt and reads one line from the terminal on stdin
	// without echoing it, for kb server login's token prompt. nil means
	// there is no way to.
	ReadSecret func(prompt string) (string, error)
}

// describeTimeout is the chainable-tools limit for --describe.
const describeTimeout = 2 * time.Second

// Main runs kb with the process's own streams and environment.
func Main(args []string) int {
	// With SIGPIPE caught, a write to a closed pipe fails with EPIPE, which
	// kb treats as a quiet end (kb ... | head -1), instead of being killed.
	// A caught signal is reset in a child, so extensions keep the default.
	signal.Notify(make(chan os.Signal, 1), syscall.SIGPIPE)
	env := &Env{
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr,
		StdinTTY: term.IsTerminal(os.Stdin), StdoutTTY: term.IsTerminal(os.Stdout), StderrTTY: term.IsTerminal(os.Stderr),
		Width:  term.Width(os.Stdout, os.Getenv),
		Getenv: os.Getenv, Environ: os.Environ, Self: selfPath(), Now: time.Now,
		DescribeTimeout: describeTimeout,
		ReadSecret:      func(prompt string) (string, error) { return term.ReadPassword(os.Stdin, os.Stderr, prompt) },
	}
	return Run(context.Background(), env, args)
}

func selfPath() string {
	exe, err := os.Executable()
	if err != nil {
		return "kb"
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		return resolved
	}
	return exe
}

func (e *Env) getenv(key string) string {
	if e.Getenv == nil {
		return ""
	}
	return e.Getenv(key)
}

// colorAllowed is false under NO_COLOR (set to anything) or TERM=dumb.
func (e *Env) colorAllowed() bool {
	return e.getenv("NO_COLOR") == "" && e.getenv("TERM") != "dumb"
}

func (e *Env) stdoutStyle() Style {
	return Style{Color: e.StdoutTTY && e.colorAllowed(), Width: e.Width}
}

func (e *Env) stderrStyle() Style {
	return Style{Color: e.StderrTTY && e.colorAllowed(), Width: e.Width}
}

// Context is what a command's Run gets.
type Context struct {
	Ctx   context.Context
	Env   *Env
	Cmd   *Command
	Args  []string
	Flags *Flags
	Out   *Output
	Diag  *Diag
	// JSON, Strict and Offline are the global switches.
	JSON    bool
	Strict  bool
	Offline bool

	cfg     *Config
	cfgErr  error
	cfgDone bool
}

// Config loads the settings once, with --config, --server and --token-file
// laid over them.
func (c *Context) Config() (*Config, error) {
	if !c.cfgDone {
		flags := map[string]string{}
		for _, name := range []string{"server", "token-file"} {
			if c.Flags.Has(name) {
				flags[name] = c.Flags.String(name)
			}
		}
		c.cfg, c.cfgErr = LoadConfig(c.Env.getenv, c.Flags.String("config"), flags)
		c.cfgDone = true
	}
	return c.cfg, c.cfgErr
}

// Problem reports a problem: a stderr line now, a problem record after the
// good records. A problem kb found names kb as its command; one that came
// from elsewhere, such as a server-side check, keeps the command it has
// (cli-tools §5).
func (c *Context) Problem(p domain.Problem) {
	if p.Command == "" {
		p.Command = "kb"
	}
	if p.Kind == "" {
		p.Kind = domain.KindProblem
	}
	c.Diag.Problem(p)
	c.Out.queue(p)
}

// Usage reports a usage error with the command's usage line: exit 2.
func (c *Context) Usage(format string, args ...any) int {
	fmt.Fprintf(c.Env.Stderr, "kb: %s: %s\nusage: kb %s\n", c.Cmd.Name, fmt.Sprintf(format, args...), c.Cmd.Usage)
	return ExitUsage
}

// Fail reports that the work could not be done: exit 3.
func (c *Context) Fail(err error) int {
	c.Diag.Errorf("%v", err)
	return ExitFailed
}

// Run is kb: it dispatches args to a built-in command, an extension or a
// usage error, and returns the exit code.
func Run(ctx context.Context, env *Env, args []string) int {
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.DescribeTimeout == 0 {
		env.DescribeTimeout = describeTimeout
	}
	reg := commands()
	if len(args) == 0 {
		io.WriteString(env.Stderr, toolHelp(reg, env.stderrStyle()))
		return ExitUsage
	}
	if args[0] == "__complete" || args[0] == "__completeNoDesc" {
		return complete(ctx, env, reg, args[1:], args[0] == "__complete")
	}
	words, rest, first, err := splitCommand(reg, args)
	if err != nil {
		fmt.Fprintf(env.Stderr, "kb: %v (see kb --help)\n", err)
		return ExitUsage
	}
	if len(words) == 0 {
		switch {
		case hasFlag(rest, "--describe"):
			return printDescribe(env, toolDescribe())
		case hasFlag(rest, "--help", "-h"):
			io.WriteString(env.Stdout, toolHelp(reg, env.stdoutStyle()))
			return ExitOK
		case hasFlag(rest, "--version"):
			return runCommand(ctx, env, reg.find("version"), withoutFlag(rest, "--version"))
		}
		io.WriteString(env.Stderr, toolHelp(reg, env.stderrStyle()))
		return ExitUsage
	}
	if !reg.builtin(words[0]) {
		path, ok := lookupExtension(env, words[0])
		if !ok {
			fmt.Fprintf(env.Stderr, "kb: unknown command %s: not built in, and no kb-%s on PATH (see kb help)\n", Clean(words[0]), Clean(words[0]))
			return ExitUsage
		}
		return runExtension(ctx, env, path, without(args, first))
	}
	if noun := reg.noun(words[0]); noun != nil {
		if len(words) == 1 {
			switch {
			case hasFlag(rest, "--describe"):
				return printDescribe(env, nounDescribe(reg, noun))
			case hasFlag(rest, "--help", "-h"):
				io.WriteString(env.Stdout, nounHelp(reg, noun, env.stdoutStyle()))
				return ExitOK
			}
			io.WriteString(env.Stderr, nounHelp(reg, noun, env.stderrStyle()))
			return ExitUsage
		}
		cmd := reg.find(words[0] + " " + words[1])
		if cmd == nil {
			fmt.Fprintf(env.Stderr, "kb: %s has no action %s\n", noun.Name, Clean(words[1]))
			io.WriteString(env.Stderr, nounHelp(reg, noun, env.stderrStyle()))
			return ExitUsage
		}
		return runCommand(ctx, env, cmd, rest)
	}
	return runCommand(ctx, env, reg.find(words[0]), rest)
}

// runCommand parses a command's flags and runs it.
func runCommand(ctx context.Context, env *Env, cmd *Command, args []string) int {
	if hasFlag(args, "--describe") {
		return printDescribe(env, commandDescribe(cmd))
	}
	if hasFlag(args, "--help", "-h") {
		io.WriteString(env.Stdout, commandHelp(cmd, env.stdoutStyle()))
		return ExitOK
	}
	positional, flags, err := parseFlags(cmd, args)
	if err != nil {
		fmt.Fprintf(env.Stderr, "kb: %s: %v\nusage: kb %s\n", cmd.Name, err, cmd.Usage)
		return ExitUsage
	}
	jsonOut := flags.Bool("json")
	tables := env.StdoutTTY && !jsonOut && cmd.Output == "records" && !cmd.NoTables
	c := &Context{
		Ctx: ctx, Env: env, Cmd: cmd, Args: positional, Flags: flags,
		Out:  newOutput(env.Stdout, env.stdoutStyle(), tables),
		Diag: newDiag(env.Stderr, env.stderrStyle(), env.StderrTTY),
		JSON: jsonOut, Strict: flags.Bool("strict"), Offline: flags.Bool("offline"),
	}
	code := cmd.Run(c)
	if err := c.Out.finish(); err != nil {
		c.Diag.Errorf("write output: %v", err)
		return ExitFailed
	}
	c.Diag.totals()
	if code == ExitOK && (c.Diag.Errors() > 0 || (c.Strict && c.Diag.Warnings() > 0)) {
		code = ExitProblems
	}
	return code
}

// splitCommand finds the command words (a command, or a noun and its
// action) among the arguments, skipping global flags and their values, and
// returns the arguments without them and the index of the first command
// word in args (-1 with none). Flags may come before, between or after the
// command words.
func splitCommand(reg *registry, args []string) ([]string, []string, int, error) {
	var words []string
	first := -1
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if len(words) == 2 || (len(words) == 1 && reg.noun(words[0]) == nil) || arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			if first < 0 {
				first = i
			}
			words = append(words, arg)
			continue
		}
		rest = append(rest, arg)
		name := strings.TrimLeft(flagDisplay(arg), "-")
		f, ok := globalFlag(name)
		if !ok {
			if name == "version" && len(words) == 0 {
				continue
			}
			return nil, nil, -1, usagef("unknown flag %s; a command's own flags go after it", flagDisplay(arg))
		}
		if f.Value != "" && !strings.Contains(arg, "=") && i+1 < len(args) {
			i++
			rest = append(rest, args[i])
		}
	}
	return words, rest, first, nil
}

func globalFlag(name string) (Flag, bool) {
	for _, f := range globalFlags {
		if f.Name == name || f.Short == name {
			return f, true
		}
	}
	return Flag{}, false
}

// hasFlag reports whether a switch is among the arguments before "--".
func hasFlag(args []string, names ...string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		for _, name := range names {
			if arg == name {
				return true
			}
		}
	}
	return false
}

func withoutFlag(args []string, name string) []string {
	out := make([]string, 0, len(args))
	for _, arg := range args {
		if arg != name {
			out = append(out, arg)
		}
	}
	return out
}

// without is args less the one at index i: an extension's arguments are
// kb's without the extension's name, wherever global flags put it.
func without(args []string, i int) []string {
	return append(append([]string(nil), args[:i]...), args[i+1:]...)
}
