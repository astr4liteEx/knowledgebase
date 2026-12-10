package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

type goldenCase struct {
	name   string
	method string
	path   string
	token  string
	body   any
}

func goldenCases(ts *testServer) []goldenCase {
	return []goldenCase{
		{name: "info.json", method: "GET", path: "/api/v1/info"},
		{name: "me.json", method: "GET", path: "/api/v1/me", token: ts.client},
		{name: "entries.json", method: "GET", path: "/api/v1/entries", token: ts.client},
		{name: "entry.json", method: "GET", path: "/api/v1/entries/reflected-xss", token: ts.client},
		{name: "history.json", method: "GET", path: "/api/v1/entries/kb_01arz3ndektsv4rrffq69g5fav/history", token: ts.client},
		{name: "types.json", method: "GET", path: "/api/v1/types", token: ts.client},
		{name: "type.json", method: "GET", path: "/api/v1/types/report-finding", token: ts.client},
		{name: "type-schema.json", method: "GET", path: "/api/v1/types/report-finding/schema", token: ts.client},
		{name: "keys.json", method: "GET", path: "/api/v1/keys", token: ts.client},
		{name: "key.json", method: "GET", path: "/api/v1/keys/cve", token: ts.client},
		{name: "tags.json", method: "GET", path: "/api/v1/tags", token: ts.client},
		{name: "log.json", method: "GET", path: "/api/v1/log", token: ts.client},
		{name: "sync.json", method: "GET", path: "/api/v1/sync", token: ts.client},
		{
			name: "lookup.json", method: "POST", path: "/api/v1/lookup", token: ts.client,
			body: map[string]any{"key": "nessus.plugin_id", "type": "report-finding", "values": []string{"12345", "99999"}},
		},
		{name: "change.json", method: "GET", path: "/api/v1/changes/chg_01arz3ndektsv4rrffq69g5faz", token: ts.admin},
		{name: "settings.json", method: "GET", path: "/api/v1/settings", token: ts.admin},
		{name: "backups.json", method: "GET", path: "/api/v1/backups", token: ts.admin},
	}
}

func goldenSetup(t *testing.T) *testServer {
	t.Helper()
	ts := newTestServer(t)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "reflected-xss", "Reflected XSS", "12345")
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5faw", "smb-signing", "SMB signing", "67890")
	before, err := ts.store.Entry(context.Background(), "kb_01arz3ndektsv4rrffq69g5fav")
	if err != nil {
		t.Fatal(err)
	}
	after := *before
	after.Title = "Reflected XSS, revised"
	after.Summary = "A revised summary."
	c := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: "chg_01arz3ndektsv4rrffq69g5faz", Author: domain.Author{ID: "tok_golden", Name: "golden"},
		Message: "Revise the title", Status: domain.ChangePending,
		Ops:       []domain.Op{{Op: domain.OpSet, EntryID: before.ID, BaseRev: before.Rev, Before: before, After: &after}},
		CreatedAt: testClock.Format(time.RFC3339), UpdatedAt: testClock.Format(time.RFC3339),
	}
	if err := ts.store.SaveChange(context.Background(), c); err != nil {
		t.Fatal(err)
	}
	writeFixtureBackups(t, ts.backupDir)
	return ts
}

// writeFixtureBackups puts two backup-named files with fixed content and
// sidecars in dir, so the backup list golden does not depend on SQLite's
// page layout.
func writeFixtureBackups(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{
		"kb-20261128T100000Z.sqlite":                      "fixture snapshot",
		"kb-20261127T090000Z-pre-migration-1-to-2.sqlite": "fixture pre-migration backup",
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(content))
		if err := os.WriteFile(path+".sha256", []byte(hex.EncodeToString(sum[:])+"  "+name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func prettyJSON(t *testing.T, data []byte) []byte {
	t.Helper()
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("response is not JSON: %v\n%s", err, data)
	}
	out, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(out, '\n')
}

func runGoldenCase(t *testing.T, ts *testServer, c goldenCase) []byte {
	t.Helper()
	rec := ts.call(t, c.method, c.path, c.token, c.body)
	if rec.Code < 200 || rec.Code >= 300 {
		t.Fatalf("%s returned %d: %s", c.name, rec.Code, rec.Body.String())
	}
	// Temporary directories differ between runs; the goldens name them.
	body := strings.ReplaceAll(rec.Body.String(), ts.backupDir, "@backups")
	body = strings.ReplaceAll(body, ts.dataDir, "@data")
	pretty := prettyJSON(t, []byte(body))
	for _, token := range []string{ts.admin, ts.client} {
		if strings.Contains(string(pretty), token) {
			t.Fatalf("%s contains a plaintext token", c.name)
		}
	}
	return pretty
}

func TestGoldenAPIResponses(t *testing.T) {
	ts := goldenSetup(t)
	for _, c := range goldenCases(ts) {
		t.Run(c.name, func(t *testing.T) {
			got := runGoldenCase(t, ts, c)
			path := filepath.Join("testdata", "golden", c.name)
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("%s mismatch\n--- got ---\n%s\n--- want ---\n%s", c.name, got, want)
			}
		})
	}
}

func TestUpdateGoldenAPIResponses(t *testing.T) {
	if os.Getenv("UPDATE_GOLDEN") == "" {
		t.Skip("set UPDATE_GOLDEN=1 to rewrite internal/server/testdata/golden")
	}
	ts := goldenSetup(t)
	dir := filepath.Join("testdata", "golden")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range goldenCases(ts) {
		got := runGoldenCase(t, ts, c)
		if err := os.WriteFile(filepath.Join(dir, c.name), got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
