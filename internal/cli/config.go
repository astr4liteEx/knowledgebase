package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// Setting sources, lowest first.
const (
	SourceDefault = "default"
	SourceFile    = "file"
	SourceEnv     = "env"
	SourceFlag    = "flag"
)

// Setting is one effective value and where it came from.
type Setting struct {
	Key    string
	Value  string
	Source string
	// File and Line name the settings file that set it.
	File string
	Line int
}

type configKey struct {
	path string
	kind string
	env  string
	flag string
	def  func(dirs) string
	help string
}

// Setting kinds.
const (
	kindURL      = "url"
	kindPath     = "path"
	kindDuration = "duration"
	kindBool     = "bool"
	kindName     = "name"
)

// configKeys are knowledgebase's settings (.design/10-cli.md). Credentials themselves
// come from files or the environment, never from settings or argv.
var configKeys = []configKey{
	{path: "data.dir", kind: kindPath, env: "KNOWLEDGEBASE_DATA", flag: "data", help: "The local data directory for the solo database",
		def: func(d dirs) string { return d.data }},
	{path: "server.url", kind: kindURL, env: "KNOWLEDGEBASE_URL", flag: "server", help: "The knowledgebase-server URL"},
	{path: "server.token_file", kind: kindPath, env: "KNOWLEDGEBASE_TOKEN_FILE", flag: "token-file", help: "A file holding the token, mode 0600",
		def: func(d dirs) string { return filepath.Join(d.config, "token") }},
	{path: "server.cookie_file", kind: kindPath, env: "KNOWLEDGEBASE_COOKIE_FILE", flag: "cookie-file", help: "A file holding the Cookie header, mode 0600"},
	{path: "server.cookie_url", kind: kindURL, help: "The server URL the saved cookies are bound to"},
	{path: "server.cookie_managed", kind: kindBool, help: "Whether knowledgebase owns the saved cookie file",
		def: func(dirs) string { return "false" }},
	{path: "server.ca_file", kind: kindPath, help: "PEM certificates that sign the server's TLS certificate"},
	{path: "cache.path", kind: kindPath, env: "KNOWLEDGEBASE_CACHE", help: "The local cache database",
		def: func(d dirs) string { return filepath.Join(d.data, "cache.sqlite") }},
	{path: "defaults.emit", kind: kindName, help: "The record entry get and match emit",
		def: func(dirs) string { return "kb-entry" }},
	{path: "defaults.format", kind: kindName, help: "The format render uses when the type gives none"},
	{path: "network.timeout", kind: kindDuration, env: "KNOWLEDGEBASE_TIMEOUT", help: "How long one request may take",
		def: func(dirs) string { return "30s" }},
	{path: "network.retry_reads", kind: kindBool, help: "Retry a failed read once (writes are never retried)",
		def: func(dirs) string { return "false" }},
}

func keyFor(path string) (configKey, bool) {
	for _, k := range configKeys {
		if k.path == path {
			return k, true
		}
	}
	return configKey{}, false
}

// dirs are the XDG directories knowledgebase uses.
type dirs struct {
	home   string
	config string
	data   string
}

func xdgDirs(getenv func(string) string) dirs {
	home := getenv("HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	configHome := getenv("XDG_CONFIG_HOME")
	if configHome == "" || !filepath.IsAbs(configHome) {
		configHome = filepath.Join(home, ".config")
	}
	dataHome := getenv("XDG_DATA_HOME")
	if dataHome == "" || !filepath.IsAbs(dataHome) {
		dataHome = filepath.Join(home, ".local", "share")
	}
	return dirs{home: home, config: filepath.Join(configHome, "knowledgebase"), data: filepath.Join(dataHome, "knowledgebase")}
}

// Config is knowledgebase's effective settings: built-in defaults, then the user's
// file ($KNOWLEDGEBASE_CONFIG or $XDG_CONFIG_HOME/knowledgebase/config.yaml), then --config, then
// the environment, then the flags. A later layer replaces a value.
type Config struct {
	settings map[string]Setting
	extras   []Setting
	dirs     dirs
	// UserFile is the user's settings file; it need not exist.
	UserFile string
	// Overlay is the --config file, if one was given.
	Overlay    string
	getenv     func(string) string
	tokenFlag  bool
	cookieFlag bool
}

// LoadConfig reads the settings. overlay is --config; flags holds the
// global setting overrides when given.
func LoadConfig(getenv func(string) string, overlay string, flags map[string]string) (*Config, error) {
	d := xdgDirs(getenv)
	c := &Config{settings: map[string]Setting{}, dirs: d, getenv: getenv}
	for _, k := range configKeys {
		value := ""
		if k.def != nil {
			value = k.def(d)
		}
		c.settings[k.path] = Setting{Key: k.path, Value: value, Source: SourceDefault}
	}
	c.UserFile = getenv("KNOWLEDGEBASE_CONFIG")
	if c.UserFile == "" {
		c.UserFile = filepath.Join(d.config, "config.yaml")
	} else {
		c.UserFile = c.expand(c.UserFile)
	}
	if err := c.layerFile(c.UserFile, false); err != nil {
		return nil, err
	}
	if overlay != "" {
		c.Overlay = c.expand(overlay)
		if err := c.layerFile(c.Overlay, true); err != nil {
			return nil, err
		}
	}
	for _, k := range configKeys {
		if k.env == "" {
			continue
		}
		if value := getenv(k.env); value != "" {
			if err := c.set(k, value, Setting{Source: SourceEnv, File: k.env}); err != nil {
				return nil, err
			}
		}
	}
	for _, k := range configKeys {
		if value, ok := flags[k.flag]; ok && k.flag != "" {
			if err := c.set(k, value, Setting{Source: SourceFlag, File: "--" + k.flag}); err != nil {
				return nil, err
			}
			if k.flag == "token-file" {
				c.tokenFlag = true
			}
			if k.flag == "cookie-file" {
				c.cookieFlag = true
			}
		}
	}
	return c, nil
}

func (c *Config) set(k configKey, value string, from Setting) error {
	normal, err := c.validate(k, value)
	if err != nil {
		where := from.File
		if from.Line > 0 {
			where = fmt.Sprintf("%s:%d", from.File, from.Line)
		}
		return fmt.Errorf("%s: %s: %w", where, k.path, err)
	}
	from.Key, from.Value = k.path, normal
	c.settings[k.path] = from
	return nil
}

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)

