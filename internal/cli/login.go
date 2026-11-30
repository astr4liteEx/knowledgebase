package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/astr4liteEx/kb/internal/api"
	"github.com/astr4liteEx/kb/internal/cache"
	"github.com/astr4liteEx/kb/internal/client"
	"github.com/astr4liteEx/kb/internal/domain"
)

func serverLoginCommand() *Command {
	return &Command{
		Name:    "server login",
		Summary: "Log in to a kb-server and remember it",
		Usage:   "server login [--url <url>] [--token-file <file>]",
		Output:  "records",
		Flags: []Flag{
			{Name: "url", Value: "<url>", Help: "The server, such as https://kb.example.test; the configured one by default"},
		},
		Notes: "Asks for the token on the terminal without showing it, or reads it from --token-file (mode 0600). " +
			"It checks the server's API and record versions and the token, and only then writes: server.url to the " +
			"settings file, and the token to the token file (server.token_file, ~/.config/kb/token by default) with " +
			"mode 0600, or, with --token-file, that file's path as server.token_file. The token never goes on the " +
			"command line or into the settings. Prints the server's kb-server-info record with who you are.",
		Run: runServerLogin,
	}
}

func runServerLogin(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("login takes no arguments; give the server with --url")
	}
	if c.Offline {
		return c.Fail(errors.New("server login needs the server, so it cannot run with --offline"))
	}
	cfg, err := c.Config()
	if err != nil {
		return c.Fail(err)
	}
	serverURL := cfg.Get("server.url")
	if c.Flags.Has("url") {
		if serverURL, err = normalizeServerURL(c.Flags.String("url")); err != nil {
			return c.Usage("--url: %v", err)
		}
	}
	if serverURL == "" {
		return c.Usage("give the server with --url <url>")
	}
	token, tokenFile := "", ""
	switch {
	case c.Flags.Has("token-file"):
		tokenFile = cfg.Get("server.token_file")
		if abs, err := filepath.Abs(tokenFile); err == nil {
			tokenFile = abs
		}
		if token, err = readTokenFile(tokenFile); err != nil {
			return c.Fail(err)
		}
	case c.Env.StdinTTY && c.Env.ReadSecret != nil:
		token, err = c.Env.ReadSecret("token: ")
		if err != nil {
			return c.Fail(fmt.Errorf("read the token: %w", err))
		}
		token = strings.TrimSpace(token)
	default:
		return c.Usage("no terminal to ask for the token on: pass --token-file <file> (mode 0600)")
	}
	if token == "" || strings.ContainsAny(token, " \t") {
		c.Diag.Errorf("no token given")
		return ExitProblems
	}
	cl, err := client.New(client.Options{
		URL: serverURL, Token: token, Timeout: cfg.Timeout(), CAFile: cfg.Get("server.ca_file"),
		RetryReads: cfg.Get("network.retry_reads") == "true",
	})
	if err != nil {
		return c.Fail(err)
	}
	info, err := cl.Info(c.Ctx)
	if err != nil {
		return c.Report(err)
	}
	me, err := cl.Me(c.Ctx)
	if err != nil {
		return c.Report(err)
	}
	// Checked; now remember it.
	if tokenFile == "" {
		// The file kb reads the token from when nothing overrides it.
		base, err := LoadConfig(c.Env.getenv, c.Flags.String("config"), nil)
		if err != nil {
			return c.Fail(err)
		}
		if tokenFile = base.Get("server.token_file"); tokenFile == "" {
			return c.Fail(errors.New("server.token_file is empty: set it, or pass --token-file"))
		}
		if err := writeTokenFile(tokenFile, token); err != nil {
			return c.Fail(err)
		}
	}
	_, target, err := c.settingsTarget()
	if err != nil {
		return c.Fail(err)
	}
	if err := editSettings(target, func(root *yaml.Node) error {
		if err := setPath(root, []string{"server", "url"}, scalar(serverURL)); err != nil {
			return err
		}
		if c.Flags.Has("token-file") {
			return setPath(root, []string{"server", "token_file"}, scalar(tokenFile))
		}
		return nil
	}); err != nil {
		return c.Fail(err)
	}
	if v := c.Env.getenv("KB_URL"); v != "" && v != serverURL {
		c.Diag.Warnf("KB_URL is set and wins over the settings file: unset it to use %s", serverURL)
	}
	if c.Env.getenv("KB_TOKEN") != "" {
		c.Diag.Warnf("KB_TOKEN is set and wins over the token file: unset it to use the token just checked")
	}
	if ch, err := cache.OpenReadOnly(cfg.Get("cache.path"), defaultCacheWait); err == nil {
		if err := ch.CheckServer(c.Ctx, serverURL); err != nil {
			c.Diag.Warnf("%v", err)
		}
		ch.Close()
	}
	info.ServerURL = serverURL
	info.Auth = &domain.ServerAuth{Name: me.Name, Role: me.Role, Scopes: me.Scopes}
	c.printServerInfo(info)
	return ExitOK
}

func scalar(value string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
}

// writeTokenFile writes a token where kb reads it: mode 0600 from the
// start, in a 0700 directory, replacing the old one in one rename.
func writeTokenFile(path, token string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("token file: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("token file: %w", err)
	}
	_, werr := tmp.WriteString(token + "\n")
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("token file: %w", werr)
	}
	return nil
}

func (c *Context) printServerInfo(info *domain.ServerInfo) {
	st := c.Out.Style()
	c.Out.Detail(func(m map[string]any) string { return ServerInfoDetail(st, m) })
	_ = c.Out.Record(info)
}

