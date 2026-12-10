//go:build linux

package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// statsEnv puts the repository's extensions first on PATH.
func statsEnv(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "extensions"))
	if err != nil {
		t.Fatal(err)
	}
	return "PATH=" + dir + ":" + os.Getenv("PATH")
}

func TestStatsExtension(t *testing.T) {
	const input = `{"kind":"kb-entry","type":"note","tags":["a"]}
{"kind":"kb-entry","type":"note","tags":["a","b"]}
{"kind":"kb-entry","type":"command","tags":[]}
`
	cmd := knowledgebase(t, "stats")
	cmd.Env = append(cmd.Env, statsEnv(t))
	cmd.Stdin = strings.NewReader(input)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("knowledgebase stats: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	for _, want := range []string{"TYPE", "ENTRIES", "note", "command", "3 entries", "TAG", "a", "b"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("stats lacks %q:\n%s", want, stdout.String())
		}
	}
	if !strings.Contains(stdout.String(), "note                               2") {
		t.Fatalf("note count:\n%s", stdout.String())
	}

	// --describe is one line and no work.
	cmd = knowledgebase(t, "stats", "--describe")
	cmd.Env = append(cmd.Env, statsEnv(t))
	out, err := cmd.Output()
	if err != nil || strings.Count(string(out), "\n") != 1 || !strings.HasPrefix(string(out), `{"summary":`) {
		t.Fatalf("stats --describe = %q, %v", out, err)
	}

	// The extension is listed by knowledgebase help as an extension.
	cmd = knowledgebase(t, "help", "--json")
	cmd.Env = append(cmd.Env, statsEnv(t))
	out, err = cmd.Output()
	if err != nil || !strings.Contains(string(out), `"name":"stats"`) || !strings.Contains(string(out), `"source":"extension"`) {
		t.Fatalf("help with stats = %q, %v", out, err)
	}
}

func TestStatsRefusesTerminalStdin(t *testing.T) {
	master, slave := openPTY(t, 100)
	cmd := knowledgebase(t, "stats")
	cmd.Env = append(cmd.Env, statsEnv(t))
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	slave.Close()
	var out bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&out, master)
		close(done)
	}()
	_ = cmd.Wait()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the terminal's output did not end")
	}
	if code := cmd.ProcessState.ExitCode(); code != 2 {
		t.Fatalf("knowledgebase stats on a terminal = exit %d, want 2\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "no input") {
		t.Fatalf("terminal refusal = %q", out.String())
	}
}
