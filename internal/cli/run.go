package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	ckcli "github.com/astr4liteEx/chainkit/cli"
	"github.com/astr4liteEx/chainkit/extension"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/term"
)

// Env is one invocation's world: its streams and what knowledgebase knows about them,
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
	// Self is this binary's absolute path, given to extensions as KNOWLEDGEBASE_BIN.
	Self string
	Now  func() time.Time
	// DescribeTimeout is how long an extension gets to answer --describe.
	DescribeTimeout time.Duration
	// RunExtension runs an extension when set, for tests that must not
	// replace the test process; nil replaces it, as the real knowledgebase does.
	RunExtension func(ctx context.Context, ext extension.Extension, args, env []string, stdin io.Reader, stdout, stderr io.Writer) (int, error)
	// ReadSecret shows prompt and reads one line from the terminal on stdin
	// without echoing it, for knowledgebase server login's token prompt. nil means
	// there is no way to.
	ReadSecret func(prompt string) (string, error)
}

// describeTimeout is the chainable-tools limit for --describe.
const describeTimeout = 2 * time.Second

// Main runs knowledgebase with the process's own streams and environment.
func Main(args []string) int {
	// With SIGPIPE caught, a write to a closed pipe fails with EPIPE, which
	// knowledgebase treats as a quiet end (knowledgebase ... | head -1), instead of being killed.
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
		return "knowledgebase"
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

// Config loads the settings once, with the global overrides laid over them.
func (c *Context) Config() (*Config, error) {
	if !c.cfgDone {
		flags := map[string]string{}
		for _, name := range []string{"server", "token-file", "cookie-file", "data"} {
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
// good records. A problem knowledgebase found names knowledgebase as its command; one that came
// from elsewhere, such as a server-side check, keeps the command it has
// (cli-tools §5).
func (c *Context) Problem(p domain.Problem) {
	if p.Command == "" {
		p.Command = "knowledgebase"
	}
	if p.Kind == "" {
		p.Kind = domain.KindProblem
	}
	c.Diag.Problem(p)
	c.Out.queue(p)
}

// Usage reports a usage error with the command's usage line: exit 2.
func (c *Context) Usage(format string, args ...any) int {
	fmt.Fprintf(c.Env.Stderr, "knowledgebase: %s: %s\nusage: knowledgebase %s\n", c.Cmd.Name, fmt.Sprintf(format, args...), c.Cmd.Usage)
	return ExitUsage
}

// Fail reports that the work could not be done: exit 3.
func (c *Context) Fail(err error) int {
	c.Diag.Errorf("%v", err)
	return ExitFailed
}

// Run is knowledgebase: chainkit's shared command tree dispatches built-ins, extensions
// and usage errors through cobra and fang, and returns the exit code.
func Run(ctx context.Context, env *Env, args []string) int {
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.DescribeTimeout == 0 {
		env.DescribeTimeout = describeTimeout
	}
	ctx = withEnv(ctx, env)
	return ckcli.Run(ctx, newTool(env), args, env.Stdin, env.Stdout, env.Stderr)
}
