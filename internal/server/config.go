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
	"regexp"
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/lifecycle"
	"github.com/astr4liteEx/knowledgebase/internal/settings"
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
	// Disabled is the slim deployment: no policy checks run. Changes go
	// ready after structural validation with one skipped run.
	Disabled bool `yaml:"disabled"`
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

// GitHubConfig enables GitHub OAuth login. The client secret is read only
// from the environment and is never part of the YAML or settings API.
type GitHubConfig struct {
	ClientID     string `yaml:"client_id"`
	ClientSecret string `yaml:"-"`
}

// AIConfig enables the optional OpenAI adapter. The credential is read
// exclusively from the environment and never exposed through settings.
type AIConfig struct {
	Enabled bool   `yaml:"enabled"`
	Model   string `yaml:"model"`
	APIKey  string `yaml:"-"`
}

// LifecycleConfig enables hardware lifecycle lookups at eol.network. The API
// key is optional, read only from the environment and never exposed through
// settings.
type LifecycleConfig struct {
	Enabled         bool   `yaml:"enabled"`
	SoftwareEnabled bool   `yaml:"software_enabled"`
	UserAgent       string `yaml:"user_agent"`
	APIKey          string `yaml:"-"`
	// BaseURL replaces the source's origin; only tests set it.
	BaseURL         string `yaml:"-"`
	SoftwareBaseURL string `yaml:"-"`
}

// Config is the process configuration. Application settings editable in the
// admin UI live in the database; these are process settings and need a
// restart after a change. The backup and checks sections are the file layer
// under the database settings of the same names.
type Config struct {
	Listen  string       `yaml:"listen"`
	BaseURL string       `yaml:"base_url"`
	DataDir string       `yaml:"data_dir"`
	Log     LogConfig    `yaml:"log"`
	Limits  LimitsConfig `yaml:"limits"`
	Checks  ChecksConfig `yaml:"checks"`
	Backup  BackupConfig `yaml:"backup"`
	GitHub  GitHubConfig `yaml:"github"`
	AI      AIConfig     `yaml:"ai"`
	// Lifecycle is off unless the operator turns it on: it sends queries to
	// a third party.
	Lifecycle LifecycleConfig `yaml:"lifecycle"`

	// Sources records which layer set each dotted key; a missing key is the
	// built-in default.
	Sources map[string]settings.Source `yaml:"-"`
}

// SetSource records the layer that set a dotted key.
func (c *Config) SetSource(key string, source settings.Source) {
	if c.Sources == nil {
		c.Sources = make(map[string]settings.Source)
	}
	c.Sources[key] = source
}

// Source returns the layer that set a dotted key.
func (c Config) Source(key string) settings.Source {
	if source, ok := c.Sources[key]; ok {
		return source
	}
	return settings.SourceDefault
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

		Lifecycle: LifecycleConfig{UserAgent: lifecycle.DefaultUserAgent},
	}
}

