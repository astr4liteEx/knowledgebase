package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Size is a byte count written in YAML as 32MiB or 1048576.
type Size int64

func (s *Size) UnmarshalYAML(node *yaml.Node) error {
	var text string
	if err := node.Decode(&text); err == nil {
		value, err := ParseSize(text)
		if err != nil {
			return err
		}
		*s = Size(value)
		return nil
	}
	var n int64
	if err := node.Decode(&n); err != nil {
		return err
	}
	*s = Size(n)
	return nil
}

// ParseSize parses KiB, MiB, GiB and plain byte counts.
func ParseSize(text string) (int64, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, fmt.Errorf("empty size")
	}
	multiplier := int64(1)
	upper := strings.ToUpper(text)
	for suffix, mult := range map[string]int64{
		"KIB": 1024, "MIB": 1024 * 1024, "GIB": 1024 * 1024 * 1024,
		"KB": 1000, "MB": 1000 * 1000, "GB": 1000 * 1000 * 1000,
	} {
		if strings.HasSuffix(upper, suffix) {
			multiplier = mult
			text = strings.TrimSpace(text[:len(text)-len(suffix)])
			break
		}
	}
	n, err := strconv.ParseInt(text, 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid size %q", text)
	}
	return n * multiplier, nil
}

// LogConfig controls slog output.
type LogConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// LimitsConfig holds the request body cap. Other limits are owned by the
// domain, render and check packages.
type LimitsConfig struct {
	RequestBody Size `yaml:"request_body"`
}

// ChecksConfig is the check worker's process configuration.
type ChecksConfig struct {
	Workers      int    `yaml:"workers"`
	Timeout      string `yaml:"timeout"`
	ChangeBudget string `yaml:"change_budget"`
}

// BackupConfig is the backup scheduler configuration.
type BackupConfig struct {
	Enabled bool   `yaml:"enabled"`
	Dir     string `yaml:"dir"`
	Every   string `yaml:"every"`
	Keep    int    `yaml:"keep"`
	OnStart bool   `yaml:"on_start"`
	After   string `yaml:"after"`
}

// Config is the process configuration. Application settings editable in the
// admin UI live in the database; these are process settings and need a
// restart after a change.
type Config struct {
	Listen  string       `yaml:"listen"`
	BaseURL string       `yaml:"base_url"`
	DataDir string       `yaml:"data_dir"`
	Log     LogConfig    `yaml:"log"`
	Limits  LimitsConfig `yaml:"limits"`
	Checks  ChecksConfig `yaml:"checks"`
	Backup  BackupConfig `yaml:"backup"`
}

// DefaultConfig returns the built-in process defaults.
func DefaultConfig() Config {
	return Config{
		Listen:  "127.0.0.1:8080",
		DataDir: "./data",
		Log:     LogConfig{Level: "info", Format: "text"},
		Limits:  LimitsConfig{RequestBody: Size(32 * 1024 * 1024)},
		Checks:  ChecksConfig{Workers: 2, Timeout: "120s", ChangeBudget: "10m"},
		Backup:  BackupConfig{Enabled: true, Dir: "/backups", Every: "24h", Keep: 14},
	}
}