func serverInfoCommand() *Command {
	return &Command{
		Name:    "server info",
		Summary: "Show the server, its versions and who you are logged in as",
		Usage:   "server info",
		Output:  "records",
		Roles:   []string{"source"},
		Notes: "Prints the server's kb-server-info record, with the URL kb uses, the token's name, role and scopes, " +
			"and how many entries, types and key definitions it can read. Without a token it shows the server alone.",
		Run: runServerInfo,
	}
}

func runServerInfo(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("info takes no arguments")
	}
	if c.Offline {
		return c.Fail(errors.New("server info asks the server, so it cannot run with --offline"))
	}
	cfg, err := c.Config()
	if err != nil {
		return c.Fail(err)
	}
	authed := true
	if _, err := cfg.Token(); errors.Is(err, ErrNoToken) {
		authed = false
	} else if err != nil {
		return c.Fail(err)
	}
	cl, err := c.Client(authed)
	if err != nil {
		return c.Fail(err)
	}
	info, err := cl.Info(c.Ctx)
	if err != nil {
		return c.Report(err)
	}
	info.ServerURL = cl.BaseURL()
	code := ExitOK
	if !authed {
		c.Diag.Notef("not logged in: run kb server login")
	} else if me, err := cl.Me(c.Ctx); err != nil {
		code = c.Report(err)
	} else {
		info.Auth = &domain.ServerAuth{Name: me.Name, Role: me.Role, Scopes: me.Scopes}
		if counts, err := serverCounts(c, cl); err != nil {
			c.Diag.Warnf("cannot count what %s holds: %v", info.ServerURL, err)
		} else {
			info.Counts = counts
		}
	}
	c.printServerInfo(info)
	return code
}

// serverCounts are the published entries, types and key definitions the
// token can read.
func serverCounts(c *Context, cl *client.Client) (*domain.ServerCounts, error) {
	var entries api.EntriesResponse
	if err := cl.Get(c.Ctx, "/entries", map[string][]string{"limit": {"1"}}, &entries); err != nil {
		return nil, err
	}
	var types api.TypesResponse
	if err := cl.Get(c.Ctx, "/types", nil, &types); err != nil {
		return nil, err
	}
	var keys api.KeysResponse
	if err := cl.Get(c.Ctx, "/keys", nil, &keys); err != nil {
		return nil, err
	}
	return &domain.ServerCounts{Entries: entries.Total, Types: len(types.Types), Keys: len(keys.Keys)}, nil
}

func serverLogoutCommand() *Command {
	return &Command{
		Name:    "server logout",
		Summary: "Forget the token",
		Usage:   "server logout [--yes]",
		Flags: []Flag{
			{Name: "yes", Help: "Log out without asking"},
		},
		Notes: "Asks first on a terminal; elsewhere it needs --yes. Deletes the token file kb login writes " +
			"(~/.config/kb/token by default) and removes server.token_file from the settings file. A token file of " +
			"your own that the settings named is left in place, and kb says so; so is KB_TOKEN. The server URL and " +
			"the cache stay.",
		Run: runServerLogout,
	}
}

func runServerLogout(c *Context) int {
	if len(c.Args) > 0 {
		return c.Usage("logout takes no arguments")
	}
	_, target, err := c.settingsTarget()
	if err != nil {
		return c.Fail(err)
	}
	cfg, err := c.Config()
	if err != nil {
		return c.Fail(err)
	}
	own := filepath.Join(cfg.dirs.config, "token")
	_, ownErr := os.Stat(own)
	hasOwn := ownErr == nil
	inFile := fileSets(target, "server.token_file")
	if !hasOwn && !inFile {
		c.Diag.Notef("not logged in: there is no token file at %s and the settings name none", own)
		return c.logoutNotes(cfg, own)
	}
	server := cfg.Get("server.url")
	if server == "" {
		server = "the server"
	}
	if !c.Flags.Bool("yes") {
		ok, asked := c.confirm("log out of " + server + "?")
		if !asked {
			return c.Usage("pass --yes to log out without a terminal")
		}
		if !ok {
			c.Diag.Errorf("still logged in")
			return ExitProblems
		}
	}
	var removed []string
	if hasOwn {
		if err := os.Remove(own); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return c.Fail(fmt.Errorf("token file: %w", err))
		}
		removed = append(removed, own)
	}
	if inFile {
		if err := editSettings(target, func(root *yaml.Node) error {
			deletePath(root, []string{"server", "token_file"})
			return nil
		}); err != nil {
			return c.Fail(err)
		}
		removed = append(removed, "server.token_file from "+target)
	}
	c.Diag.Notef("logged out of %s: removed %s", server, strings.Join(removed, " and "))
	return c.logoutNotes(cfg, own)
}

// logoutNotes says what still gives kb a token after logout.
func (c *Context) logoutNotes(cfg *Config, own string) int {
	if path := cfg.Get("server.token_file"); path != "" && path != own {
		if _, err := os.Stat(path); err == nil {
			c.Diag.Notef("%s still holds a token; delete it if you no longer need it", path)
		}
	}
	if c.Env.getenv("KB_TOKEN") != "" {
		c.Diag.Notef("KB_TOKEN still holds a token in this environment")
	}
	return ExitOK
}

// fileSets reports whether a settings file sets key itself, whatever the
// environment lays over it.
func fileSets(path, key string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	values, _, err := parseSettingsFile(path, data)
	if err != nil {
		return false
	}
	for _, s := range values {
		if s.Key == key {
			return true
		}
	}
	return false
}
