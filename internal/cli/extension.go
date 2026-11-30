package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/astr4liteEx/kb/internal/jsonl"
)

// Extensions are kb-<name> programs on PATH, run as kb <name> (cli-tools
// §6.2, the protocol rpt's plugins and nessie's extensions follow). A
// built-in always wins. The extension gets kb's arguments without the name,
// its stdin, stdout, stderr and exit code, and KB_BIN, the absolute path of
// the kb that started it.

var extensionNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

type extension struct {
	name string
	path string
}

// pathDirs are PATH's directories, without empty and relative entries,
// which would run whatever the current folder holds.
func pathDirs(env *Env) []string {
	var out []string
	for _, dir := range filepath.SplitList(env.getenv("PATH")) {
		if dir != "" && filepath.IsAbs(dir) {
			out = append(out, dir)
		}
	}
	return out
}

func executable(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}

// lookupExtension finds the first kb-<name> in PATH order.
func lookupExtension(env *Env, name string) (string, bool) {
	if !extensionNameRE.MatchString(name) {
		return "", false
	}
	for _, dir := range pathDirs(env) {
		path := filepath.Join(dir, "kb-"+name)
		if executable(path) {
			return path, true
		}
	}
	return "", false
}

// discoverExtensions lists every extension on PATH, the first of each name,
// sorted by name.
func discoverExtensions(env *Env) []extension {
	seen := map[string]bool{}
	var out []extension
	for _, dir := range pathDirs(env) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name, ok := strings.CutPrefix(entry.Name(), "kb-")
			if !ok || seen[name] || !extensionNameRE.MatchString(name) {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			if executable(path) {
				seen[name] = true
				out = append(out, extension{name: name, path: path})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].name < out[j].name })
	return out
}

func extensionEnv(env *Env) []string {
	var base []string
	if env.Environ != nil {
		base = env.Environ()
	}
	out := make([]string, 0, len(base)+1)
	for _, kv := range base {
		if !strings.HasPrefix(kv, "KB_BIN=") {
			out = append(out, kv)
		}
	}
	return append(out, "KB_BIN="+env.Self)
}

// maxAnswer caps what kb keeps of an extension's --describe, --help or
// completion answer.
const maxAnswer = 1 << 20

// lateError is an extension that did not answer within its time limit.
type lateError struct{ limit time.Duration }

func (e *lateError) Error() string { return fmt.Sprintf("took over %s", e.limit) }

// askExtension runs an extension for an answer that does no work, such as
// its --describe: stdin from /dev/null, the time limit kb gives
// --describe, its process group killed when the time is up, and at most
// maxAnswer bytes of stdout kept. Every wait ends on its own (cli-tools
// §10). stderr nil discards the extension's messages.
func askExtension(ctx context.Context, env *Env, path string, stderr io.Writer, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, env.DescribeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = extensionEnv(env)
	cmd.Stdin = nil
	cmd.Stderr = stderr
	if stderr == nil {
		cmd.Stderr = io.Discard
	}
	setProcessGroup(cmd)
	cmd.WaitDelay = env.DescribeTimeout
	out := &limitedWriter{max: maxAnswer}
	cmd.Stdout = out
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, &lateError{limit: env.DescribeTimeout}
	}
	return out.buf.Bytes(), err
}

// describeExtension runs an extension's --describe with the time limit and
// reads the first non-blank line as its description.
func describeExtension(ctx context.Context, env *Env, path string) (description, error) {
	out, err := askExtension(ctx, env, path, nil, "--describe")
	var late *lateError
	if errors.As(err, &late) {
		return description{}, fmt.Errorf("--describe %v", err)
	}
	if err != nil {
		return description{}, fmt.Errorf("--describe failed: %v", err)
	}
	for _, line := range bytes.Split(out, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var d description
		if json.Unmarshal(line, &d) != nil || bytes.TrimSpace(line)[0] != '{' {
			return description{}, errors.New("--describe did not print a JSON object")
		}
		return d, nil
	}
	return description{}, errors.New("--describe printed nothing")
}

type limitedWriter struct {
	buf bytes.Buffer
	max int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if room := w.max - w.buf.Len(); room > 0 {
		if len(p) > room {
			w.buf.Write(p[:room])
		} else {
			w.buf.Write(p)
		}
	}
	return len(p), nil
}

// unwrapped reports arguments that ask an extension for something other
// than records: they are never drawn as tables.
func unwrapped(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		switch arg {
		case "--json", "--help", "-h", "--describe":
			return true
		}
	}
	return len(args) > 0 && strings.HasPrefix(args[0], "__complete")
}