// LoadConfig reads defaults, a YAML file and environment overrides in that
// order. An explicitly named file must exist; the default /etc/kb/config.yaml
// is optional. Unknown keys are errors except x-*.
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	explicit := path != ""
	if path == "" {
		path = os.Getenv("KB_CONFIG")
		if path != "" {
			explicit = true
		}
	}
	if path == "" {
		path = "/etc/kb/config.yaml"
	}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := decodeConfig(data, &cfg); err != nil {
			return cfg, fmt.Errorf("%s: %w", path, err)
		}
	case errors.Is(err, os.ErrNotExist) && !explicit:
		// Defaults are complete without the file.
	default:
		return cfg, fmt.Errorf("%s: %w", path, err)
	}

	setIf := func(env string, target *string) {
		if value := os.Getenv(env); value != "" {
			*target = value
		}
	}
	setIf("KB_LISTEN", &cfg.Listen)
	setIf("KB_BASE_URL", &cfg.BaseURL)
	setIf("KB_DATA_DIR", &cfg.DataDir)
	setIf("KB_LOG_LEVEL", &cfg.Log.Level)
	setIf("KB_LOG_FORMAT", &cfg.Log.Format)
	if value := os.Getenv("KB_LIMITS_REQUEST_BODY"); value != "" {
		size, err := ParseSize(value)
		if err != nil {
			return cfg, fmt.Errorf("KB_LIMITS_REQUEST_BODY: %w", err)
		}
		cfg.Limits.RequestBody = Size(size)
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

func decodeConfig(data []byte, cfg *Config) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 {
		return nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("configuration must be a mapping")
	}
	known := map[string]bool{
		"listen": true, "base_url": true, "data_dir": true,
		"log": true, "limits": true, "checks": true, "backup": true,
	}
	filtered := make([]*yaml.Node, 0, len(root.Content))
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := root.Content[i].Value
		if strings.HasPrefix(key, "x-") {
			continue
		}
		if !known[key] {
			return fmt.Errorf("unknown key %q", key)
		}
		filtered = append(filtered, root.Content[i], root.Content[i+1])
	}
	root.Content = filtered
	encoded, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(encoded))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("more than one YAML document")
		}
		return err
	}
	return nil
}

// Validate checks the process configuration.
func (c Config) Validate() error {
	if strings.TrimSpace(c.Listen) == "" {
		return fmt.Errorf("listen is required")
	}
	if _, _, err := net.SplitHostPort(c.Listen); err != nil {
		return fmt.Errorf("listen %q: %w", c.Listen, err)
	}
	if strings.TrimSpace(c.DataDir) == "" {
		return fmt.Errorf("data_dir is required")
	}
	if c.BaseURL != "" {
		u, err := url.Parse(c.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("base_url %q must be an absolute http or https URL", c.BaseURL)
		}
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("log.level %q must be debug, info, warn or error", c.Log.Level)
	}
	switch c.Log.Format {
	case "text", "json":
	default:
		return fmt.Errorf("log.format %q must be text or json", c.Log.Format)
	}
	if c.Limits.RequestBody <= 0 {
		return fmt.Errorf("limits.request_body must be positive")
	}
	if c.Checks.Workers <= 0 {
		return fmt.Errorf("checks.workers must be positive")
	}
	for name, value := range map[string]string{
		"checks.timeout": c.Checks.Timeout, "checks.change_budget": c.Checks.ChangeBudget,
		"backup.every": c.Backup.Every,
	} {
		if value == "" {
			continue
		}
		if _, err := time.ParseDuration(value); err != nil {
			return fmt.Errorf("%s %q: %w", name, value, err)
		}
	}
	if c.Backup.Keep < 0 {
		return fmt.Errorf("backup.keep must not be negative")
	}
	return nil
}

// DBPath returns the SQLite database path under data_dir.
func (c Config) DBPath() string { return filepath.Join(c.DataDir, "kb.sqlite") }

// RequestBodyLimit returns the body cap in bytes.
func (c Config) RequestBodyLimit() int64 { return int64(c.Limits.RequestBody) }

// SecureCookies reports whether the public base URL is HTTPS.
func (c Config) SecureCookies() bool {
	return strings.HasPrefix(strings.ToLower(c.BaseURL), "https://")
}

// NewLogger builds the process logger.
func (c Config) NewLogger(w io.Writer) *slog.Logger {
	level := slog.LevelInfo
	switch c.Log.Level {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	var handler slog.Handler
	if c.Log.Format == "json" {
		handler = slog.NewJSONHandler(w, opts)
	} else {
		handler = slog.NewTextHandler(w, opts)
	}
	return slog.New(handler)
}
