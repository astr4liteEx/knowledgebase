//go:build linux

package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/astr4liteEx/kb/internal/domain"
)

// The helper runs the real CLI entry point with real terminal descriptors.
func TestPickCLIHelper(t *testing.T) {
	if os.Getenv("KB_PICK_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Exit(Main(os.Args[i+1:]))
		}
	}
	os.Exit(ExitUsage)
}

func chainPTY(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetPointerInt(int(master.Fd()), unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(int(master.Fd()), unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err := os.OpenFile("/dev/pts/"+strconv.Itoa(n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 40, Col: 100}); err != nil {
		t.Fatal(err)
	}
	return master, slave
}

// runTUISteps uses the same separate bash processes, report directory and
// terminal as rpt-tui. A non-zero step prevents the later writes.
func runTUISteps(t *testing.T, chain tuiChain, dir string, env []string, input string) (int, string) {
	t.Helper()
	var transcript strings.Builder
	for i, step := range chain.Steps {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		master, slave := chainPTY(t)
		cmd := exec.CommandContext(ctx, "bash", "-o", "pipefail", "-c", step)
		cmd.Dir, cmd.Env = dir, env
		cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		slave.Close()
		var output bytes.Buffer
		done := make(chan struct{})
		go func() {
			_, _ = io.Copy(&output, master)
			close(done)
		}()
		if i == 0 && input != "" {
			if _, err := io.WriteString(master, input); err != nil {
				t.Fatal(err)
			}
		}
		err := cmd.Wait()
		<-done
		cancel()
		master.Close()
		transcript.Write(output.Bytes())
		if err != nil {
			if cmd.ProcessState == nil {
				t.Fatalf("chain process did not start: %v", err)
			}
			return cmd.ProcessState.ExitCode(), transcript.String()
		}
	}
	return 0, transcript.String()
}

func TestRPTTUIChainsImportWithRealRPT(t *testing.T) {
	rpt, err := exec.LookPath("rpt")
	if err != nil {
		t.Skip("rpt is not on PATH")
	}
	jq, err := exec.LookPath("jq")
	if err != nil {
		t.Skip("jq is not on PATH")
	}
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	k.add(&domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion, ID: entryID(6),
		Type: "report-page", Slug: "executive-summary", Title: "Executive summary",
		Content: map[string]any{"body": "An example summary."}, Tags: []string{},
		Keys: map[string][]string{}, Links: []domain.Link{},
	})
	te := k.clientEnv(t)
	mustRun(t, te, ExitOK, "sync")

	dir := filepath.Join(t.TempDir(), "report")
	runRPT(t, rpt, "", "new", dir)
	writeFile(t, filepath.Join(dir, "rpt.yaml"), "format: 2\nrequired_sections: []\n")
	writeFile(t, filepath.Join(dir, "scope.csv"),
		"id,host,port,protocol\nS-1,app.example.test,443,tcp\nS-2,app2.example.test,443,tcp\n"+
			"S-3,192.0.2.20,445,tcp\nS-4,web.example.test,443,tcp\n")

	bin := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	wrapper := "#!/bin/sh\nexec \"$KB_TEST_EXE\" -test.run '^TestPickCLIHelper$' -- \"$@\"\n"
	writeFile(t, filepath.Join(bin, "kb"), wrapper)
	if err := os.Chmod(filepath.Join(bin, "kb"), 0o755); err != nil {
		t.Fatal(err)
	}
	results := filepath.Join(t.TempDir(), "results with spaces.jsonl")
	fixture, err := os.ReadFile(filepath.Join("testdata", "nessus-results.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(results, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	env := []string{
		"PATH=" + strings.Join([]string{bin, filepath.Dir(rpt), filepath.Dir(jq), "/usr/bin", "/bin"}, ":"),
		"HOME=" + te.vars["HOME"], "XDG_CONFIG_HOME=" + te.vars["XDG_CONFIG_HOME"],
		"XDG_DATA_HOME=" + te.vars["XDG_DATA_HOME"], "RPT_REPORT_DIR=" + dir,
		"KB_PICK_HELPER=1", "KB_TEST_EXE=" + exe, "RUN_TMP=" + t.TempDir(),
		"OFFLINE=no", "RESULTS=" + results, "TERM=dumb", "NO_COLOR=1",
	}
	chains := tuiChains(t)
	if code, output := runTUISteps(t, chains["kb-browse"], dir, env, "/reflected-xss\n1\n"); code != 0 ||
		!strings.Contains(output, "Reflected cross-site scripting") {
		t.Fatalf("browse: exit %d\n%s", code, output)
	}
	if code, output := runTUISteps(t, chains["kb-add-finding"], dir, env, "1\n"); code != 0 {
		t.Fatalf("finding import: exit %d\n%s", code, output)
	}
	findings := runRPT(t, rpt, "", "finding", "get", "--report", dir)
	if !strings.Contains(findings, `"x-kb-id":"`+entryID(1)+`"`) || !strings.Contains(findings, `"x-kb-slug":"reflected-xss"`) ||
		!strings.Contains(findings, `"x-kb-json":`) {
		t.Fatalf("finding provenance lost: %s", findings)
	}

	// Choosing q must stop before jq and rpt, not create an empty finding.
	if code, output := runTUISteps(t, chains["kb-add-finding"], dir, env, "q\n"); code != ExitProblems {
		t.Fatalf("cancel: exit %d\n%s", code, output)
	}
	if got := runRPT(t, rpt, "", "finding", "get", "--report", dir); got != findings {
		t.Fatalf("cancellation wrote a finding:\n%s", got)
	}

	offline := append(append([]string{}, env...), "OFFLINE=yes")
	if code, output := runTUISteps(t, chains["kb-add-page"], dir, offline, "1\n"); code != 0 {
		t.Fatalf("offline page import: exit %d\n%s", code, output)
	}
	pages := runRPT(t, rpt, "", "page", "get", "--report", dir)
	if !strings.Contains(pages, `"x-kb-id":"`+entryID(6)+`"`) || !strings.Contains(pages, `"x-kb-slug":"executive-summary"`) ||
		!strings.Contains(pages, `"x-kb-json":`) {
		t.Fatalf("page provenance lost: %s", pages)
	}

	if code, output := runTUISteps(t, chains["kb-match-nessus"], dir, env, ""); code != 0 {
		t.Fatalf("Nessus import: exit %d\n%s", code, output)
	}
	findings = runRPT(t, rpt, "", "finding", "get", "--report", dir)
	if got := len(records(t, findings)); got != 4 || !strings.Contains(findings, `"scope":"S-1"`) {
		t.Fatalf("Nessus import has %d findings: %s", got, findings)
	}

	// A partial or malformed input must not reach the report-writing step.
	writeFile(t, results, string(fixture)+"{bad\n")
	if code, output := runTUISteps(t, chains["kb-match-nessus"], dir, env, ""); code != ExitProblems {
		t.Fatalf("bad input: exit %d\n%s", code, output)
	}
	if got := runRPT(t, rpt, "", "finding", "get", "--report", dir); got != findings {
		t.Fatalf("failed match changed the report:\n%s", got)
	}
}
