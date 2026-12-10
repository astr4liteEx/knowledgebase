package server

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

// TestLiveTwoBrowsers drives real browser pages against a real server: an
// entries search, the dashboard and an entry editor in one Chromium, while
// the test makes an applied add, edit and removal on the server. It needs
// Node 20 or later and Chromium or Google Chrome; without them it says so
// and does not run, as ships no browser.
func TestLiveTwoBrowsers(t *testing.T) {
	if os.Getenv("KNOWLEDGEBASE_NO_BROWSER_TEST") != "" {
		t.Skip("KNOWLEDGEBASE_NO_BROWSER_TEST is set")
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node to drive a browser")
	}
	browser := ""
	for _, name := range []string{os.Getenv("KNOWLEDGEBASE_BROWSER"), "chromium", "chromium-browser", "google-chrome", "google-chrome-stable"} {
		if name == "" {
			continue
		}
		if path, err := exec.LookPath(name); err == nil {
			browser = path
			break
		}
	}
	if browser == "" {
		t.Skip("no Chromium or Google Chrome installed")
	}

	ts, srv := liveTestServer(t)
	ctx := context.Background()
	addNote(t, ts, "kb_01jd0000000000000000000001", "live-note", "Live note", "A live check note.")
	session, _ := uiLogin(t, ts, ts.admin)

	flags := []string{}
	if err := exec.Command(node, "-e", "process.exit(typeof WebSocket === 'undefined' ? 1 : 0)").Run(); err != nil {
		flags = append(flags, "--experimental-websocket")
	}
	script := filepath.Join("testdata", "live", "browser.mjs")
	cmd := exec.Command(node, append(flags, script, srv.URL, session.Value)...)
	cmd.Env = append(os.Environ(), "KNOWLEDGEBASE_BROWSER="+browser)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var logs lockedBuffer
	cmd.Stderr = &logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_, _ = cmd.Process.Wait()
		}
	})
	watchdog := time.AfterFunc(4*time.Minute, func() {
		_ = cmd.Process.Kill()
	})
	defer watchdog.Stop()
	passed := false
	scan := bufio.NewScanner(out)
	for scan.Scan() {
		line := scan.Text()
		_, _ = logs.Write([]byte(line + "\n"))
		switch line {
		case "PASS":
			passed = true
		case "READY add":
			added := &domain.Entry{
				Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
				ID: "kb_01jd0000000000000000000002", Type: "note", Slug: "live-browser-added",
				Title: "Live browser note", Content: map[string]any{"body": "A live check note, added."},
			}
			applyEntry(t, ts, "chg_01jd0000000000000000000002", domain.Op{Op: domain.OpAdd, EntryID: added.ID, After: added})
		case "READY edit":
			before, err := ts.store.Entry(ctx, "kb_01jd0000000000000000000001")
			if err != nil {
				t.Fatal(err)
			}
			after := *before
			after.Title = "Live note edited"
			applyEntry(t, ts, "chg_01jd0000000000000000000003",
				domain.Op{Op: domain.OpSet, EntryID: before.ID, BaseRev: before.Rev, Before: before, After: &after})
		case "READY editor":
			// Another author's edit, while the editor holds a draft.
			before, err := ts.store.Entry(ctx, "kb_01jd0000000000000000000001")
			if err != nil {
				t.Fatal(err)
			}
			after := *before
			after.Title = "Live note edited again"
			applyEntry(t, ts, "chg_01jd0000000000000000000004",
				domain.Op{Op: domain.OpSet, EntryID: before.ID, BaseRev: before.Rev, Before: before, After: &after})
		case "READY remove":
			before, err := ts.store.Entry(ctx, "kb_01jd0000000000000000000001")
			if err != nil {
				t.Fatal(err)
			}
			applyEntry(t, ts, "chg_01jd0000000000000000000005",
				domain.Op{Op: domain.OpRemove, EntryID: before.ID, BaseRev: before.Rev, Before: before})
		case "ERROR", "ERROR ":
			t.Fatalf("the browser reported: %s", logs.String())
		}
		if strings.HasPrefix(line, "ERROR ") {
			break
		}
	}
	if err := cmd.Wait(); err != nil || !passed {
		t.Fatalf("the two-browser check failed: %v\n%s", err, logs.String())
	}
}

// lockedBuffer collects stdout and stderr from a child process, which write
// from different goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// addNote applies a published note.
func addNote(t *testing.T, ts *testServer, id, slug, title, body string) {
	t.Helper()
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: id, Type: "note", Slug: slug, Title: title, Content: map[string]any{"body": body},
	}
	applyEntry(t, ts, "chg_"+id[len("kb_"):], domain.Op{Op: domain.OpAdd, EntryID: id, After: entry})
}

// applyEntry applies one op as the change id, as another author would.
func applyEntry(t *testing.T, ts *testServer, id string, op domain.Op) {
	t.Helper()
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: id, Author: domain.Author{ID: "tok_browser", Name: "browser test"},
		Message: "browser test", Status: domain.ChangePending, Ops: []domain.Op{op},
	}
	start := time.Now()
	if _, err := ts.store.Apply(context.Background(), change, store.ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	t.Logf("applied %s in %s", id, time.Since(start).Round(time.Millisecond))
}
