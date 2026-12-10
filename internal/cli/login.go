package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/cache"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func serverLoginCommand() *Command {
	return &Command{
		Name:    "server login",
		Summary: "Log in to a knowledgebase-server and remember it",
		Usage:   "server login [--url <url>] [--token-file <file>] [--cookie | --cookie-file <file>]",
		Output:  "records",
		Flags: []Flag{
			{Name: "url", Value: "<url>", Help: "The server, such as https://kb.example.test; the configured one by default"},
			{Name: "cookie", Help: "Prompt without echo for proxy cookies and save them in a private file"},
		},
		Notes: "Asks for the token on the terminal without showing it, or reads it from --token-file (mode 0600). " +
			"It checks the server's API and record versions and the token, and only then writes: server.url to the " +
			"settings file, and the token to the token file (server.token_file, ~/.config/knowledgebase/token by default) with " +
			"mode 0600, or, with --token-file, that file's path as server.token_file. The token never goes on the " +
			"command line or into the settings.\n\n" +
			"For a proxy such as Pangolin, --cookie asks for Cookie header pairs without echo and saves them in " +
			"a private file under ~/.config/knowledgebase. Alternatively --cookie-file reads a private file containing " +
			"one Cookie header and remembers its path without copying it. These cookies are sent with the token " +
			"on every request, including login and live streams. Saved cookies are bound to this server URL. " +
			"Never put their values in command arguments. Prints the server's kb-server-info record with who you are.",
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
	if c.Flags.Bool("cookie") && c.Flags.Has("cookie-file") {
		return c.Usage("--cookie and --cookie-file cannot be combined")
	}
	if c.Flags.Bool("cookie") && (!c.Env.StdinTTY || c.Env.ReadSecret == nil) {
		return c.Usage("--cookie needs a terminal; pass --cookie-file <file> instead")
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
	cookieFile := ""
	var cookies string
	switch {
	case c.Flags.Bool("cookie"):
		cookies, err = c.Env.ReadSecret("cookies (name=value; ...): ")
		if err != nil {
			return c.Fail(fmt.Errorf("read cookies: %w", err))
		}
		cookies, err = client.ValidateCookieHeader(cookies)
		if err != nil {
			c.Diag.Errorf("%v", err)
			return ExitProblems
		}
		if cookies == "" {
			c.Diag.Errorf("no cookies given")
			return ExitProblems
		}
		_, target, err := c.settingsTarget()
		if err != nil {
			return c.Fail(err)
		}
		cookieFile = managedCookiePath(cfg.dirs.config, target, serverURL)
	case c.Flags.Has("cookie-file"):
		cookieFile = cfg.Get("server.cookie_file")
		if abs, err := filepath.Abs(cookieFile); err == nil {
			cookieFile = abs
		}
		cookies, err = readCookieFile(cookieFile)
	default:
		cookies, err = cfg.Cookies(serverURL)
		cookieFile = cfg.Get("server.cookie_file")
	}
	if err != nil {
		return c.Fail(err)
	}
	cl, err := client.New(client.Options{
		URL: serverURL, Token: token, Cookie: cookies, Timeout: cfg.Timeout(), CAFile: cfg.Get("server.ca_file"),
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
		// The file knowledgebase reads the token from when nothing overrides it.
		base, err := LoadConfig(c.Env.getenv, c.Flags.String("config"), nil)
		if err != nil {
			return c.Fail(err)
		}
		if tokenFile = base.Get("server.token_file"); tokenFile == "" {
			return c.Fail(errors.New("server.token_file is empty: set it, or pass --token-file"))
		}
	}
	if cookieFile != "" && sameSecretFile(tokenFile, cookieFile) {
		return c.Fail(errors.New("token and cookie files must be different"))
	}
	if c.Flags.Bool("cookie") {
		if info, err := os.Lstat(cookieFile); err == nil && !info.Mode().IsRegular() {
			return c.Fail(errors.New("the managed cookie file is not a regular file"))
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return c.Fail(fmt.Errorf("cookie file: %w", err))
		}
	}
	if !c.Flags.Has("token-file") {
		if err := writeTokenFile(tokenFile, token); err != nil {
			return c.Fail(err)
		}
	}
	if c.Flags.Bool("cookie") {
		if err := writeSecretFile(cookieFile, cookies, "cookie"); err != nil {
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
			if err := setPath(root, []string{"server", "token_file"}, scalar(tokenFile)); err != nil {
				return err
			}
		}
		if c.Flags.Bool("cookie") || c.Flags.Has("cookie-file") {
			if err := setPath(root, []string{"server", "cookie_file"}, scalar(cookieFile)); err != nil {
				return err
			}
			if err := setPath(root, []string{"server", "cookie_url"}, scalar(serverURL)); err != nil {
				return err
			}
			if c.Flags.Bool("cookie") {
				return setPath(root, []string{"server", "cookie_managed"}, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
			}
			deletePath(root, []string{"server", "cookie_managed"})
		}
		return nil
	}); err != nil {
		return c.Fail(err)
	}
	if v := c.Env.getenv("KNOWLEDGEBASE_URL"); v != "" && v != serverURL {
		c.Diag.Warnf("KNOWLEDGEBASE_URL is set and wins over the settings file: unset it to use %s", serverURL)
	}
	if c.Env.getenv("KNOWLEDGEBASE_TOKEN") != "" {
		c.Diag.Warnf("KNOWLEDGEBASE_TOKEN is set and wins over the token file: unset it to use the token just checked")
	}
	if c.Flags.Bool("cookie") || c.Flags.Has("cookie-file") {
		if c.Env.getenv("KNOWLEDGEBASE_COOKIE") != "" {
			c.Diag.Warnf("KNOWLEDGEBASE_COOKIE is set and wins over the saved cookie file: unset it to use the cookies just checked")
		} else if c.Env.getenv("KNOWLEDGEBASE_COOKIE_FILE") != "" {
			c.Diag.Warnf("KNOWLEDGEBASE_COOKIE_FILE is set and wins over the saved cookie file: unset it to use the cookies just checked")
		}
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

// writeTokenFile writes a token where knowledgebase reads it: mode 0600 from the
// start, in a 0700 directory, replacing the old one in one rename.
func writeTokenFile(path, token string) error {
	return writeSecretFile(path, token, "token")
}

func writeSecretFile(path, value, kind string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("%s file: %w", kind, err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("%s file: %w", kind, err)
	}
	_, werr := tmp.WriteString(value + "\n")
	if cerr := tmp.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("%s file: %w", kind, werr)
	}
	return nil
}

// sameSecretFile also catches two paths or symlinks naming the same file.
func sameSecretFile(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA == nil && errB == nil && absA == absB {
		return true
	}
	infoA, errA := os.Stat(a)
	infoB, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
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
		Notes: "Prints the server's kb-server-info record, with the URL knowledgebase uses, the token's name, role and scopes, " +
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
		c.Diag.Notef("not logged in: run knowledgebase server login")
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
		Summary: "Forget the token and any saved proxy cookies",
		Usage:   "server logout [--yes]",
		Flags: []Flag{
			{Name: "yes", Help: "Log out without asking"},
		},
		Notes: "Asks first on a terminal; elsewhere it needs --yes. Deletes the token and cookie files knowledgebase login " +
			"writes in ~/.config/knowledgebase and removes their settings. Files of your own named in settings are left in " +
			"place, and knowledgebase says so; environment credentials stay too. The server URL and cache stay.",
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
	ownCookies, err := savedManagedCookie(cfg, target)
	if err != nil {
		return c.Fail(err)
	}
	hasOwnCookies := false
	if ownCookies != "" {
		cookieInfo, cookieErr := os.Lstat(ownCookies)
		hasOwnCookies = cookieErr == nil
		if cookieErr != nil && !errors.Is(cookieErr, fs.ErrNotExist) {
			return c.Fail(fmt.Errorf("cookie file: %w", cookieErr))
		}
		if hasOwnCookies && !cookieInfo.Mode().IsRegular() {
			return c.Fail(errors.New("the managed cookie file is not a regular file"))
		}
	}
	cookieInFile := fileSets(target, "server.cookie_file") || fileSets(target, "server.cookie_url") ||
		fileSets(target, "server.cookie_managed")
	if !hasOwn && !inFile && !hasOwnCookies && !cookieInFile {
		c.Diag.Notef("not logged in: there is no token file at %s and the settings name none", own)
		return c.logoutNotes(cfg, own, ownCookies)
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
	if hasOwnCookies {
		if err := os.Remove(ownCookies); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return c.Fail(fmt.Errorf("cookie file: %w", err))
		}
		removed = append(removed, ownCookies)
	}
	if inFile || cookieInFile {
		if err := editSettings(target, func(root *yaml.Node) error {
			if inFile {
				deletePath(root, []string{"server", "token_file"})
			}
			if cookieInFile {
				deletePath(root, []string{"server", "cookie_file"})
				deletePath(root, []string{"server", "cookie_url"})
				deletePath(root, []string{"server", "cookie_managed"})
			}
			return nil
		}); err != nil {
			return c.Fail(err)
		}
		if inFile {
			removed = append(removed, "server.token_file from "+target)
		}
		if cookieInFile {
			removed = append(removed, "cookie settings from "+target)
		}
	}
	c.Diag.Notef("logged out of %s: removed %s", server, strings.Join(removed, " and "))
	return c.logoutNotes(cfg, own, ownCookies)
}

// logoutNotes says what still supplies credentials after logout.
func (c *Context) logoutNotes(cfg *Config, own, ownCookies string) int {
	if path := cfg.Get("server.token_file"); path != "" && path != own {
		if _, err := os.Stat(path); err == nil {
			c.Diag.Notef("%s still holds a token; delete it if you no longer need it", path)
		}
	}
	if c.Env.getenv("KNOWLEDGEBASE_TOKEN") != "" {
		c.Diag.Notef("KNOWLEDGEBASE_TOKEN still holds a token in this environment")
	}
	if path := cfg.Get("server.cookie_file"); path != "" && path != ownCookies {
		if _, err := os.Stat(path); err == nil {
			c.Diag.Notef("%s still holds cookies; delete it if you no longer need it", path)
		}
	}
	if c.Env.getenv("KNOWLEDGEBASE_COOKIE") != "" {
		c.Diag.Notef("KNOWLEDGEBASE_COOKIE still holds cookies in this environment")
	}
	if c.Env.getenv("KNOWLEDGEBASE_COOKIE_FILE") != "" {
		c.Diag.Notef("KNOWLEDGEBASE_COOKIE_FILE still names a cookie file in this environment")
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
