package cli

import (
	"bytes"
	"encoding/json"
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
	data, err := os.ReadFile(filepath.Join("..", "..", "integrations", "rpt-tui", "kb.yaml"))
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
	for _, name := range []string{"kb-browse", "kb-add-finding", "kb-add-page", "kb-match-nessus"} {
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
	for _, name := range []string{"kb-add-finding", "kb-add-page", "kb-match-nessus"} {
		steps := strings.Join(chains[name].Steps, "\n")
		if !strings.Contains(steps, "--published-only") || !strings.Contains(steps, `"$RUN_TMP/`) ||
			!strings.Contains(steps, `x-kb-id`) || !strings.Contains(steps, `x-kb-slug`) || !strings.Contains(steps, `x-kb-json`) {
			t.Errorf("%s does not stage published entries with compatible provenance: %s", name, steps)
		}
	}
	if len(chains) != 4 || chains["kb-match-nessus"].Params["RESULTS"].Kind != "file" {
		t.Fatalf("unexpected chains: %+v", chains)
	}
}

func TestRPTTUIProvenanceConversion(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not on PATH")
	}
	tmp := t.TempDir()
	input := filepath.Join(tmp, "kb-finding.jsonl")
	step := tuiChains(t)["kb-add-finding"].Steps[1]
	convert := func(content string) (string, error) {
		t.Helper()
		if err := os.WriteFile(input, []byte(content+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-o", "pipefail", "-c", step)
		cmd.Env = append(os.Environ(), "RUN_TMP="+tmp)
		output, err := cmd.CombinedOutput()
		return string(output), err
	}
	line := `{"kind":"finding","x-kb":{"id":"kb-example","slug":"example","custom":{"keep":true}},"x-other":"retained"}`
	if output, err := convert(line); err != nil {
		t.Fatalf("conversion failed: %s: %v", output, err)
	}
	data, err := os.ReadFile(filepath.Join(tmp, "kb-rpt.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	rec := records(t, string(data))[0]
	var original map[string]any
	if err := json.Unmarshal([]byte(rec["x-kb-json"].(string)), &original); err != nil {
		t.Fatal(err)
	}
	if rec["x-kb-id"] != "kb-example" || rec["x-kb-slug"] != "example" || rec["x-other"] != "retained" ||
		original["custom"].(map[string]any)["keep"] != true {
		t.Fatalf("lost provenance or unknown members: %v", rec)
	}
	for _, conflict := range []string{"x-kb-id", "x-kb-slug", "x-kb-json"} {
		line := `{"kind":"finding","x-kb":{"id":"kb-example"},"` + conflict + `":"already here"}`
		if output, err := convert(line); err == nil || !strings.Contains(output, "conflicting kb provenance") {
			t.Fatalf("%s was overwritten: %v: %s", conflict, err, output)
		}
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
	copyFile(filepath.Join("..", "..", "scripts", "install.sh"), filepath.Join(archive, "install.sh"), 0o644)
	copyFile(filepath.Join("..", "..", "integrations", "rpt-tui", "kb.yaml"), filepath.Join(archive, "integrations", "rpt-tui", "kb.yaml"), 0o644)
	if err := os.MkdirAll(filepath.Join(archive, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"kb", "kb-server"} {
		if err := os.WriteFile(filepath.Join(archive, "bin", name), []byte("#!/bin/sh\nprintf 'kb 0.1.0\\n'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	target := filepath.Join(home, "config", "rpt-tui", "chains.d", "kb.yaml")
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
		t.Fatalf("ordinary install changed rpt-tui config: %v", err)
	}
	for range 2 {
		if out, err := install("--rpt-tui"); err != nil {
			t.Fatalf("opt-in install: %v: %s", err, out)
		}
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(archive, "integrations", "rpt-tui", "kb.yaml"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("installed chain differs: %v", err)
	}
	const userFile = "chains:\n  mine:\n    steps: [true]\n"
	if err := os.WriteFile(target, []byte(userFile), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := install("--rpt-tui")
	if err == nil || !strings.Contains(out, "left it unchanged") {
		t.Fatalf("different chain was not refused: %v: %s", err, out)
	}
	if got, err = os.ReadFile(target); err != nil || string(got) != userFile {
		t.Fatalf("different chain was overwritten: %q %v", got, err)
	}
}