// runExtension runs an extension and returns its exit code: its own, 128+n
// when signal n killed it, or 126 when it would not start. On a terminal an
// extension that describes its output as records has its stdout drawn as
// kb tables.
func runExtension(ctx context.Context, env *Env, path string, args []string) int {
	wrap := false
	if env.StdoutTTY && !unwrapped(args) {
		if d, err := describeExtension(ctx, env, path); err == nil && d.Output == "records" {
			wrap = true
		}
	}
	cmd := exec.Command(path, args...)
	cmd.Env = extensionEnv(env)
	cmd.Stdin, cmd.Stderr = env.Stdin, env.Stderr
	var pipe io.ReadCloser
	if wrap {
		var err error
		if pipe, err = cmd.StdoutPipe(); err != nil {
			fmt.Fprintf(env.Stderr, "kb: %s: %v\n", path, err)
			return ExitCantRun
		}
	} else {
		cmd.Stdout = env.Stdout
	}
	// While the extension runs, SIGTERM and SIGHUP are passed on to it, and
	// SIGINT is left to it: the terminal sends SIGINT to the whole
	// foreground group, extension included.
	signals := make(chan os.Signal, 4)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(env.Stderr, "kb: %s: can't run: %v\n", path, err)
		return ExitCantRun
	}
	relayDone := make(chan struct{})
	go func() {
		for {
			select {
			case sig := <-signals:
				if sig != os.Interrupt {
					_ = cmd.Process.Signal(sig)
				}
			case <-relayDone:
				return
			}
		}
	}()
	bad := false
	if pipe != nil {
		bad = drawExtension(env, pipe)
	}
	err := cmd.Wait()
	close(relayDone)
	code := exitCode(cmd, err)
	if code < 0 {
		fmt.Fprintf(env.Stderr, "kb: %s: %v\n", path, err)
		return ExitCantRun
	}
	if bad && code == ExitOK {
		return ExitProblems
	}
	return code
}

// exitCode is the extension's code as a shell gives it: 128+n for signal n.
// It is -1 when the process never ran.
func exitCode(cmd *exec.Cmd, err error) int {
	if cmd.ProcessState == nil {
		return -1
	}
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal())
	}
	if err != nil && !isExitError(err) {
		return -1
	}
	return cmd.ProcessState.ExitCode()
}

func isExitError(err error) bool {
	var exitErr *exec.ExitError
	return errors.As(err, &exitErr)
}

// drawExtension draws an extension's stdout as tables. Output that does
// not start with "{" passes through unchanged. Problem records are left
// out: the extension printed them on its stderr already. It reports whether
// a line was not a record.
func drawExtension(env *Env, out io.Reader) bool {
	br := bufio.NewReader(out)
	var head bytes.Buffer
	for {
		line, err := br.ReadBytes('\n')
		head.Write(line)
		if trimmed := bytes.TrimSpace(line); len(trimmed) > 0 {
			if trimmed[0] != '{' {
				// Not records (help text, a document): show it as it is.
				_, _ = env.Stdout.Write(head.Bytes())
				_, _ = io.Copy(env.Stdout, br)
				return false
			}
			break
		}
		if err != nil {
			_, _ = env.Stdout.Write(head.Bytes())
			return false
		}
	}
	reader := jsonl.NewReader(io.MultiReader(&head, br))
	t := NewTables()
	bad := false
	for {
		line, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		var malformed *jsonl.LineError
		if errors.As(err, &malformed) {
			bad = true
			fmt.Fprintf(env.Stderr, "kb: -:%d: %v\n", malformed.Line, malformed.Err)
			continue
		}
		if err != nil {
			bad = true
			break
		}
		if line.Kind == "problem" {
			continue
		}
		t.Add(line.Raw)
	}
	_, _ = io.WriteString(env.Stdout, t.Render(env.stdoutStyle()))
	return bad
}

// extensionHelp prints an extension's --help, which has the time limit
// --describe has: neither does any work.
func extensionHelp(c *Context, path string) int {
	out, err := askExtension(c.Ctx, c.Env, path, c.Env.Stderr, "--help")
	if _, werr := c.Env.Stdout.Write(out); werr != nil && !isBrokenPipe(werr) {
		c.Diag.Errorf("write output: %v", werr)
		return ExitFailed
	}
	if err != nil {
		c.Diag.Errorf("%s --help %s", path, failure(err))
		return ExitProblems
	}
	return ExitOK
}

// failure says how an extension's answer went wrong.
func failure(err error) string {
	var late *lateError
	if errors.As(err, &late) {
		return late.Error()
	}
	return "failed: " + err.Error()
}

// completeExtension asks an extension to complete its own words with the
// __complete protocol, as rpt asks its plugins (rpt plugin-protocol.md):
// the answer is passed on when it fits the protocol, candidate lines and a
// last ":<directive>" line. An extension that fails, answers late or
// answers anything else leaves the shell to complete file names.
func completeExtension(ctx context.Context, env *Env, path string, args []string) int {
	out, err := askExtension(ctx, env, path, nil, args...)
	if err != nil || !completionAnswer(out) {
		out = []byte(fmt.Sprintf(":%d\n", directiveDefault))
	}
	if _, err := env.Stdout.Write(out); err != nil && !isBrokenPipe(err) {
		return ExitFailed
	}
	return ExitOK
}

// completionAnswer reports whether out ends with a ":<directive>" line.
func completionAnswer(out []byte) bool {
	if len(out) == 0 || out[len(out)-1] != '\n' {
		return false
	}
	lines := bytes.Split(bytes.TrimSuffix(out, []byte("\n")), []byte("\n"))
	last := lines[len(lines)-1]
	if len(last) < 2 || last[0] != ':' {
		return false
	}
	for _, b := range last[1:] {
		if b < '0' || b > '9' {
			return false
		}
	}
	return true
}