// validate checks and normalises one value of a setting.
func (c *Config) validate(k configKey, value string) (string, error) {
	value = strings.TrimSpace(value)
	switch k.kind {
	case kindURL:
		return normalizeServerURL(value)
	case kindPath:
		if value == "" {
			return "", nil
		}
		return c.expand(value), nil
	case kindDuration:
		d, err := time.ParseDuration(value)
		if err != nil || d < time.Second || d > time.Hour {
			return "", fmt.Errorf("%q is not a duration from 1s to 1h, such as 30s", value)
		}
		return value, nil
	case kindBool:
		b, err := strconv.ParseBool(value)
		if err != nil {
			return "", fmt.Errorf("%q is not true or false", value)
		}
		return strconv.FormatBool(b), nil
	case kindName:
		if value != "" && !nameRE.MatchString(value) {
			return "", fmt.Errorf("%q is not a lower-case name", value)
		}
		return value, nil
	}
	return value, nil
}

// normalizeServerURL accepts an absolute http or https URL with a host and
// an optional path prefix, and drops a trailing slash.
func normalizeServerURL(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%q is not an http or https URL such as https://kb.example.test", value)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// expand replaces a leading ~ with the home directory.
func (c *Config) expand(path string) string {
	if path == "~" {
		return c.dirs.home
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(c.dirs.home, path[2:])
	}
	return path
}

// layerFile lays one YAML settings file over the values so far. A missing
// user file is fine; a missing --config file is an error.
func (c *Config) layerFile(path string, required bool) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && !required {
		return nil
	}
	if err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	values, extras, err := parseSettingsFile(path, data)
	if err != nil {
		return err
	}
	for _, s := range values {
		k, _ := keyFor(s.Key)
		if err := c.set(k, s.Value, Setting{Source: SourceFile, File: path, Line: s.Line}); err != nil {
			return err
		}
	}
	for _, s := range extras {
		c.replaceExtra(s)
	}
	return nil
}

func (c *Config) replaceExtra(s Setting) {
	for i := range c.extras {
		if c.extras[i].Key == s.Key {
			c.extras[i] = s
			return
		}
	}
	c.extras = append(c.extras, s)
}

// parseSettingsFile reads a settings file's known values and its x-* keys.
// Any other key is an error naming the file, the line and the key; x- keys
// are kept for others at any level (cli-tools §7).
func parseSettingsFile(path string, data []byte) ([]Setting, []Setting, error) {
	root, err := settingsRoot(path, data)
	if err != nil || root == nil {
		return nil, nil, err
	}
	var values, extras []Setting
	for i := 0; i+1 < len(root.Content); i += 2 {
		section, value := root.Content[i], root.Content[i+1]
		if strings.HasPrefix(section.Value, "x-") {
			extras = append(extras, extraSetting(path, section.Value, value))
			continue
		}
		if value.Kind != yaml.MappingNode {
			if prefixKnown(section.Value) {
				return nil, nil, fmt.Errorf("%s:%d: %s must be a mapping of settings", path, section.Line, section.Value)
			}
			return nil, nil, fmt.Errorf("%s:%d: unknown key %q", path, section.Line, section.Value)
		}
		if !prefixKnown(section.Value) {
			return nil, nil, fmt.Errorf("%s:%d: unknown key %q", path, section.Line, section.Value)
		}
		for j := 0; j+1 < len(value.Content); j += 2 {
			key, v := value.Content[j], value.Content[j+1]
			full := section.Value + "." + key.Value
			if strings.HasPrefix(key.Value, "x-") {
				extras = append(extras, extraSetting(path, full, v))
				continue
			}
			if _, ok := keyFor(full); !ok {
				return nil, nil, fmt.Errorf("%s:%d: unknown key %q", path, key.Line, full)
			}
			if v.Kind != yaml.ScalarNode {
				return nil, nil, fmt.Errorf("%s:%d: %s must be a single value", path, key.Line, full)
			}
			values = append(values, Setting{Key: full, Value: v.Value, File: path, Line: key.Line})
		}
	}
	return values, extras, nil
}

