package cli

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/client"
)

func testCookie() string {
	return "proxy_session=" + strings.Repeat("p", 32) + "; access=" + strings.Repeat("a", 24)
}

// protectWithCookie stands in for a proxy in front of every knowledgebase-server route,
// including the public /info endpoint.
func protectWithCookie(k *kbServer, header string) *atomic.Int32 {
	var denied atomic.Int32
	k.failWith(func(r *http.Request) bool {
		if r.Header.Get("Cookie") != header {
			denied.Add(1)
			return true
		}
		return false
	})
	return &denied
}

func assertNoCookie(t *testing.T, value string, r result) {
	t.Helper()
	if strings.Contains(r.stdout+r.stderr, value) {
		t.Fatalf("a cookie appeared in command output")
	}
	cookies, err := http.ParseCookie(value)
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range cookies {
		if cookie.Value != "" && strings.Contains(r.stdout+r.stderr, cookie.Value) {
			t.Fatal("a cookie value appeared in command output")
		}
	}
}

func TestServerLoginPromptsForProxyCookies(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	header := testCookie()
	denied := protectWithCookie(k, header)
	te := newTestEnv(t)
	te.env.StdinTTY = true
	var prompts []string
	te.env.ReadSecret = func(prompt string) (string, error) {
		prompts = append(prompts, prompt)
		switch prompt {
		case "token: ":
			return k.client, nil
		case "cookies (name=value; ...): ":
			return "Cookie: " + header, nil
		default:
			t.Fatalf("unexpected secret prompt: %s", prompt)
			return "", nil
		}
	}
	r := mustRun(t, te, ExitOK, "server", "login", "--url", k.url, "--cookie")
	assertNoCookie(t, header, r)
	if len(prompts) != 2 || denied.Load() != 0 {
		t.Fatalf("login prompts = %v; proxy denied %d requests", prompts, denied.Load())
	}
	settingsPath := filepath.Join(te.configDir(), "config.yaml")
	cookieFile := managedCookiePath(te.configDir(), settingsPath, k.url)
	data, err := os.ReadFile(cookieFile)
	if err != nil || strings.TrimSpace(string(data)) != header {
		t.Fatalf("saved cookie file: %v", err)
	}
	if info, err := os.Stat(cookieFile); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("cookie file mode: %v, %v", info, err)
	}
	settings, err := os.ReadFile(settingsPath)
	if err != nil || strings.Contains(string(settings), header) ||
		!strings.Contains(string(settings), "cookie_file: "+cookieFile) ||
		!strings.Contains(string(settings), "cookie_url: "+k.url) ||
		!strings.Contains(string(settings), "cookie_managed: true") {
		t.Fatalf("login did not persist only the cookie path and binding: %v", err)
	}
	for _, args := range [][]string{{"entry", "get"}, {"sync"}, {"server", "info"}, {"status"}, {"config", "get"}} {
		r := mustRun(t, te, ExitOK, args...)
		assertNoCookie(t, header, r)
	}
	r = mustRun(t, te, ExitOK, "entry", "add", "--type", "note", "--title", "Proxy example", "--field", "body=Example.")
	if recs := records(t, r.stdout); len(recs) != 1 || recs[0]["kind"] != "kb-change" {
		t.Fatalf("proposal did not pass through the proxy: %s", r.stdout)
	}
	assertNoCookie(t, header, r)
	// A later login reuses saved cookies without asking for them again.
	prompts = nil
	tokenFile := filepath.Join(te.configDir(), "token")
	r = mustRun(t, te, ExitOK, "server", "login", "--token-file", tokenFile)
	if len(prompts) != 0 || denied.Load() != 0 {
		t.Fatalf("saved cookies were not reused: prompts %v; denied %d", prompts, denied.Load())
	}
	assertNoCookie(t, header, r)

	// Offline reads never need a cookie file or contact the proxy.
	if err := os.Rename(cookieFile, cookieFile+".held"); err != nil {
		t.Fatal(err)
	}
	r = mustRun(t, te, ExitOK, "--offline", "entry", "get")
	assertNoCookie(t, header, r)
	if err := os.Rename(cookieFile+".held", cookieFile); err != nil {
		t.Fatal(err)
	}

	r = mustRun(t, te, ExitOK, "server", "logout", "--yes")
	assertNoCookie(t, header, r)
	if _, err := os.Stat(cookieFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("logout left the managed cookie file: %v", err)
	}
	settings, err = os.ReadFile(settingsPath)
	if err != nil || strings.Contains(string(settings), "cookie_file") || strings.Contains(string(settings), "cookie_url") ||
		strings.Contains(string(settings), "cookie_managed") {
		t.Fatalf("logout left cookie settings: %s, %v", settings, err)
	}
}

