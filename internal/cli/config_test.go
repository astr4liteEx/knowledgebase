package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func configValue(t *testing.T, te *testEnv, args ...string) map[string]any {
	t.Helper()
	r := te.run(append([]string{"config", "get"}, args...)...)
	recs := records(t, r.stdout)
	if r.code != ExitOK || len(recs) != 1 {
		t.Fatalf("config get %v = %+v", args, r)
	}
	return recs[0]
}

func TestConfigPrecedence(t *testing.T) {
	te := newTestEnv(t)
	user := te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "server:\n  url: https://user.example.test\nnetwork:\n  timeout: 10s\n", 0o600)
	overlay := te.writeFile(filepath.Join(t.TempDir(), "overlay.yaml"), "server:\n  url: https://overlay.example.test/\n", 0o600)

	v := configValue(t, te, "network.timeout")
	if v["value"] != "10s" || v["source"] != "file" || v["from"] != user+":4" {
		t.Fatalf("file value = %v", v)
	}
	v = configValue(t, te, "network.retry_reads")
	if v["value"] != "false" || v["source"] != "default" {
		t.Fatalf("default value = %v", v)
	}
	if v = configValue(t, te, "server.url"); v["value"] != "https://user.example.test" {
		t.Fatalf("user file = %v", v)
	}
	if v = configValue(t, te, "server.url", "--config", overlay); v["value"] != "https://overlay.example.test" || v["from"] != overlay+":2" {
		t.Fatalf("--config overlay = %v", v)
	}
	te.vars["KNOWLEDGEBASE_URL"] = "https://env.example.test"
	if v = configValue(t, te, "server.url", "--config", overlay); v["value"] != "https://env.example.test" || v["source"] != "env" || v["from"] != "KNOWLEDGEBASE_URL" {
		t.Fatalf("env = %v", v)
	}
	if v = configValue(t, te, "--server", "https://flag.example.test", "server.url", "--config", overlay); v["value"] != "https://flag.example.test" || v["source"] != "flag" {
		t.Fatalf("flag = %v", v)
	}
	// KNOWLEDGEBASE_CONFIG names another user file.
	other := te.writeFile(filepath.Join(t.TempDir(), "other.yaml"), "cache:\n  path: ~/kb-cache.sqlite\n", 0o600)
	te.vars["KNOWLEDGEBASE_CONFIG"] = other
	if v = configValue(t, te, "cache.path"); v["value"] != filepath.Join(te.vars["HOME"], "kb-cache.sqlite") {
		t.Fatalf("KNOWLEDGEBASE_CONFIG and ~ = %v", v)
	}
	// Defaults follow XDG.
	delete(te.vars, "KNOWLEDGEBASE_CONFIG")
	if v = configValue(t, te, "server.token_file"); v["value"] != filepath.Join(te.configDir(), "token") {
		t.Fatalf("default token file = %v", v)
	}
	r := te.run("config", "get", "server")
	if recs := records(t, r.stdout); len(recs) != 6 {
		t.Fatalf("section = %d records", len(recs))
	}
	r = te.run("config", "get", "nope")
	if r.code != ExitProblems || !strings.Contains(r.stderr, "no setting nope") {
		t.Fatalf("unknown path = %+v", r)
	}
}

func TestConfigRefusesUnknownKeysAndBadValues(t *testing.T) {
	te := newTestEnv(t)
	path := filepath.Join(te.configDir(), "config.yaml")
	cases := map[string]string{
		"servr:\n  url: https://kb.example.test\n":             `config.yaml:1: unknown key "servr"`,
		"server:\n  url: https://kb.example.test\n  urll: x\n": `config.yaml:3: unknown key "server.urll"`,
		"server:\n  url: ftp://kb.example.test\n":              `server.url: "ftp://kb.example.test" is not an http or https URL`,
		"network:\n  timeout: forever\n":                       "network.timeout",
		"server: https://kb.example.test\n":                    "server must be a mapping",
		"- a\n- b\n":                                           "settings must be a mapping",
		"server:\n  url: [a, b]\n":                             "server.url must be a single value",
	}
	for body, want := range cases {
		te.writeFile(path, body, 0o600)
		r := te.run("config", "get")
		if r.code != ExitFailed || !strings.Contains(r.stderr, want) {
			t.Errorf("%q: %+v, want %q", body, r, want)
		}
	}
	// x- keys are kept for others, at the top and inside a section.
	te.writeFile(path, "x-tool:\n  colour: blue\nserver:\n  url: https://kb.example.test\n  x-note: hand-made\n", 0o600)
	r := te.run("config", "get")
	if r.code != ExitOK || !strings.Contains(r.stdout, `"key":"x-tool","value":"{\"colour\":\"blue\"}"`) || !strings.Contains(r.stdout, `"key":"server.x-note","value":"hand-made"`) {
		t.Fatalf("x- keys = %+v", r)
	}
	// A missing --config file is an error; a missing user file is not.
	os.Remove(path)
	if r := te.run("config", "get", "--config", filepath.Join(t.TempDir(), "missing.yaml")); r.code != ExitFailed {
		t.Fatalf("missing --config = %+v", r)
	}
	if r := te.run("config", "get"); r.code != ExitOK {
		t.Fatalf("no user file = %+v", r)
	}
}