// LoadConfig reads defaults, a YAML file and environment overrides in that
// order. An explicitly named file must exist; the default /etc/knowledgebase/config.yaml
// is optional. Unknown keys are errors except x-*.
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	explicit := path != ""
	if path == "" {
		path = os.Getenv("KNOWLEDGEBASE_CONFIG")
		if path != "" {
			explicit = true
		}
	}
	if path == "" {
		path = "/etc/knowledgebase/config.yaml"
	}
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		keys, err := decodeConfig(data, &cfg)
		if err != nil {
			return cfg, fmt.Errorf("%s: %w", path, err)
		}
		for _, key := range keys {
			cfg.SetSource(key, settings.SourceFile)
		}
	case errors.Is(err, os.ErrNotExist) && !explicit:
		// Defaults are complete without the file.
	default:
		return cfg, fmt.Errorf("%s: %w", path, err)
	}

	setIf := func(env, key string, target *string) {
		if value := os.Getenv(env); value != "" {
			*target = value
			cfg.SetSource(key, settings.SourceEnv)
		}
	}
	setIf("KNOWLEDGEBASE_LISTEN", "listen", &cfg.Listen)
	setIf("KNOWLEDGEBASE_BASE_URL", "base_url", &cfg.BaseURL)
	setIf("KNOWLEDGEBASE_DATA_DIR", "data_dir", &cfg.DataDir)
	setIf("KNOWLEDGEBASE_LOG_LEVEL", "log.level", &cfg.Log.Level)
	setIf("KNOWLEDGEBASE_LOG_FORMAT", "log.format", &cfg.Log.Format)
	setIf("KNOWLEDGEBASE_GITHUB_CLIENT_ID", "github.client_id", &cfg.GitHub.ClientID)
	cfg.GitHub.ClientSecret = os.Getenv("KNOWLEDGEBASE_GITHUB_CLIENT_SECRET")
	setIf("KNOWLEDGEBASE_AI_MODEL", "ai.model", &cfg.AI.Model)
	cfg.AI.APIKey = os.Getenv("KNOWLEDGEBASE_AI_OPENAI_API_KEY")
	if value := os.Getenv("KNOWLEDGEBASE_AI_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return cfg, fmt.Errorf("KNOWLEDGEBASE_AI_ENABLED: invalid boolean")
		}
		cfg.AI.Enabled = enabled
		cfg.SetSource("ai.enabled", settings.SourceEnv)
	}
	setIf("KNOWLEDGEBASE_LIFECYCLE_USER_AGENT", "lifecycle.user_agent", &cfg.Lifecycle.UserAgent)
	cfg.Lifecycle.APIKey = os.Getenv("KNOWLEDGEBASE_LIFECYCLE_API_KEY")
	if value := os.Getenv("KNOWLEDGEBASE_LIFECYCLE_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return cfg, fmt.Errorf("KNOWLEDGEBASE_LIFECYCLE_ENABLED: invalid boolean")
		}
		cfg.Lifecycle.Enabled = enabled
		cfg.SetSource("lifecycle.enabled", settings.SourceEnv)
	}
	if value := os.Getenv("KNOWLEDGEBASE_LIFECYCLE_SOFTWARE_ENABLED"); value != "" {
		enabled, err := strconv.ParseBool(value)
		if err != nil {
			return cfg, fmt.Errorf("KNOWLEDGEBASE_LIFECYCLE_SOFTWARE_ENABLED: invalid boolean")
		}
		cfg.Lifecycle.SoftwareEnabled = enabled
		cfg.SetSource("lifecycle.software_enabled", settings.SourceEnv)
	}
	if value := os.Getenv("KNOWLEDGEBASE_CHECKS_DISABLED"); value != "" {
		disabled, err := strconv.ParseBool(value)
		if err != nil {
			return cfg, fmt.Errorf("KNOWLEDGEBASE_CHECKS_DISABLED: %w", err)
		}
		cfg.Checks.Disabled = disabled
		cfg.SetSource("checks.disabled", settings.SourceEnv)
	}
	if value := os.Getenv("KNOWLEDGEBASE_LIMITS_REQUEST_BODY"); value != "" {
		size, err := ParseSize(value)
		if err != nil {
			return cfg, fmt.Errorf("KNOWLEDGEBASE_LIMITS_REQUEST_BODY: %w", err)
		}
		cfg.Limits.RequestBody = Size(size)
		cfg.SetSource("limits.request_body", settings.SourceEnv)
	}
	if err := cfg.Validate(); err != nil {
		return cfg, err
	}
	return cfg, nil
}