func TestServerLoginCookieFileAndFailedLogin(t *testing.T) {
	k := newKBServer(t)
	header := testCookie()
	protectWithCookie(k, header)
	te := k.clientEnv(t)
	tokenFile := filepath.Join(te.configDir(), "token")
	cookieFile := te.writeFile(filepath.Join(t.TempDir(), "proxy.cookies"), header+"\n", 0o600)
	r := mustRun(t, te, ExitOK, "--cookie-file", cookieFile, "server", "login", "--token-file", tokenFile)
	assertNoCookie(t, header, r)
	for _, args := range [][]string{{"server", "info"}, {"entry", "get"}} {
		r = mustRun(t, te, ExitOK, args...)
		assertNoCookie(t, header, r)
	}
	r = mustRun(t, te, ExitOK, "server", "logout", "--yes")
	assertNoCookie(t, header, r)
	if _, err := os.Stat(cookieFile); err != nil || !strings.Contains(r.stderr, "still holds cookies") {
		t.Fatalf("logout did not preserve the user's cookie file: %v, %s", err, r.stderr)
	}

	// A proxy refusal must not save either new credential or its settings.
	te = newTestEnv(t)
	tokenFile = te.writeFile(filepath.Join(t.TempDir(), "token"), k.client+"\n", 0o600)
	bad := "proxy_session=" + strings.Repeat("z", 32)
	badFile := te.writeFile(filepath.Join(t.TempDir(), "bad-cookies"), bad+"\n", 0o600)
	r = mustRun(t, te, ExitFailed, "server", "login", "--url", k.url, "--token-file", tokenFile, "--cookie-file", badFile)
	assertNoCookie(t, bad, r)
	if _, err := os.Stat(filepath.Join(te.configDir(), "config.yaml")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed login wrote settings: %v", err)
	}
	managedPath := managedCookiePath(te.configDir(), filepath.Join(te.configDir(), "config.yaml"), k.url)
	if _, err := os.Stat(managedPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed login wrote cookies: %v", err)
	}
}

func TestCookiePrecedenceAndServerBinding(t *testing.T) {
	te := newTestEnv(t)
	saved := testCookie()
	envHeader := "proxy=" + strings.Repeat("e", 24)
	envFileHeader := "proxy=" + strings.Repeat("f", 24)
	flagHeader := "proxy=" + strings.Repeat("g", 24)
	savedFile := te.writeFile(filepath.Join(t.TempDir(), "saved"), saved, 0o600)
	envFile := te.writeFile(filepath.Join(t.TempDir(), "env"), envFileHeader, 0o600)
	flagFile := te.writeFile(filepath.Join(t.TempDir(), "flag"), flagHeader, 0o600)
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"),
		"server:\n  url: https://kb.example.test\n  cookie_file: "+savedFile+
			"\n  cookie_url: https://kb.example.test\n", 0o600)
	load := func(flags map[string]string) *Config {
		t.Helper()
		cfg, err := LoadConfig(te.env.getenv, "", flags)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	if got, err := load(nil).Cookies("https://kb.example.test"); err != nil || got != saved {
		t.Fatalf("saved cookies: %v", err)
	}
	for _, other := range []string{"https://other.example.test", "https://kb.example.test/other"} {
		if _, err := load(nil).Cookies(other); err == nil || strings.Contains(err.Error(), saved) {
			t.Fatalf("saved cookies not bound safely: %v", err)
		}
	}
	te.vars["KNOWLEDGEBASE_COOKIE"] = envHeader
	te.vars["KNOWLEDGEBASE_COOKIE_FILE"] = envFile
	if got, err := load(nil).Cookies("https://other.example.test"); err != nil || got != envHeader {
		t.Fatalf("environment cookie precedence: %v", err)
	}
	if got, err := load(map[string]string{"cookie-file": flagFile}).Cookies("https://other.example.test"); err != nil || got != flagHeader {
		t.Fatalf("cookie-file flag precedence: %v", err)
	}
	delete(te.vars, "KNOWLEDGEBASE_COOKIE")
	if got, err := load(nil).Cookies("https://other.example.test"); err != nil || got != envFileHeader {
		t.Fatalf("environment cookie file: %v", err)
	}
	delete(te.vars, "KNOWLEDGEBASE_COOKIE_FILE")
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "server:\n  cookie_file: "+savedFile+"\n", 0o600)
	if _, err := load(nil).Cookies("https://kb.example.test"); err == nil || !strings.Contains(err.Error(), "no server URL binding") {
		t.Fatalf("unbound saved cookies accepted: %v", err)
	}
}