func TestConfigSetAndUnsetKeepComments(t *testing.T) {
	te := newTestEnv(t)
	path := te.writeFile(filepath.Join(te.configDir(), "config.yaml"), `# knowledgebase settings, kept by hand
server:
  # where the server lives
  url: https://old.example.test # the old one
x-mine:
  keep: [1, 2]
`, 0o644)
	r := te.run("config", "set", "server.url", "https://kb.example.test/")
	recs := records(t, r.stdout)
	if r.code != ExitOK || len(recs) != 1 || recs[0]["value"] != "https://kb.example.test" || recs[0]["source"] != "file" {
		t.Fatalf("set = %+v", r)
	}
	data, _ := os.ReadFile(path)
	text := string(data)
	for _, want := range []string{"# knowledgebase settings, kept by hand", "# where the server lives", "url: https://kb.example.test # the old one", "x-mine:", "keep: [1, 2]"} {
		if !strings.Contains(text, want) {
			t.Fatalf("file lost %q:\n%s", want, text)
		}
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %v", info.Mode().Perm())
	}
	if r := te.run("config", "set", "network.retry_reads", "TRUE"); r.code != ExitOK {
		t.Fatalf("set bool = %+v", r)
	}
	if r := te.run("config", "set", "cache.path", "~/elsewhere/cache.sqlite"); r.code != ExitOK {
		t.Fatalf("set path = %+v", r)
	}
	data, _ = os.ReadFile(path)
	if !strings.Contains(string(data), "retry_reads: true") || !strings.Contains(string(data), "path: ~/elsewhere/cache.sqlite") {
		t.Fatalf("file =\n%s", data)
	}
	if r := te.run("config", "set", "x-mine.list", "a", "b"); r.code != ExitOK {
		t.Fatalf("set x- list = %+v", r)
	}
	// Refusals change nothing and never echo a token-looking value.
	before, _ := os.ReadFile(path)
	for _, args := range [][]string{
		{"config", "set", "server.token", "kb_abcdefgh_supersecret"},
		{"config", "set", "server.url", "not a url"},
		{"config", "set", "bogus.key", "1"},
	} {
		r := te.run(args...)
		if r.code != ExitProblems || strings.Contains(r.stderr, "supersecret") {
			t.Fatalf("%v = %+v", args, r)
		}
	}
	if r := te.run("config", "set", "server.token", "kb_abcdefgh_supersecret"); !strings.Contains(r.stderr, "tokens are never settings") {
		t.Fatalf("token message = %q", r.stderr)
	}
	if r := te.run("config", "set", "server.url", "a", "b"); r.code != ExitUsage {
		t.Fatalf("two values for a scalar = %+v", r)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("a refused set changed the file")
	}
	r = te.run("config", "unset", "server.url", "network.retry_reads", "x-mine")
	if r.code != ExitOK {
		t.Fatalf("unset = %+v", r)
	}
	data, _ = os.ReadFile(path)
	if strings.Contains(string(data), "knowledgebase.example.test") || strings.Contains(string(data), "retry_reads") || strings.Contains(string(data), "x-mine") {
		t.Fatalf("unset left values:\n%s", data)
	}
	if !strings.Contains(string(data), "# knowledgebase settings, kept by hand") || !strings.Contains(string(data), "path: ~/elsewhere/cache.sqlite") {
		t.Fatalf("unset lost other content:\n%s", data)
	}
	if v := configValue(t, te, "server.url"); v["source"] != "default" || v["value"] != "" {
		t.Fatalf("after unset = %v", v)
	}
	// --config is the file set writes when it is given.
	overlay := filepath.Join(t.TempDir(), "overlay.yaml")
	if r := te.run("config", "set", "--config", overlay, "defaults.emit", "finding"); r.code != ExitOK {
		t.Fatalf("set --config = %+v", r)
	}
	if data, err := os.ReadFile(overlay); err != nil || !strings.Contains(string(data), "emit: finding") {
		t.Fatalf("overlay = %q %v", data, err)
	}
}

