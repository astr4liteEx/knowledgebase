package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaults(t *testing.T) {
	cfg := DefaultConfig()
	if cfg.Listen != "127.0.0.1:8080" || cfg.DataDir != "./data" {
		t.Fatalf("defaults = %#v", cfg)
	}
	if cfg.RequestBodyLimit() != 32*1024*1024 {
		t.Fatalf("body limit = %d", cfg.RequestBodyLimit())
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestLoadConfigFileAndEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	data := []byte(`
listen: 127.0.0.1:9090
data_dir: /tmp/knowledgebase-data
x-plugin: {anything: true}
log:
  level: debug
  format: json
limits:
  request_body: 1MiB
backup:
  enabled: false
`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:9090" || cfg.DataDir != "/tmp/knowledgebase-data" || cfg.Log.Format != "json" {
		t.Fatalf("config = %#v", cfg)
	}
	if cfg.RequestBodyLimit() != 1024*1024 {
		t.Fatalf("body limit = %d", cfg.RequestBodyLimit())
	}
	if cfg.Backup.Enabled {
		t.Fatal("backup enabled = true")
	}
	if cfg.Backup.Keep != 14 || cfg.Backup.Every != "24h" {
		t.Fatalf("backup defaults lost: %#v", cfg.Backup)
	}
	t.Setenv("KNOWLEDGEBASE_LISTEN", "127.0.0.1:9191")
	t.Setenv("KNOWLEDGEBASE_LOG_LEVEL", "warn")
	cfg, err = LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != "127.0.0.1:9191" || cfg.Log.Level != "warn" {
		t.Fatalf("env config = %#v", cfg)
	}
}

func TestLoadConfigUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("bogus: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "bogus") {
		t.Fatalf("unknown key error = %v", err)
	}
	if _, err := LoadConfig(filepath.Join(dir, "missing.yaml")); err == nil {
		t.Fatal("explicit missing config accepted")
	}
}

func TestParseSize(t *testing.T) {
	tests := map[string]int64{
		"32MiB": 32 * 1024 * 1024,
		"1GiB":  1024 * 1024 * 1024,
		"1024":  1024,
		"2KB":   2000,
	}
	for text, want := range tests {
		got, err := ParseSize(text)
		if err != nil || got != want {
			t.Errorf("ParseSize(%q) = %d, %v; want %d", text, got, err, want)
		}
	}
	if _, err := ParseSize("nope"); err == nil {
		t.Fatal("accepted invalid size")
	}
}

func TestValidateConfig(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Listen = "nope"
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted invalid listen")
	}
	cfg = DefaultConfig()
	cfg.BaseURL = "ftp://example.test"
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted non-http base URL")
	}
	cfg = DefaultConfig()
	cfg.Log.Level = "loud"
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted invalid log level")
	}
	cfg = DefaultConfig()
	cfg.Checks.Timeout = "soon"
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted invalid duration")
	}
}

func TestGitHubOAuthConfiguration(t *testing.T) {
	cfg := DefaultConfig()
	cfg.GitHub.ClientID = "example-client"
	if err := cfg.Validate(); err == nil {
		t.Fatal("accepted GitHub configuration without a client secret")
	}
	cfg.GitHub.ClientSecret = "test-secret"
	for _, base := range []string{"", "http://kb.example.test", "https://kb.example.test/path", "https://kb.example.test?x=1"} {
		cfg.BaseURL = base
		if err := cfg.Validate(); err == nil {
			t.Errorf("accepted GitHub login with base URL %q", base)
		}
	}
	for _, base := range []string{"https://kb.example.test", "http://127.0.0.1:8080", "http://[::1]:8080"} {
		cfg.BaseURL = base
		if err := cfg.Validate(); err != nil {
			t.Errorf("rejected base URL %q: %v", base, err)
		}
	}
}

func TestAIConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("ai:\n  enabled: true\n  model: example-model\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KNOWLEDGEBASE_AI_OPENAI_API_KEY", "")
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("enabled drafting accepted a missing provider credential")
	}
	t.Setenv("KNOWLEDGEBASE_AI_OPENAI_API_KEY", "fake-provider-credential")
	cfg, err := LoadConfig(path)
	if err != nil || !cfg.AI.Enabled || cfg.AI.Model != "example-model" {
		t.Fatalf("could not load AI configuration: %v", err)
	}
	for _, item := range cfg.ProcessItems() {
		if strings.Contains(item.Value, "fake-provider-credential") {
			t.Fatal("settings exposed the provider credential")
		}
	}
	t.Setenv("KNOWLEDGEBASE_AI_ENABLED", "false")
	cfg, err = LoadConfig(path)
	if err != nil || cfg.AI.Enabled {
		t.Fatalf("environment did not disable drafting: %v", err)
	}
	if err := os.WriteFile(path, []byte("ai:\n  api_key: fake-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("provider credential accepted from YAML")
	}
}

func TestSecureCookies(t *testing.T) {
	cfg := DefaultConfig()
	cfg.BaseURL = "https://kb.example.test"
	if !cfg.SecureCookies() {
		t.Fatal("https base URL should set Secure")
	}
	cfg.BaseURL = "http://kb.example.test"
	if cfg.SecureCookies() {
		t.Fatal("http base URL should not set Secure")
	}
}

