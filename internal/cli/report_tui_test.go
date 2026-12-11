package cli

import (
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
		if !ok || c.Description == "" || len(c.Steps) == 0 {
			t.Fatalf("invalid chain %s: %+v", name, c)
		}
		if _, offline := c.Params["OFFLINE"]; offline {
			t.Fatalf("chain %s still offers the removed offline switch", name)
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
		if !strings.Contains(steps, `"$RUN_TMP/`) || strings.Contains(steps, "jq ") || strings.Contains(steps, "--offline") {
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