func TestLogoutClearsCookieSettingsWithoutAToken(t *testing.T) {
	te := newTestEnv(t)
	cookieFile := te.writeFile(filepath.Join(t.TempDir(), "proxy-cookies"), testCookie(), 0o600)
	settingsPath := te.writeFile(filepath.Join(te.configDir(), "config.yaml"),
		"server:\n  url: https://kb.example.test\n  cookie_file: "+cookieFile+
			"\n  cookie_url: https://kb.example.test\n", 0o600)
	r := mustRun(t, te, ExitOK, "server", "logout", "--yes")
	assertNoCookie(t, testCookie(), r)
	settings, err := os.ReadFile(settingsPath)
	if err != nil || strings.Contains(string(settings), "cookie_file") || strings.Contains(string(settings), "cookie_url") {
		t.Fatalf("logout left cookie settings: %s, %v", settings, err)
	}
	if _, err := os.Stat(cookieFile); err != nil {
		t.Fatalf("logout removed a user-owned cookie file: %v", err)
	}
}

func TestCookieProfilesKeepSeparateManagedFiles(t *testing.T) {
	first, second := newKBServer(t), newKBServer(t)
	firstCookie := "proxy=" + strings.Repeat("a", 32)
	secondCookie := "proxy=" + strings.Repeat("b", 32)
	firstDenied := protectWithCookie(first, firstCookie)
	secondDenied := protectWithCookie(second, secondCookie)
	te := newTestEnv(t)
	te.env.StdinTTY = true
	promptCookie := firstCookie
	te.env.ReadSecret = func(prompt string) (string, error) {
		if prompt != "cookies (name=value; ...): " {
			t.Fatalf("unexpected prompt: %s", prompt)
		}
		return promptCookie, nil
	}
	firstConfig := filepath.Join(te.vars["HOME"], "profiles", "first.yaml")
	secondConfig := filepath.Join(te.vars["HOME"], "profiles", "second.yaml")
	firstToken := te.writeFile(filepath.Join(t.TempDir(), "first-token"), first.client, 0o600)
	secondToken := te.writeFile(filepath.Join(t.TempDir(), "second-token"), second.client, 0o600)
	te.vars["KNOWLEDGEBASE_CONFIG"] = firstConfig
	mustRun(t, te, ExitOK, "server", "login", "--url", first.url, "--token-file", firstToken, "--cookie")
	promptCookie = secondCookie
	te.vars["KNOWLEDGEBASE_CONFIG"] = secondConfig
	mustRun(t, te, ExitOK, "server", "login", "--url", second.url, "--token-file", secondToken, "--cookie")

	firstFile := managedCookiePath(te.configDir(), firstConfig, first.url)
	secondFile := managedCookiePath(te.configDir(), secondConfig, second.url)
	if firstFile == secondFile || firstFile == managedCookiePath(te.configDir(), secondConfig, first.url) {
		t.Fatal("different servers or settings files share a managed cookie file")
	}
	for path, want := range map[string]string{firstFile: firstCookie, secondFile: secondCookie} {
		data, err := os.ReadFile(path)
		if err != nil || strings.TrimSpace(string(data)) != want {
			t.Fatalf("profile cookie missing or overwritten: %v", err)
		}
	}
	for _, config := range []string{firstConfig, secondConfig} {
		te.vars["KNOWLEDGEBASE_CONFIG"] = config
		mustRun(t, te, ExitOK, "entry", "get", "--published-only")
	}
	if firstDenied.Load() != 0 || secondDenied.Load() != 0 {
		t.Fatalf("a profile sent the wrong cookie: %d, %d", firstDenied.Load(), secondDenied.Load())
	}
	te.vars["KNOWLEDGEBASE_CONFIG"] = firstConfig
	mustRun(t, te, ExitOK, "server", "logout", "--yes")
	if _, err := os.Stat(firstFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("logout left the first managed cookie: %v", err)
	}
	if _, err := os.Stat(secondFile); err != nil {
		t.Fatalf("logout removed another profile's cookie: %v", err)
	}
	te.vars["KNOWLEDGEBASE_CONFIG"] = secondConfig
	mustRun(t, te, ExitOK, "entry", "get", "--published-only")
}

