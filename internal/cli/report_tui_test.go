package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type tuiChain struct {
	Description string                   `yaml:"description"`
	Display     string                   `yaml:"display"`
	Params      map[string]tuiChainParam `yaml:"params"`
	Steps       []string                 `yaml:"steps"`
}

type tuiChainParam struct {
	Kind string `yaml:"kind"`
}

func tuiChains(t *testing.T) map[string]tuiChain {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "integrations", "report-tui", "knowledgebase.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Chains map[string]tuiChain `yaml:"chains"`
	}
	if err := yaml.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	return file.Chains
}

func TestRPTTUIChainDefinitions(t *testing.T) {
	chains := tuiChains(t)
	for _, name := range []string{"knowledgebase-browse", "knowledgebase-add-finding", "knowledgebase-add-page", "knowledgebase-match-nessus"} {
		c, ok := chains[name]
		if !ok || c.Description == "" || len(c.Steps) == 0 || c.Params["OFFLINE"].Kind != "flag" {
			t.Fatalf("invalid chain %s: %+v", name, c)
		}
		for _, step := range c.Steps {
			cmd := exec.Command("bash", "-n", "-c", step)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s has invalid shell: %s (%v)", name, out, err)
			}
		}
	}
	for _, name := range []string{"knowledgebase-add-finding", "knowledgebase-add-page", "knowledgebase-match-nessus"} {
		steps := strings.Join(chains[name].Steps, "\n")
		if !strings.Contains(steps, "--published-only") || !strings.Contains(steps, `"$RUN_TMP/`) || strings.Contains(steps, "jq ") {
			t.Errorf("%s does not stage published entries without rewriting them: %s", name, steps)
		}
	}
	if len(chains) != 4 || chains["knowledgebase-match-nessus"].Params["RESULTS"].Kind != "file" {
		t.Fatalf("unexpected chains: %+v", chains)
	}
}

func TestRPTTUIProvenancePassesThrough(t *testing.T) {
	tmp := t.TempDir()
	report := filepath.Join(tmp, "report")
	script := "#!/bin/sh\ncase \"$1 $2\" in\n" +
		"  'scope match') cat ;;\n  'finding add'|'page add') cat > \"$CAPTURE\" ;;\n" +
		"  *) exit 1 ;;\nesac\n"
	if err := os.WriteFile(report, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		chain, file, kind string
	}{
		{"knowledgebase-add-finding", "knowledgebase-finding.jsonl", "finding"},
		{"knowledgebase-add-page", "knowledgebase-page.jsonl", "page"},
		{"knowledgebase-match-nessus", "knowledgebase-findings.jsonl", "finding"},
	} {
		t.Run(test.chain, func(t *testing.T) {
			input := `{"kind":"` + test.kind + `","x-kb":{"id":"knowledgebase-example","custom":{"keep":true}},"x-kb-id":"existing","x-other":"retained"}` + "\n"
			if err := os.WriteFile(filepath.Join(tmp, test.file), []byte(input), 0o600); err != nil {
				t.Fatal(err)
			}
			capture := filepath.Join(tmp, test.chain+".jsonl")
			for _, step := range tuiChains(t)[test.chain].Steps[1:] {
				cmd := exec.Command("bash", "-o", "pipefail", "-c", step)
				cmd.Env = append(os.Environ(), "PATH="+tmp+":"+os.Getenv("PATH"), "RUN_TMP="+tmp, "CAPTURE="+capture)
				if output, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("step failed: %s: %v", output, err)
				}
			}
			got, err := os.ReadFile(capture)
			if err != nil || string(got) != input {
				t.Fatalf("input was changed: %q, %v", got, err)
			}
		})
	}
}

func TestRPTTUIOptInInstaller(t *testing.T) {
	archive := t.TempDir()
	copyFile := func(src, dst string, mode os.FileMode) {
		t.Helper()
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, data, mode); err != nil {
			t.Fatal(err)
		}
	}
	installTestPackage(t, archive)
	copyFile(filepath.Join("..", "..", "integrations", "report-tui", "knowledgebase.yaml"), filepath.Join(archive, "integrations", "report-tui", "knowledgebase.yaml"), 0o644)
	if err := os.MkdirAll(filepath.Join(archive, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"knowledgebase", "knowledgebase-server"} {
		if err := os.WriteFile(filepath.Join(archive, "bin", name), []byte("#!/bin/sh\nprintf 'knowledgebase 0.1.0\\n'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	target := filepath.Join(home, "config", "report-tui", "chains.d", "knowledgebase.yaml")
	install := func(args ...string) (string, error) {
		t.Helper()
		cmd := exec.Command("bash", append([]string{filepath.Join(archive, "install.sh"), "--prefix", filepath.Join(home, "prefix")}, args...)...)
		cmd.Env = []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, "config"), "PATH=/usr/bin:/bin"}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	if out, err := install(); err != nil {
		t.Fatalf("ordinary install: %v: %s", err, out)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("ordinary install changed report-tui config: %v", err)
	}
	for range 2 {
		if out, err := install("--report-tui"); err != nil {
			t.Fatalf("opt-in install: %v: %s", err, out)
		}
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(archive, "integrations", "report-tui", "knowledgebase.yaml"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("installed chain differs: %v", err)
	}
	const userFile = "chains:\n  mine:\n    steps: [true]\n"
	if err := os.WriteFile(target, []byte(userFile), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := install("--report-tui")
	if err == nil || !strings.Contains(out, "left it unchanged") {
		t.Fatalf("different chain was not refused: %v: %s", err, out)
	}
	if got, err = os.ReadFile(target); err != nil || string(got) != userFile {
		t.Fatalf("different chain was overwritten: %q %v", got, err)
	}
}