// decodeConfig decodes the YAML file over cfg and returns the dotted keys it
// set, so the settings page can name the file as their source.
func decodeConfig(data []byte, cfg *Config) ([]string, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("configuration must be a mapping")
	}
	known := map[string]bool{
		"listen": true, "base_url": true, "data_dir": true,
		"log": true, "limits": true, "checks": true, "backup": true, "github": true, "ai": true,
		"lifecycle": true,
	}
	filtered := make([]*yaml.Node, 0, len(root.Content))
	for i := 0; i+1 < len(root.Content); i += 2 {
		key := root.Content[i].Value
		if strings.HasPrefix(key, "x-") {
			continue
		}
		if !known[key] {
			return nil, fmt.Errorf("unknown key %q", key)
		}
		filtered = append(filtered, root.Content[i], root.Content[i+1])
	}
	root.Content = filtered
	encoded, err := yaml.Marshal(&doc)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(encoded))
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("more than one YAML document")
		}
		return nil, err
	}
	var keys []string
	var walk func(prefix string, node *yaml.Node)
	walk = func(prefix string, node *yaml.Node) {
		for i := 0; i+1 < len(node.Content); i += 2 {
			key := node.Content[i].Value
			if prefix != "" {
				key = prefix + "." + key
			}
			if value := node.Content[i+1]; value.Kind == yaml.MappingNode {
				walk(key, value)
			} else {
				keys = append(keys, key)
			}
		}
	}
	walk("", root)
	return keys, nil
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
	if c.GitHub.ClientID != "" || c.GitHub.ClientSecret != "" {
		if c.GitHub.ClientID == "" || c.GitHub.ClientSecret == "" {
			return fmt.Errorf("GitHub login needs both github.client_id and KNOWLEDGEBASE_GITHUB_CLIENT_SECRET")
		}
		u, err := url.Parse(c.BaseURL)
		if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
			return fmt.Errorf("GitHub login needs an absolute base_url without a path, query or fragment")
		}
		ip := net.ParseIP(u.Hostname())
		loopback := strings.EqualFold(u.Hostname(), "localhost") || (ip != nil && ip.IsLoopback())
		if u.Scheme != "https" && !(u.Scheme == "http" && loopback) {
			return fmt.Errorf("GitHub login requires HTTPS except on loopback")
		}
	}
	if c.AI.Enabled {
		if !regexp.MustCompile(`^[a-zA-Z0-9._:-]{1,128}$`).MatchString(c.AI.Model) || c.AI.APIKey == "" {
			return fmt.Errorf("AI drafting needs ai.model and KNOWLEDGEBASE_AI_OPENAI_API_KEY")
		}
	}
	if c.Lifecycle.Enabled || c.Lifecycle.SoftwareEnabled {
		// Both go in a request header.
		if !regexp.MustCompile(`^[\x21-\x7e]([\x20-\x7e]{0,198}[\x21-\x7e])?$`).MatchString(c.Lifecycle.UserAgent) {
			return fmt.Errorf("lifecycle.user_agent must be 1 to 200 printable ASCII characters")
		}
	}
	if c.Lifecycle.Enabled && !regexp.MustCompile(`^[\x21-\x7e]{0,200}$`).MatchString(c.Lifecycle.APIKey) {
		return fmt.Errorf("KNOWLEDGEBASE_LIFECYCLE_API_KEY is not an API key: it has spaces, control characters or more than 200 characters")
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
	// The file layer of an application setting obeys the same rules as the
	// database layer above it.
	for _, kv := range c.applicationValues() {
		if err := settings.ValidateStatic(kv.key, kv.value); err != nil {
			return fmt.Errorf("%s: %w", kv.key, err)
		}
	}
	return nil
}

type keyValue struct{ key, value string }

func (c Config) applicationValues() []keyValue {
	return []keyValue{
		{settings.BackupEnabled, strconv.FormatBool(c.Backup.Enabled)},
		{settings.BackupDir, c.Backup.Dir},
		{settings.BackupEvery, c.Backup.Every},
		{settings.BackupKeep, strconv.Itoa(c.Backup.Keep)},
		{settings.BackupOnStart, strconv.FormatBool(c.Backup.OnStart)},
		{settings.ChecksWorkers, strconv.Itoa(c.Checks.Workers)},
		{settings.ChecksTimeout, c.Checks.Timeout},
		{settings.ChecksChangeBudget, c.Checks.ChangeBudget},
	}
}