func TestLogoutPreservesExplicitCookieFileAtManagedPath(t *testing.T) {
	k := newKBServer(t)
	header := testCookie()
	protectWithCookie(k, header)
	te := k.clientEnv(t)
	settingsPath := filepath.Join(te.configDir(), "config.yaml")
	cookieFile := managedCookiePath(te.configDir(), settingsPath, k.url)
	te.writeFile(cookieFile, header+"\n", 0o600)
	tokenFile := filepath.Join(te.configDir(), "token")
	mustRun(t, te, ExitOK, "server", "login", "--token-file", tokenFile, "--cookie-file", cookieFile)
	mustRun(t, te, ExitOK, "server", "logout", "--yes")
	data, err := os.ReadFile(cookieFile)
	if err != nil || strings.TrimSpace(string(data)) != header {
		t.Fatalf("logout removed a user-supplied cookie file: %v", err)
	}
}

// TestProxyAnswersPointAtTheCookie: when the proxy answers instead of
// knowledgebase-server, with a redirect to its login page or a bare refusal, knowledgebase says
// so and points at the proxy cookie rather than the token.
func TestProxyAnswersPointAtTheCookie(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
		rule    string
	}{
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://auth.example.test/auth/resource/example", http.StatusFound)
		}, "redirect"},
		{"refusal", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
		}, "auth"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proxy := httptest.NewServer(tc.handler)
			defer proxy.Close()
			te := newTestEnv(t)
			te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "server:\n  url: "+proxy.URL+"\n", 0o600)
			te.writeFile(filepath.Join(te.configDir(), "token"), "kb_"+strings.Repeat("a", 8)+"_"+strings.Repeat("s", 43)+"\n", 0o600)
			r := mustRun(t, te, ExitProblems, "entry", "get")
			recs := records(t, r.stdout)
			if len(recs) != 1 || recs[0]["kind"] != "problem" || recs[0]["rule"] != tc.rule ||
				!strings.Contains(r.stderr, "knowledgebase server login --cookie") || strings.Contains(r.stderr, "KNOWLEDGEBASE_TOKEN") {
				t.Fatalf("entry get = %+v", r)
			}
			r = mustRun(t, te, ExitProblems, "mcp")
			if r.stdout != "" || !strings.Contains(r.stderr, "knowledgebase server login --cookie") || strings.Contains(r.stderr, "refused the token") {
				t.Fatalf("mcp = %+v", r)
			}
		})
	}
	// A tool call that meets the proxy says the same, not that the token was
	// revoked.
	body := mcpFailed(t, mcpFailure(&client.Error{Status: http.StatusUnauthorized, Code: "auth", Proxy: true,
		Message: "unauthorized (not knowledgebase-server's answer): see knowledgebase server login --cookie"}))
	if !strings.Contains(body.Message, "knowledgebase server login --cookie") || strings.Contains(body.Message, "revoked") {
		t.Fatalf("mcp tool failure = %+v", body)
	}
}

func TestCookieFileValidationAndPromptUsage(t *testing.T) {
	te := newTestEnv(t)
	header := testCookie()
	file := te.writeFile(filepath.Join(t.TempDir(), "cookies"), header, 0o644)
	if _, err := readCookieFile(file); err == nil || !strings.Contains(err.Error(), "chmod 600") || strings.Contains(err.Error(), header) {
		t.Fatalf("loose cookie file: %v", err)
	}
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", header + "\nInjected: bad", "p=" + strings.Repeat("x", client.MaxCookieHeader+1)} {
		if err := os.WriteFile(file, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := readCookieFile(file); err == nil || strings.Contains(err.Error(), header) {
			t.Fatalf("invalid cookie file accepted or disclosed: %v", err)
		}
	}
	if _, err := readCookieFile(t.TempDir()); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("directory accepted as cookie file: %v", err)
	}
	for _, args := range [][]string{
		{"server", "login", "--cookie"},
		{"server", "login", "--cookie", "--cookie-file", file},
	} {
		r := mustRun(t, te, ExitUsage, args...)
		assertNoCookie(t, header, r)
	}
}

