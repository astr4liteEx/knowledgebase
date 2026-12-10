package main

import (
	"bufio"
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/cli"
)

// The test binary runs as knowledgebase when KNOWLEDGEBASE_TEST_MAIN is set, so these tests see
// the real process: its file descriptors, SIGPIPE and exit code.
func TestMain(m *testing.M) {
	if os.Getenv("KNOWLEDGEBASE_TEST_MAIN") == "1" {
		os.Exit(cli.Main(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// knowledgebase is this test binary run as knowledgebase, in an empty home of its own with no
// KNOWLEDGEBASE_* variables and nothing on PATH.
func knowledgebase(t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], args...)
	home := t.TempDir()
	cmd.Env = []string{"KNOWLEDGEBASE_TEST_MAIN=1", "HOME=" + home, "PATH=", "XDG_CONFIG_HOME=" + home + "/.config", "XDG_DATA_HOME=" + home + "/.local/share"}
	return cmd
}

func TestVersionAndDescribe(t *testing.T) {
	out, err := knowledgebase(t, "version").Output()
	if err != nil || !strings.HasPrefix(string(out), "knowledgebase 0.0.0-dev\n") {
		t.Fatalf("version = %q %v", out, err)
	}
	out, err = knowledgebase(t, "--describe").Output()
	if err != nil || strings.Count(string(out), "\n") != 1 || !strings.Contains(string(out), `"summary"`) {
		t.Fatalf("describe = %q %v", out, err)
	}
	cmd := knowledgebase(t)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil || cmd.ProcessState.ExitCode() != 2 || !strings.Contains(strings.ToLower(stderr.String()), "usage:") {
		t.Fatalf("bare knowledgebase = %v %q", err, stderr.String())
	}
}

// TestHeadOneIsQuiet is `knowledgebase table < many | head -1`: the reader goes after
// one line; knowledgebase must end quietly with exit 0, not die of SIGPIPE or print an
// error.
func TestHeadOneIsQuiet(t *testing.T) {
	var input bytes.Buffer
	for i := 0; i < 20000; i++ {
		input.WriteString(`{"kind":"kb-key","name":"key","title":"` + strings.Repeat("x", 64) + `"}` + "\n")
	}
	cmd := knowledgebase(t, "table")
	cmd.Stdin = &input
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.HasPrefix(line, `{"kind":"kb-key"`) {
		t.Fatalf("first line = %q %v", line, err)
	}
	stdout.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil || cmd.ProcessState.ExitCode() != 0 || stderr.Len() != 0 {
			t.Fatalf("after head -1: %v, exit %d, stderr %q", err, cmd.ProcessState.ExitCode(), stderr.String())
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("knowledgebase kept running after its reader left")
	}
}

// TestPipedOutputIsRecords: off a terminal (here a pipe and /dev/null) the
// output is JSON Lines, and /dev/null as stdin is not mistaken for a
// terminal.
func TestPipedOutputIsRecords(t *testing.T) {
	cmd := knowledgebase(t, "table")
	cmd.Stdin = strings.NewReader(`{"kind":"kb-key","name":"cve"}` + "\n")
	out, err := cmd.Output()
	if err != nil || string(out) != `{"kind":"kb-key","name":"cve"}`+"\n" {
		t.Fatalf("piped = %q %v", out, err)
	}
	devnull, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer devnull.Close()
	cmd = knowledgebase(t, "table")
	cmd.Stdin = devnull
	if out, err := cmd.CombinedOutput(); err != nil || len(out) != 0 {
		t.Fatalf("/dev/null stdin = %q %v", out, err)
	}
}