func TestConfigSourcesAndSettingsBase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("backup:\n  every: 12h\n  dir: /srv/knowledgebase-backups\n  after: restic backup \"$1\"\nchecks:\n  workers: 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KNOWLEDGEBASE_LOG_LEVEL", "debug")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"backup.every": "file", "backup.dir": "file", "checks.workers": "file",
		"log.level": "env", "backup.keep": "default", "listen": "default",
	} {
		if got := string(cfg.Source(key)); got != want {
			t.Errorf("source of %s = %s, want %s", key, got, want)
		}
	}
	base := cfg.SettingsBase()
	if base["backup.every"].Value != "12h" || base["backup.keep"].Value != "14" || base["checks.workers"].Value != "3" {
		t.Fatalf("settings base = %+v", base)
	}
	var after, level bool
	for _, item := range cfg.ProcessItems() {
		switch item.Key {
		case "backup.after":
			after = item.Value == `restic backup "$1"` && string(item.Source) == "file"
		case "log.level":
			level = item.Value == "debug" && string(item.Source) == "env"
		}
	}
	if !after || !level {
		t.Fatalf("process items = %+v", cfg.ProcessItems())
	}
}

func TestConfigFileObeysSettingRanges(t *testing.T) {
	for _, body := range []string{
		"backup:\n  every: 30m\n",
		"backup:\n  keep: 0\n",
		"backup:\n  dir: relative/backups\n",
		"checks:\n  workers: 64\n",
		"checks:\n  change_budget: 1s\n",
	} {
		path := filepath.Join(t.TempDir(), "config.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadConfig(path); err == nil {
			t.Errorf("accepted %q", body)
		}
	}
}

func TestChecksDisabledFromEnv(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KNOWLEDGEBASE_CHECKS_DISABLED", "1")
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Checks.Disabled {
		t.Fatal("checks disabled = false")
	}
	found := false
	for _, item := range cfg.ProcessItems() {
		if item.Key == "checks.disabled" {
			found = true
			if item.Value != "true" || item.Source != "env" {
				t.Fatalf("checks.disabled item = %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("no checks.disabled process item: %+v", cfg.ProcessItems())
	}
	t.Setenv("KNOWLEDGEBASE_CHECKS_DISABLED", "maybe")
	if _, err := LoadConfig(path); err == nil || !strings.Contains(err.Error(), "KNOWLEDGEBASE_CHECKS_DISABLED") {
		t.Fatalf("bad bool = %v", err)
	}
}

func TestLifecycleConfiguration(t *testing.T) {
	for _, name := range []string{"KNOWLEDGEBASE_LIFECYCLE_ENABLED", "KNOWLEDGEBASE_LIFECYCLE_SOFTWARE_ENABLED", "KNOWLEDGEBASE_LIFECYCLE_USER_AGENT", "KNOWLEDGEBASE_LIFECYCLE_API_KEY"} {
		t.Setenv(name, "")
	}
	path := filepath.Join(t.TempDir(), "config.yaml")
	write := func(text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("")
	if cfg, err := LoadConfig(path); err != nil || cfg.Lifecycle.Enabled || cfg.Lifecycle.SoftwareEnabled {
		t.Fatalf("lifecycle lookups are on without being asked for: %v", err)
	}
	// Enabling is enough: no key is needed.
	write("lifecycle:\n  enabled: true\n")
	if cfg, err := LoadConfig(path); err != nil || !cfg.Lifecycle.Enabled || cfg.Lifecycle.APIKey != "" {
		t.Fatalf("could not enable lifecycle lookups: %v", err)
	}
	t.Setenv("KNOWLEDGEBASE_LIFECYCLE_API_KEY", "fake-lifecycle-credential")
	t.Setenv("KNOWLEDGEBASE_LIFECYCLE_USER_AGENT", "inventory (+https://ops.example.test)")
	cfg, err := LoadConfig(path)
	if err != nil || cfg.Lifecycle.APIKey != "fake-lifecycle-credential" || cfg.Lifecycle.UserAgent != "inventory (+https://ops.example.test)" ||
		cfg.Source("lifecycle.enabled") != "file" || cfg.Source("lifecycle.user_agent") != "env" {
		t.Fatalf("lifecycle configuration = %v", err)
	}
	for _, item := range cfg.ProcessItems() {
		if strings.Contains(item.Value, "fake-lifecycle-credential") {
			t.Fatal("settings exposed the lifecycle API key")
		}
	}
	t.Setenv("KNOWLEDGEBASE_LIFECYCLE_ENABLED", "0")
	if cfg, err := LoadConfig(path); err != nil || cfg.Lifecycle.Enabled {
		t.Fatalf("the environment did not disable lifecycle lookups: %v", err)
	}
	t.Setenv("KNOWLEDGEBASE_LIFECYCLE_ENABLED", "")
	t.Setenv("KNOWLEDGEBASE_LIFECYCLE_SOFTWARE_ENABLED", "true")
	if cfg, err := LoadConfig(path); err != nil || !cfg.Lifecycle.SoftwareEnabled || cfg.Source("lifecycle.software_enabled") != "env" {
		t.Fatalf("could not enable software lifecycle independently: %v", err)
	}
	t.Setenv("KNOWLEDGEBASE_LIFECYCLE_SOFTWARE_ENABLED", "")
	for name, value := range map[string]string{
		"KNOWLEDGEBASE_LIFECYCLE_ENABLED":          "perhaps",
		"KNOWLEDGEBASE_LIFECYCLE_SOFTWARE_ENABLED": "perhaps",
		"KNOWLEDGEBASE_LIFECYCLE_USER_AGENT":       "two\nlines",
		"KNOWLEDGEBASE_LIFECYCLE_API_KEY":          "fake-lifecycle-credential with a space",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, value)
			if _, err := LoadConfig(path); err == nil {
				t.Error("accepted")
			} else if strings.Contains(err.Error(), "fake-lifecycle-credential") {
				t.Errorf("the error repeats the key: %v", err)
			}
		})
	}
	write("lifecycle:\n  api_key: fake-lifecycle-credential\n")
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("the API key was accepted from YAML")
	}
}