// SettingsBase is the layer under the database settings: each application
// setting's value from the defaults, the file or the environment.
func (c Config) SettingsBase() settings.Base {
	base := settings.Base{}
	for _, kv := range c.applicationValues() {
		base[kv.key] = settings.Layered{Value: kv.value, Source: c.Source(kv.key)}
	}
	return base
}

// ProcessItems lists the process settings the settings page and API show,
// with their sources. They are read-only and need a restart.
func (c Config) ProcessItems() []settings.Item {
	item := func(key, title, value, def string, kind settings.Kind, description string) settings.Item {
		return settings.Item{
			Key: key, Value: value, Default: def, Source: c.Source(key), Kind: kind,
			Group: "server", Title: title, Description: description,
		}
	}
	defaults := DefaultConfig()
	after := item("backup.after", "Post-backup command", c.Backup.After, "", settings.KindCommand,
		"Run with /bin/sh after each backup, with the backup path as $1. Configuration file only.")
	after.Group = "backups"
	checksDisabled := item("checks.disabled", "Policy checks disabled", strconv.FormatBool(c.Checks.Disabled),
		"false", settings.KindBool, "The slim image has no prosecheck: changes pass structural validation and record one skipped check.")
	checksDisabled.Group = "checks"
	aiEnabled := item("ai.enabled", "AI-assisted drafting", strconv.FormatBool(c.AI.Enabled), "false",
		settings.KindBool, "Optional OpenAI drafting; the credential is environment-only and is never displayed.")
	aiEnabled.Group = "assistance"
	aiModel := item("ai.model", "AI drafting model", c.AI.Model, "", settings.KindString,
		"OpenAI model selected by the operator. Requires a restart.")
	aiModel.Group = "assistance"
	lifecycleEnabled := item("lifecycle.enabled", "Lifecycle lookups", strconv.FormatBool(c.Lifecycle.Enabled), "false",
		settings.KindBool, "Ask eol.network for hardware end-of-sale and end-of-support dates, and cache the answers. It receives the product IDs and models people ask for.")
	lifecycleEnabled.Group = "lifecycle"
	lifecycleSoftware := item("lifecycle.software_enabled", "Software lifecycle lookups", strconv.FormatBool(c.Lifecycle.SoftwareEnabled), "false",
		settings.KindBool, "Download and cache the endoflife.date dataset for software lookups; no individual queries are sent to that source.")
	lifecycleSoftware.Group = "lifecycle"
	lifecycleUserAgent := item("lifecycle.user_agent", "Lifecycle user agent", c.Lifecycle.UserAgent, defaults.Lifecycle.UserAgent,
		settings.KindString, "How the server names itself to both lifecycle sources; eol.network asks for a project name and a contact.")
	lifecycleUserAgent.Group = "lifecycle"
	return []settings.Item{
		item("listen", "Listen address", c.Listen, defaults.Listen, settings.KindString, ""),
		item("base_url", "Base URL", c.BaseURL, "", settings.KindString, "The public URL used for links and cookies."),
		item("data_dir", "Data directory", c.DataDir, defaults.DataDir, settings.KindPath, ""),
		item("log.level", "Log level", c.Log.Level, defaults.Log.Level, settings.KindString, ""),
		item("log.format", "Log format", c.Log.Format, defaults.Log.Format, settings.KindString, ""),
		item("github.client_id", "GitHub OAuth client ID", c.GitHub.ClientID, "", settings.KindString, "GitHub login is available when the client ID and secret are configured."),
		item("limits.request_body", "Request body limit", strconv.FormatInt(int64(c.Limits.RequestBody), 10),
			strconv.FormatInt(int64(defaults.Limits.RequestBody), 10), settings.KindSize, "The largest API request, including an import upload."),
		after,
		checksDisabled,
		aiEnabled,
		aiModel,
		lifecycleEnabled,
		lifecycleSoftware,
		lifecycleUserAgent,
	}
}

// DBPath returns the SQLite database path under data_dir.
func (c Config) DBPath() string { return filepath.Join(c.DataDir, "knowledgebase.sqlite") }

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