func TestCookieLoginDoesNotOverwriteOnInvalidInputOrFileCollision(t *testing.T) {
	k := newKBServer(t)
	header := testCookie()
	protectWithCookie(k, header)
	te := k.clientEnv(t)
	settingsPath := filepath.Join(te.configDir(), "config.yaml")
	tokenPath := filepath.Join(te.configDir(), "token")
	beforeSettings, _ := os.ReadFile(settingsPath)
	beforeToken, _ := os.ReadFile(tokenPath)
	te.env.StdinTTY = true
	te.env.ReadSecret = func(prompt string) (string, error) {
		if prompt == "token: " {
			return k.client, nil
		}
		return header + "\r\nInjected: bad", nil
	}
	r := mustRun(t, te, ExitProblems, "server", "login", "--cookie")
	assertNoCookie(t, header, r)
	afterSettings, _ := os.ReadFile(settingsPath)
	afterToken, _ := os.ReadFile(tokenPath)
	if string(beforeSettings) != string(afterSettings) || string(beforeToken) != string(afterToken) {
		t.Fatal("invalid cookie changed existing credentials")
	}

	// A configured token destination must not be overwritten by a prompted
	// cookie, even if both requests to the proxy would have succeeded.
	cookiePath := managedCookiePath(te.configDir(), settingsPath, k.url)
	old := "old=" + strings.Repeat("o", 24)
	te.writeFile(cookiePath, old+"\n", 0o600)
	te.writeFile(settingsPath, "server:\n  url: "+k.url+"\n  token_file: "+cookiePath+"\n", 0o600)
	te.env.ReadSecret = func(prompt string) (string, error) {
		if prompt == "token: " {
			return k.client, nil
		}
		return header, nil
	}
	r = mustRun(t, te, ExitFailed, "server", "login", "--cookie")
	assertNoCookie(t, header, r)
	if !strings.Contains(r.stderr, "token and cookie files must be different") {
		t.Fatalf("collision: %s", r.stderr)
	}
	after, err := os.ReadFile(cookiePath)
	if err != nil || string(after) != old+"\n" {
		t.Fatalf("cookie file was overwritten: %v", err)
	}
}

func TestPublicServerInfoUsesProxyCookieWithoutToken(t *testing.T) {
	k := newKBServer(t)
	header := testCookie()
	denied := protectWithCookie(k, header)
	te := newTestEnv(t)
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "server:\n  url: "+k.url+"\n", 0o600)
	te.vars["KNOWLEDGEBASE_COOKIE"] = header
	r := mustRun(t, te, ExitOK, "server", "info")
	assertNoCookie(t, header, r)
	if denied.Load() != 0 || !strings.Contains(r.stderr, "not logged in") {
		t.Fatalf("public info did not send the proxy cookie: %s", r.stderr)
	}
}

func TestSyncWatchUsesProxyCookies(t *testing.T) {
	fastWatch(t)
	k := newKBServer(t)
	k.add(note(1, "first-note", "First note"))
	header := testCookie()
	var live, denied atomic.Int32
	k.failWith(func(r *http.Request) bool {
		if r.URL.Path == "/api/v1/live" {
			live.Add(1)
		}
		if r.Header.Get("Cookie") != header {
			denied.Add(1)
			return true
		}
		return false
	})
	te := k.clientEnv(t)
	te.vars["KNOWLEDGEBASE_COOKIE"] = header
	w := startWatch(t, te, nil, "sync", "--watch")
	w.reaches(k)
	waitUntil(t, func() bool { return live.Load() > 0 }, func() string { return "the cookie-protected live stream" })
	k.add(note(2, "second-note", "Second note"))
	w.reaches(k)
	if code := w.stop(); code != ExitOK || denied.Load() != 0 {
		t.Fatalf("watch failed: exit %d, denied %d", code, denied.Load())
	}
	if strings.Contains(w.stdout.String()+w.stderr.String(), header) {
		t.Fatal("watch printed the cookie")
	}
}

func TestSavedCookiesDoNotFollowServerOverrides(t *testing.T) {
	k := newKBServer(t)
	header := testCookie()
	protectWithCookie(k, header)
	te := k.clientEnv(t)
	cookieFile := te.writeFile(filepath.Join(t.TempDir(), "proxy-cookies"), header+"\n", 0o600)
	tokenFile := filepath.Join(te.configDir(), "token")
	mustRun(t, te, ExitOK, "server", "login", "--token-file", tokenFile, "--cookie-file", cookieFile)

	var calls atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Cookie") != header || r.Header.Get("Authorization") != "Bearer "+k.client {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"entries":[],"total":0}`))
	}))
	defer other.Close()
	te.vars["KNOWLEDGEBASE_URL"] = other.URL
	r := mustRun(t, te, ExitFailed, "entry", "get", "--published-only")
	if calls.Load() != 0 || !strings.Contains(r.stderr, "saved cookies belong to") ||
		!strings.Contains(r.stderr, "knowledgebase config unset server.cookie_file server.cookie_url server.cookie_managed") {
		t.Fatalf("saved cookies sent to another server: calls %d, %s", calls.Load(), r.stderr)
	}
	assertNoCookie(t, header, r)
	// An explicit per-command file is a deliberate override of the binding.
	r = mustRun(t, te, ExitOK, "--cookie-file", cookieFile, "entry", "get", "--published-only")
	if calls.Load() == 0 {
		t.Fatal("explicit cookie-file did not reach the server")
	}
	assertNoCookie(t, header, r)
}
