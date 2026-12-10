package server

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

var (
	uiCSRFPattern = regexp.MustCompile(`(name="_csrf" value="|"X-CSRF-Token": ")[^"]*"`)
	uiLivePattern = regexp.MustCompile(`(<meta name="kb-live" content=")[^"]*"`)
)

// normalizeUIPage replaces the per-session CSRF token and the live position,
// which names a per-process hub; everything else on a page is deterministic
// under the test clock.
func normalizeUIPage(body string) string {
	body = uiCSRFPattern.ReplaceAllString(body, `${1}test-csrf"`)
	return uiLivePattern.ReplaceAllString(body, `${1}test-position"`)
}

type uiGoldenCase struct {
	name string
	// render returns the page body for the case.
	render func(t *testing.T) string
}

func uiGoldenCases() []uiGoldenCase {
	adminPage := func(t *testing.T, ts *testServer, path string) string {
		session, csrf := uiLogin(t, ts, ts.admin)
		return uiCall(t, ts, "GET", path, session, csrf, nil, nil).Body.String()
	}
	return []uiGoldenCase{
		{"login.html", func(t *testing.T) string {
			ts := seededUIServer(t)
			return uiCall(t, ts, "GET", "/admin/login", nil, nil, nil, nil).Body.String()
		}},
		{"entries-empty.html", func(t *testing.T) string {
			return adminPage(t, seededUIServer(t), "/admin/entries")
		}},
		{"entries.html", func(t *testing.T) string {
			ts := seededUIServer(t)
			ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "reflected-xss", "Reflected XSS", "12345")
			return adminPage(t, ts, "/admin/entries")
		}},
		{"entry.html", func(t *testing.T) string {
			ts := seededUIServer(t)
			ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "reflected-xss", "Reflected XSS", "12345")
			return adminPage(t, ts, "/admin/entries/reflected-xss")
		}},
		{"error-404.html", func(t *testing.T) string {
			return adminPage(t, seededUIServer(t), "/admin/entries/no-such-entry")
		}},
		{"change.html", func(t *testing.T) string {
			// A pending change: the checks panel polls.
			ts := goldenSetup(t)
			return adminPage(t, ts, "/admin/changes/chg_01arz3ndektsv4rrffq69g5faz")
		}},
		{"change-forced.html", func(t *testing.T) string {
			ts := seededUIServer(t)
			ctx := context.Background()
			actor := store.Actor{ID: "test", Name: "test"}
			if err := check.SaveSet(ctx, ts.store, check.Set{Name: "golden-block", Stages: [][]string{{"required-tags"}}}, actor); err != nil {
				t.Fatal(err)
			}
			typ := &domain.Type{
				Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
				Name: "golden-note", Title: "Golden note",
				Fields: []domain.Field{{Name: "body", Label: "Body", Type: domain.FieldMarkdown, Required: true}},
				Checks: domain.CheckBinding{Set: "golden-block"},
			}
			if _, err := ts.store.PutType(ctx, typ, "", actor); err != nil {
				t.Fatal(err)
			}
			// No tags, so the required-tags policy check blocks the change.
			entry := &domain.Entry{
				Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
				ID: "kb_01arz3ndektsv4rrffq69g5fav", Type: "golden-note", Slug: "golden-forced",
				Title: "Golden forced", Content: map[string]any{"body": "Line one.\nLine two."},
			}
			c, err := ts.server.changes.Create(ctx, change.CreateRequest{
				ID: "chg_01arz3ndektsv4rrffq69g5fav", Message: "Add a forced note",
				Ops: []change.InputOp{{Op: domain.OpAdd, EntryID: entry.ID, Entry: entry}},
			}, domain.Author{ID: "tok_author", Name: "author"})
			if err != nil {
				t.Fatal(err)
			}
			if err := ts.server.changes.Process(ctx, c.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := ts.server.changes.Force(ctx, c.ID, domain.Author{ID: "tok_admin", Name: "admin"}, "Urgent fix for a false positive"); err != nil {
				t.Fatal(err)
			}
			if err := ts.server.changes.ProcessPostForce(ctx, c.ID); err != nil {
				t.Fatal(err)
			}
			return adminPage(t, ts, "/admin/changes/"+c.ID)
		}},
	}
}

func TestUIPageGoldens(t *testing.T) {
	for _, c := range uiGoldenCases() {
		t.Run(c.name, func(t *testing.T) {
			got := normalizeUIPage(c.render(t))
			want, err := os.ReadFile(filepath.Join("testdata", "ui", c.name))
			if err != nil {
				t.Fatal(err)
			}
			if got != string(want) {
				t.Fatalf("%s mismatch; run UPDATE_GOLDEN=1 go test ./internal/server -run TestUpdateUIPageGoldens\n--- got ---\n%s", c.name, got)
			}
		})
	}
}

func TestUpdateUIPageGoldens(t *testing.T) {
	if os.Getenv("UPDATE_GOLDEN") == "" {
		t.Skip("set UPDATE_GOLDEN=1 to rewrite internal/server/testdata/ui")
	}
	dir := filepath.Join("testdata", "ui")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, c := range uiGoldenCases() {
		if err := os.WriteFile(filepath.Join(dir, c.name), []byte(normalizeUIPage(c.render(t))), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
