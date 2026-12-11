package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func configValue(t *testing.T, te *testEnv, args ...string) map[string]any {
	t.Helper()
	r := te.run(append([]string{"config", "get"}, args...)...)
	if r.code != ExitOK {
		t.Fatalf("config get %v = %+v", args, r)
	}
	recs := records(t, r.stdout)
	if len(recs) != 1 {
		t.Fatalf("config get %v = %v", args, recs)
	}
	return recs[0]
}

func TestConfigPrecedence(t *testing.T) {
	te := newTestEnv(t)
	global := filepath.Join(te.configDir(), "config.yaml")
	te.writeFile(global, "data:\n  dir: /global\n", 0o600)
	overlay := te.writeFile(filepath.Join(t.TempDir(), "o.yaml"), "data:\n  dir: /overlay\n", 0o600)
	if v := configValue(t, te, "data.dir"); v["value"] != "/global" {
		t.Fatalf("global = %v", v)
	}
	if v := configValue(t, te, "data.dir", "--config", overlay); v["value"] != "/overlay" || v["from"] != overlay+":2" {
		t.Fatalf("overlay = %v", v)
	}
	te.vars["KNOWLEDGEBASE_DATA"] = filepath.Join(te.vars["HOME"], "env")
	if v := configValue(t, te, "data.dir", "--config", overlay); strings.HasSuffix(v["value"].(string), "/env") == false {
		t.Fatalf("env = %v", v)
	}
	if v := configValue(t, te, "--data", filepath.Join(te.vars["HOME"], "flag"), "data.dir", "--config", overlay); !strings.HasSuffix(v["value"].(string), "/flag") {
		t.Fatalf("flag = %v", v)
	}
}

func TestConfigRefusesUnknownKeysAndBadValues(t *testing.T) {
	te := newTestEnv(t)
	for content, want := range map[string]string{
		"data:\n  dirr: x\n":                `config.yaml:2: unknown key "data.dirr"`,
		"defaults:\n  emit: [a, b]\n":       "defaults.emit must be a single value",
		"network:\n  timeout: 30s\n":        `config.yaml:1: unknown key "network"`,
		"server:\n  url: https://kb.test\n": `config.yaml:1: unknown key "server"`,
	} {
		te.writeFile(filepath.Join(te.configDir(), "config.yaml"), content, 0o600)
		r := te.run("config", "get")
		if r.code != ExitFailed || !strings.Contains(r.stderr, want) {
			t.Fatalf("%q = %+v, want %q", content, r, want)
		}
	}
}

func TestConfigSetAndUnsetKeepComments(t *testing.T) {
	te := newTestEnv(t)
	path := filepath.Join(te.configDir(), "config.yaml")
	te.writeFile(path, "# mine\ndefaults:\n  emit: finding\n", 0o600)
	if r := te.run("config", "set", "defaults.emit", "table"); r.code != ExitOK {
		t.Fatalf("set = %+v", r)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "# mine") || !strings.Contains(string(data), "emit: table") {
		t.Fatalf("file =\n%s", data)
	}
	if r := te.run("config", "unset", "defaults.emit", "x-mine"); r.code != ExitOK {
		t.Fatalf("unset = %+v", r)
	}
	if v := configValue(t, te, "defaults.emit"); v["source"] != "default" {
		t.Fatalf("unset = %v", v)
	}
	if r := te.run("config", "set", "nope", "x"); r.code != ExitProblems {
		t.Fatalf("unknown setting = %+v", r)
	}
	if r := te.run("config", "set", "defaults.emit", "a", "b"); r.code != ExitUsage {
		t.Fatalf("two values = %+v", r)
	}
}

func TestConfigSetWritesThroughALink(t *testing.T) {
	te := newTestEnv(t)
	real := filepath.Join(t.TempDir(), "real.yaml")
	te.writeFile(real, "# mine\ndefaults:\n  format: markdown\n", 0o600)
	link := filepath.Join(te.configDir(), "config.yaml")
	if err := os.MkdirAll(te.configDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if r := te.run("config", "set", "defaults.emit", "finding"); r.code != ExitOK {
		t.Fatalf("set = %+v", r)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was replaced: %v %v", info, err)
	}
	data, _ := os.ReadFile(real)
	if !strings.Contains(string(data), "# mine") || !strings.Contains(string(data), "emit: finding") {
		t.Fatalf("linked file =\n%s", data)
	}
}

func TestGlobalFlagsAnywhere(t *testing.T) {
	te := newTestEnv(t)
	overlay := te.writeFile(filepath.Join(t.TempDir(), "o.yaml"), "defaults:\n  emit: finding\n", 0o600)
	for _, args := range [][]string{
		{"--config", overlay, "config", "get", "defaults.emit"},
		{"config", "--config", overlay, "get", "defaults.emit"},
		{"config", "get", "--config", overlay, "defaults.emit"},
		{"config", "get", "defaults.emit", "--config=" + overlay},
	} {
		r := te.run(args...)
		if recs := records(t, r.stdout); r.code != ExitOK || len(recs) != 1 || recs[0]["value"] != "finding" {
			t.Fatalf("%v = %+v", args, r)
		}
	}
}