func TestConfigSetWritesThroughALink(t *testing.T) {
	te := newTestEnv(t)
	// A settings file kept in a dotfiles folder and linked in.
	real := te.writeFile(filepath.Join(t.TempDir(), "dotfiles", "knowledgebase.yaml"), "# mine\nserver:\n  url: https://old.example.test\n", 0o600)
	link := filepath.Join(te.configDir(), "config.yaml")
	if err := os.MkdirAll(te.configDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if r := te.run("config", "set", "server.url", "https://kb.example.test"); r.code != ExitOK {
		t.Fatalf("set = %+v", r)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("the link was replaced: %v %v", info.Mode(), err)
	}
	data, _ := os.ReadFile(real)
	if !strings.Contains(string(data), "# mine") || !strings.Contains(string(data), "url: https://kb.example.test") {
		t.Fatalf("linked file =\n%s", data)
	}
	// No temporary file is left behind.
	if entries, _ := os.ReadDir(filepath.Dir(real)); len(entries) != 1 {
		t.Fatalf("dotfiles folder = %v", entries)
	}
}

func TestTokenRules(t *testing.T) {
	te := newTestEnv(t)
	token := "kb_" + strings.Repeat("a", 8) + "_" + strings.Repeat("s", 43)
	tokenFile := te.writeFile(filepath.Join(te.configDir(), "token"), token+"\n", 0o600)
	load := func(flags map[string]string) *Config {
		t.Helper()
		cfg, err := LoadConfig(te.env.getenv, "", flags)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	if got, err := load(nil).Token(); err != nil || got != token {
		t.Fatalf("default token file = %q %v", got, err)
	}
	te.vars["KNOWLEDGEBASE_TOKEN"] = "kb_fromenv_x"
	if got, _ := load(nil).Token(); got != "kb_fromenv_x" {
		t.Fatalf("KNOWLEDGEBASE_TOKEN should win over the token file, got %q", got)
	}
	other := te.writeFile(filepath.Join(t.TempDir(), "flag-token"), "kb_fromflag_y", 0o600)
	if got, _ := load(map[string]string{"token-file": other}).Token(); got != "kb_fromflag_y" {
		t.Fatalf("--token-file should win over KNOWLEDGEBASE_TOKEN, got %q", got)
	}
	delete(te.vars, "KNOWLEDGEBASE_TOKEN")
	os.Chmod(tokenFile, 0o644)
	_, err := load(nil).Token()
	if err == nil || !strings.Contains(err.Error(), "readable by others") || strings.Contains(err.Error(), token) {
		t.Fatalf("world-readable token file = %v", err)
	}
	os.Remove(tokenFile)
	if _, err := load(nil).Token(); !errors.Is(err, ErrNoToken) {
		t.Fatalf("no token = %v", err)
	}
	te.vars["KNOWLEDGEBASE_TOKEN_FILE"] = filepath.Join(t.TempDir(), "named-but-missing")
	if _, err := load(nil).Token(); err == nil || errors.Is(err, ErrNoToken) {
		t.Fatalf("a named missing token file should be an error of its own: %v", err)
	}
	if got := TokenPreview(token); got != "kb_aaa…(55 chars)" {
		t.Fatalf("preview = %q", got)
	}
	// config get never prints a token, from a file or the environment.
	te.vars["KNOWLEDGEBASE_TOKEN"] = token
	if r := te.run("config", "get"); strings.Contains(r.stdout+r.stderr, token) || strings.Contains(r.stdout, "supersecret") {
		t.Fatal("config get printed the token")
	}
}

func TestServerURLValidation(t *testing.T) {
	good := map[string]string{
		"https://kb.example.test":        "https://kb.example.test",
		"http://127.0.0.1:8080/":         "http://127.0.0.1:8080",
		"https://proxy.example.test/kb/": "https://proxy.example.test/kb",
	}
	for in, want := range good {
		if got, err := normalizeServerURL(in); err != nil || got != want {
			t.Errorf("%q = %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"knowledgebase.example.test", "ftp://kb.example.test", "https://user:pw@knowledgebase.example.test", "https://kb.example.test/?a=1", "https://kb.example.test/#x", "https://"} {
		if _, err := normalizeServerURL(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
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
	// -- ends the flags.
	r := te.run("config", "get", "--", "--json")
	if r.code != ExitProblems || !strings.Contains(r.stderr, "no setting --json") {
		t.Fatalf("-- = %+v", r)
	}
}
