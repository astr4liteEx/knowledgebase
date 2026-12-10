//go:build linux

package main

import (
	"bytes"
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

// openPTY opens a pseudo-terminal cols wide. knowledgebase writes to the slave as it
// would to a terminal; the test reads what it drew from the master.
func openPTY(t *testing.T, cols uint16) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open /dev/ptmx: %v (this test needs a Linux pseudo-terminal)", err)
	}
	t.Cleanup(func() { master.Close() })
	fd := int(master.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatalf("unlock the pseudo-terminal: %v", err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatalf("pseudo-terminal number: %v", err)
	}
	slave, err = os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatalf("open the pseudo-terminal: %v", err)
	}
	t.Cleanup(func() { slave.Close() })
	if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: cols}); err != nil {
		t.Fatalf("set the terminal size: %v", err)
	}
	return master, slave
}

// onTerminal runs knowledgebase with stdout and stderr on a pseudo-terminal 100
// columns wide and returns what the terminal received, without the line
// discipline's carriage returns, and the exit code.
func onTerminal(t *testing.T, stdin string, env []string, args ...string) (string, int) {
	t.Helper()
	master, slave := openPTY(t, 100)
	cmd := knowledgebase(t, args...)
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = slave, slave
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// knowledgebase holds its own copy; once it exits, reading the master ends.
	slave.Close()
	var out bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&out, master) // ends with EIO when knowledgebase has gone
		close(done)
	}()
	_ = cmd.Wait()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the terminal's output did not end")
	}
	return strings.ReplaceAll(out.String(), "\r", ""), cmd.ProcessState.ExitCode()
}

const ptyInput = `{"kind":"kb-entry","schema_version":1,"id":"kb_01jd0000000000000000000001","type":"report-finding","slug":"reflected-xss","title":"Reflected cross-site scripting in the search form of the customer portal","tags":["web","xss"],"updated_at":"2026-11-28T12:00:00Z"}
not a record
{"kind":"kb-key","schema_version":1,"name":"cve","title":"CVE ID"}
`

// TestTerminalShowsTables is the acceptance check that a terminal gets
// tables and compiler-style problems, sized to its width, while a pipe
// gets JSON Lines (TestPipedOutputIsRecords).
func TestTerminalShowsTables(t *testing.T) {
	out, code := onTerminal(t, ptyInput, []string{"NO_COLOR=1"}, "table")
	if code != 1 {
		t.Fatalf("exit = %d, want 1 for the malformed line:\n%s", code, out)
	}
	for _, want := range []string{"╭", "│ TYPE", "reflected-xss", "│ cve", "error[input] line is not a JSON object\n  --> -:2\n", "1 error\n"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the terminal lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, `{"kind"`) || strings.Contains(out, "\x1b[") {
		t.Fatalf("records or colour on a NO_COLOR terminal:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if n := utf8.RuneCountInString(line); n > 100 {
			t.Fatalf("a line is %d columns on a 100-column terminal: %q", n, line)
		}
	}
	// Colour when the terminal allows it; none with TERM=dumb.
	if out, _ := onTerminal(t, ptyInput, nil, "table"); !strings.Contains(out, "\x1b[90m╭") {
		t.Fatalf("no colour on a terminal:\n%q", out)
	}
	if out, _ := onTerminal(t, ptyInput, []string{"TERM=dumb"}, "table"); strings.Contains(out, "\x1b[") {
		t.Fatalf("colour with TERM=dumb:\n%q", out)
	}
	// --json keeps records on a terminal.
	if out, _ := onTerminal(t, ptyInput, nil, "table", "--json"); !strings.HasPrefix(out, `{"kind":"kb-entry"`) {
		t.Fatalf("--json on a terminal:\n%s", out)
	}
}
