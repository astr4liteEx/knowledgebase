package cli

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/client"
)

// managedCookiePath gives each settings file and server URL its own file.
// Separate knowledgebase profiles must never overwrite one another's proxy cookies.
func managedCookiePath(configDir, settingsPath, serverURL string) string {
	if abs, err := filepath.Abs(settingsPath); err == nil {
		settingsPath = abs
	}
	if abs, err := filepath.Abs(configDir); err == nil {
		configDir = abs
	}
	digest := sha256.Sum256([]byte(settingsPath + "\x00" + serverURL))
	return filepath.Join(configDir, fmt.Sprintf("cookies-%x", digest[:16]))
}

// savedManagedCookie identifies only a cookie file knowledgebase itself created for
// this settings file. Environment and flag overrides are deliberately not
// considered when deciding what logout may remove.
func savedManagedCookie(cfg *Config, target string) (string, error) {
	data, err := os.ReadFile(target)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("settings: %w", err)
	}
	values, _, err := parseSettingsFile(target, data)
	if err != nil {
		return "", err
	}
	var path, serverURL string
	managed := false
	for _, value := range values {
		switch value.Key {
		case "server.cookie_file":
			path = cfg.expand(value.Value)
		case "server.cookie_url":
			serverURL = value.Value
		case "server.cookie_managed":
			managed, _ = strconv.ParseBool(value.Value)
		}
	}
	if !managed || path == "" || serverURL == "" {
		return "", nil
	}
	expected := managedCookiePath(cfg.dirs.config, target, serverURL)
	actual, err := filepath.Abs(path)
	if err != nil {
		return "", nil
	}
	if actual != expected {
		return "", nil
	}
	return actual, nil
}

// Cookies resolves explicit overrides before a saved cookie file. A file
// remembered at login is bound to that exact server URL, so changing --server
// or KNOWLEDGEBASE_URL does not silently send its credentials somewhere else.
func (c *Config) Cookies(serverURL string) (string, error) {
	s := c.settings["server.cookie_file"]
	if !c.cookieFlag {
		if raw := c.getenv("KNOWLEDGEBASE_COOKIE"); raw != "" {
			return client.ValidateCookieHeader(raw)
		}
	}
	if s.Value == "" {
		return "", nil
	}
	if !c.cookieFlag && s.Source != SourceEnv {
		bound := c.Get("server.cookie_url")
		if bound == "" {
			return "", errors.New("saved cookies have no server URL binding: log in again with knowledgebase server login --cookie, or --cookie-file <file>")
		}
		if bound != serverURL {
			return "", fmt.Errorf("saved cookies belong to %s, not %s: run knowledgebase server login --cookie (or --cookie-file <file>) "+
				"for %s, or forget them with knowledgebase config unset server.cookie_file server.cookie_url server.cookie_managed",
				bound, serverURL, serverURL)
		}
	}
	return readCookieFile(s.Value)
}

// readCookieFile reads a single Cookie header from a private regular file.
// Its errors may name the file, but never any cookie value.
func readCookieFile(path string) (string, error) {
	// Check before opening too: opening a FIFO read-only can otherwise block.
	before, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("cookie file: %w", err)
	}
	if !before.Mode().IsRegular() {
		return "", fmt.Errorf("cookie file %s is not a regular file", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("cookie file: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("cookie file: %w", err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("cookie file %s is not a regular file", path)
	}
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return "", fmt.Errorf("cookie file %s is readable by others (mode %04o); run chmod 600 %s", path, perm, path)
	}
	data, err := io.ReadAll(io.LimitReader(f, client.MaxCookieHeader+1))
	if err != nil {
		return "", fmt.Errorf("cookie file: %w", err)
	}
	if len(data) > client.MaxCookieHeader {
		return "", errors.New("cookie file is too large (maximum 16 KiB)")
	}
	header, err := client.ValidateCookieHeader(strings.TrimSpace(string(data)))
	if err != nil {
		return "", fmt.Errorf("cookie file: %w", err)
	}
	if header == "" {
		return "", errors.New("cookie file is empty")
	}
	return header, nil
}