// settingsRoot decodes a settings file to its top mapping, or nil for an
// empty file.
func settingsRoot(path string, data []byte) (*yaml.Node, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: more than one YAML document", path)
	}
	if len(doc.Content) == 0 {
		return nil, nil
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("%s:%d: settings must be a mapping", path, root.Line)
	}
	return root, nil
}

func prefixKnown(section string) bool {
	for _, k := range configKeys {
		if strings.HasPrefix(k.path, section+".") {
			return true
		}
	}
	return false
}

// extraSetting keeps an x- value: a scalar as it is, anything else as JSON.
func extraSetting(path, key string, node *yaml.Node) Setting {
	value := node.Value
	if node.Kind != yaml.ScalarNode {
		var v any
		if node.Decode(&v) == nil {
			if data, err := json.Marshal(jsonable(v)); err == nil {
				value = string(data)
			}
		}
	}
	return Setting{Key: key, Value: value, Source: SourceFile, File: path, Line: node.Line}
}

// jsonable turns YAML's map[string]any and map[any]any into JSON-ready
// values.
func jsonable(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[k] = jsonable(item)
		}
		return out
	case map[any]any:
		out := make(map[string]any, len(v))
		for k, item := range v {
			out[fmt.Sprint(k)] = jsonable(item)
		}
		return out
	case []any:
		for i := range v {
			v[i] = jsonable(v[i])
		}
	}
	return v
}

// Get is one setting's effective value.
func (c *Config) Get(key string) string { return c.settings[key].Value }

// Setting is one setting with its source.
func (c *Config) Setting(key string) (Setting, bool) {
	s, ok := c.settings[key]
	return s, ok
}

// All lists the known settings in table order, then the x- keys the files
// set.
func (c *Config) All() []Setting {
	out := make([]Setting, 0, len(configKeys)+len(c.extras))
	for _, k := range configKeys {
		out = append(out, c.settings[k.path])
	}
	return append(out, c.extras...)
}

// Timeout is network.timeout.
func (c *Config) Timeout() time.Duration {
	d, err := time.ParseDuration(c.Get("network.timeout"))
	if err != nil || d <= 0 {
		return 30 * time.Second
	}
	return d
}

// ErrNoServer means no server URL is configured.
var ErrNoServer = errors.New("no server: run knowledgebase server login --url <url>, set KNOWLEDGEBASE_URL or pass --server")

// ErrNoToken means no token is configured.
var ErrNoToken = errors.New("no token: run knowledgebase server login, set KNOWLEDGEBASE_TOKEN or pass --token-file")

// ServerURL is server.url, or ErrNoServer.
func (c *Config) ServerURL() (string, error) {
	if u := c.Get("server.url"); u != "" {
		return u, nil
	}
	return "", ErrNoServer
}

// Token finds the token: --token-file, else KNOWLEDGEBASE_TOKEN, else the token file
// from KNOWLEDGEBASE_TOKEN_FILE, the settings or the default location. A token file
// readable by group or others is refused. The token is never part of an
// error message.
func (c *Config) Token() (string, error) {
	if !c.tokenFlag {
		if t := strings.TrimSpace(c.getenv("KNOWLEDGEBASE_TOKEN")); t != "" {
			return t, nil
		}
	}
	s := c.settings["server.token_file"]
	if s.Value == "" {
		return "", ErrNoToken
	}
	t, err := readTokenFile(s.Value)
	if errors.Is(err, os.ErrNotExist) && s.Source == SourceDefault {
		return "", ErrNoToken
	}
	return t, err
}

// maxTokenFile caps a token file; a token is short.
const maxTokenFile = 4096

func readTokenFile(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("token file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("token file %s is not a regular file", path)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return "", fmt.Errorf("token file %s is readable by others (mode %04o); run chmod 600 %s", path, perm, path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("token file: %w", err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxTokenFile+1))
	if err != nil {
		return "", fmt.Errorf("token file: %w", err)
	}
	if len(data) > maxTokenFile {
		return "", fmt.Errorf("token file %s is larger than a token", path)
	}
	t := strings.TrimSpace(string(data))
	if t == "" || strings.ContainsAny(t, " \t\n") {
		return "", fmt.Errorf("token file %s does not hold one token", path)
	}
	return t, nil
}

// TokenPreview is what a message may show of a token: its first characters
// and its length (cli-tools §4).
func TokenPreview(token string) string {
	runes := []rune(token)
	head := len(runes)
	if head > 6 {
		head = 6
	}
	return fmt.Sprintf("%s…(%d chars)", string(runes[:head]), len(runes))
}
