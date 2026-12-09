package cli

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompletionScripts(t *testing.T) {
	te := newTestEnv(t)
	for shell, want := range map[string]string{
		"bash": "complete -o default -F __start_kb kb",
		"zsh":  "#compdef kb",
		"fish": "complete -c kb",
	} {
		r := mustRun(t, te, ExitOK, "completion", shell)
		if !strings.Contains(r.stdout, "__complete") || !strings.Contains(r.stdout, want) || r.stderr != "" {
			t.Fatalf("%s completion = %+v", shell, r)
		}
	}
	// The bash script parses.
	path := te.writeFile(filepath.Join(te.vars["HOME"], "kb.bash"), mustRun(t, te, ExitOK, "completion", "bash").stdout, 0o600)
	if out, err := exec.Command("bash", "-n", path).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
	if r := te.run("completion"); r.code != ExitUsage {
		t.Fatalf("completion without a shell = %+v", r)
	}
	if r := te.run("completion", "nope"); r.code != ExitUsage || !strings.Contains(r.stderr, "bash, zsh, fish, powershell") {
		t.Fatalf("completion nope = %+v", r)
	}
	// The shell names complete.
	r := mustRun(t, te, ExitOK, "__complete", "completion", "")
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		if !strings.Contains(r.stdout, shell) {
			t.Fatalf("shell completion lacks %s: %q", shell, r.stdout)
		}
	}
}
