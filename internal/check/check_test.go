package check_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/seedstore"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

var checkClock = time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

func runnerStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "knowledgebase.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	st.WithClock(func() time.Time { return checkClock })
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := seedstore.Ensure(ctx, st, store.Actor{ID: "test", Name: "test"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSetting(ctx, "checks.global_set", "none", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	return st
}

func testType(name, set string) *domain.Type {
	return &domain.Type{
		Kind: domain.KindType, SchemaVersion: domain.SchemaVersion,
		Name: name, Title: "Test note",
		Fields: []domain.Field{{Name: "body", Type: domain.FieldText, Required: true}},
		Checks: domain.CheckBinding{Set: set},
	}
}

func testChange(id string, entry *domain.Entry) *domain.Change {
	return &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: id, Author: domain.Author{ID: "tok_client", Name: "client"},
		Message: "test", Status: domain.ChangePending,
		Ops: []domain.Op{{Op: domain.OpAdd, EntryID: entry.ID, After: entry}},
	}
}

func testEntry(id, typ string, tags []string) *domain.Entry {
	return &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: id, Type: typ, Slug: "test-entry", Title: "Test entry",
		Content: map[string]any{"body": "Body."}, Tags: tags,
	}
}

func TestRequiredTagsBuiltin(t *testing.T) {
	st := runnerStore(t)
	ctx := context.Background()
	typ := testType("check-note", "test")
	if _, err := st.PutType(ctx, typ, "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "test", Stages: [][]string{{"required-tags"}}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry := testEntry("kb_01arz3ndektsv4rrffq69g5fav", "check-note", nil)
	snapshot, err := st.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	runner := check.NewRunner(st, nil)
	outcome := runner.Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot)
	if outcome.Status != domain.ChangeBlocked || len(outcome.Runs) != 1 || outcome.Runs[0].Status != domain.CheckFailed {
		t.Fatalf("outcome = %#v", outcome)
	}
	entry.Tags = []string{"web"}
	outcome = runner.Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot)
	if outcome.Status != domain.ChangeReady || outcome.Runs[0].Status != domain.CheckPassed {
		t.Fatalf("passing outcome = %#v", outcome)
	}
}

func TestCommandCheckProtocol(t *testing.T) {
	st := runnerStore(t)
	ctx := context.Background()
	script := filepath.Join(t.TempDir(), "check.sh")
	if err := os.WriteFile(script, []byte(`#!/bin/sh
printf '{"kind":"problem","path":"%s","line":1,"rule":"fake","level":"error","message":"bad entry"}\n' "$(basename "$1")"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	definition := check.Definition{
		Name: "fake", Kind: check.KindCommand, Enabled: true, Required: true,
		Timeout: "2s",
		Config:  map[string]any{"command": script, "format": "markdown"},
	}
	if err := check.SaveDefinition(ctx, st, definition, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutType(ctx, testType("command-note", "command"), "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "command", Stages: [][]string{{"fake"}}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry := testEntry("kb_01arz3ndektsv4rrffq69g5fav", "command-note", []string{"web"})
	snapshot, _ := st.Snapshot(ctx)
	outcome := check.NewRunner(st, nil).Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot)
	if outcome.Status != domain.ChangeBlocked || len(outcome.Runs) != 1 {
		t.Fatalf("outcome = %#v", outcome)
	}
	run := outcome.Runs[0]
	if len(run.Problems) != 1 || run.Problems[0].XKBEntry != entry.ID || run.Problems[0].Rule != "fake" {
		t.Fatalf("run = %#v", run)
	}
	if run.Stdout == "" || run.ExitCode == nil || *run.ExitCode != 0 {
		t.Fatalf("run output/exit = %#v", run)
	}
}

func TestCommandCheckExit3AndTimeout(t *testing.T) {
	st := runnerStore(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		script  string
		timeout string
	}{
		{"exit3", "#!/bin/sh\nexit 3\n", "2s"},
		{"timeout", "#!/bin/sh\nsleep 5\n", "100ms"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := filepath.Join(t.TempDir(), "check.sh")
			if err := os.WriteFile(script, []byte(tc.script), 0o700); err != nil {
				t.Fatal(err)
			}
			definition := check.Definition{
				Name: "fake-" + tc.name, Kind: check.KindCommand, Enabled: true, Required: true,
				Timeout: tc.timeout, Config: map[string]any{"command": script, "format": "none"},
			}
			if err := check.SaveDefinition(ctx, st, definition, store.Actor{}); err != nil {
				t.Fatal(err)
			}
			typeName := "cmd-" + tc.name
			if _, err := st.PutType(ctx, testType(typeName, "cmd-"+tc.name), "", store.Actor{}); err != nil {
				t.Fatal(err)
			}
			if err := check.SaveSet(ctx, st, check.Set{Name: "cmd-" + tc.name, Stages: [][]string{{definition.Name}}}, store.Actor{}); err != nil {
				t.Fatal(err)
			}
			entry := testEntry("kb_01arz3ndektsv4rrffq69g5fav", typeName, []string{"web"})
			snapshot, _ := st.Snapshot(ctx)
			outcome := check.NewRunner(st, nil).Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot)
			if outcome.Status != domain.ChangeFailed || len(outcome.Runs) != 1 || outcome.Runs[0].Error == "" {
				t.Fatalf("outcome = %#v", outcome)
			}
		})
	}
}

func TestCommandEnvironmentScrub(t *testing.T) {
	st := runnerStore(t)
	ctx := context.Background()
	t.Setenv("KNOWLEDGEBASE_TOKEN", "server-secret")
	script := filepath.Join(t.TempDir(), "env.sh")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nenv\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	definition := check.Definition{
		Name: "env", Kind: check.KindCommand, Enabled: true, Required: true,
		Timeout: "2s", Config: map[string]any{"command": script, "format": "none"},
	}
	if err := check.SaveDefinition(ctx, st, definition, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutType(ctx, testType("env-note", "env"), "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "env", Stages: [][]string{{"env"}}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry := testEntry("kb_01arz3ndektsv4rrffq69g5fav", "env-note", []string{"web"})
	snapshot, _ := st.Snapshot(ctx)
	outcome := check.NewRunner(st, nil).Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot)
	if len(outcome.Runs) != 1 {
		t.Fatalf("outcome = %#v", outcome)
	}
	if strings.Contains(outcome.Runs[0].Stdout, "server-secret") {
		t.Fatal("checker environment leaked the server token")
	}
	if !strings.Contains(outcome.Runs[0].Stdout, "KNOWLEDGEBASE_CHECK=1") {
		t.Fatalf("KNOWLEDGEBASE_CHECK missing: %s", outcome.Runs[0].Stdout)
	}
}

func TestHTTPCheck(t *testing.T) {
	st := runnerStore(t)
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"problems":[{"kind":"problem","path":"-","rule":"remote","level":"warning","message":"remote warning"}]}`))
	}))
	defer srv.Close()
	definition := check.Definition{
		Name: "remote", Kind: check.KindHTTP, Enabled: true, Required: true,
		Timeout: "2s", Config: map[string]any{"url": srv.URL},
	}
	if err := check.SaveDefinition(ctx, st, definition, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutType(ctx, testType("http-note", "http"), "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "http", Stages: [][]string{{"remote"}}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry := testEntry("kb_01arz3ndektsv4rrffq69g5fav", "http-note", []string{"web"})
	snapshot, _ := st.Snapshot(ctx)
	outcome := check.NewRunner(st, nil).Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot)
	if outcome.Status != domain.ChangeReady || len(outcome.Runs) != 1 || outcome.Runs[0].Status != domain.CheckWarned {
		t.Fatalf("outcome = %#v", outcome)
	}
}

func TestOptionalAndStrictChecks(t *testing.T) {
	st := runnerStore(t)
	ctx := context.Background()
	warn := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"problems":[{"kind":"problem","path":"-","rule":"warn","level":"warning","message":"warning"}]}`))
	}))
	defer warn.Close()
	if err := check.SaveDefinition(ctx, st, check.Definition{
		Name: "warn", Kind: check.KindHTTP, Enabled: true, Required: true,
		Config: map[string]any{"url": warn.URL},
	}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutType(ctx, testType("strict-note", "strict"), "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "strict", Strict: true, Stages: [][]string{{"warn"}}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry := testEntry("kb_01arz3ndektsv4rrffq69g5fav", "strict-note", []string{"web"})
	snapshot, _ := st.Snapshot(ctx)
	outcome := check.NewRunner(st, nil).Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot)
	if outcome.Status != domain.ChangeBlocked || outcome.Runs[0].Status != domain.CheckWarned {
		t.Fatalf("strict outcome = %#v", outcome)
	}
	// An optional failing check does not block.
	if err := check.SaveDefinition(ctx, st, check.Definition{
		Name: "optional", Kind: check.KindHTTP, Enabled: true, Required: false,
		Config: map[string]any{"url": warn.URL},
	}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "optional", Stages: [][]string{{"optional"}}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.PutType(ctx, testType("optional-note", "optional"), "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry = testEntry("kb_01arz3ndektsv4rrffq69g5faw", "optional-note", []string{"web"})
	snapshot, _ = st.Snapshot(ctx)
	outcome = check.NewRunner(st, nil).Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5faw", entry), snapshot)
	if outcome.Status != domain.ChangeReady || outcome.Runs[0].Status != domain.CheckWarned {
		t.Fatalf("optional outcome = %#v", outcome)
	}
}

func TestStopOnErrorSkipsLaterStages(t *testing.T) {
	for _, stop := range []bool{true, false} {
		t.Run(fmt.Sprintf("stop=%v", stop), func(t *testing.T) {
			st := runnerStore(t)
			ctx := context.Background()
			name := fmt.Sprintf("stages-%v", stop)
			if _, err := st.PutType(ctx, testType(name, name), "", store.Actor{}); err != nil {
				t.Fatal(err)
			}
			if err := check.SaveSet(ctx, st, check.Set{
				Name: name, StopOnError: stop,
				Stages: [][]string{{"required-tags"}, {"title-unique"}},
			}, store.Actor{}); err != nil {
				t.Fatal(err)
			}
			entry := testEntry("kb_01arz3ndektsv4rrffq69g5fav", name, nil)
			snapshot, _ := st.Snapshot(ctx)
			outcome := check.NewRunner(st, nil).Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot)
			want := 2
			if stop {
				want = 1
			}
			if len(outcome.Runs) != want {
				t.Fatalf("runs = %d, want %d: %#v", len(outcome.Runs), want, outcome.Runs)
			}
			if outcome.Runs[0].Stage != 1 || outcome.Runs[0].Status != domain.CheckFailed {
				t.Fatalf("first run = %#v", outcome.Runs[0])
			}
			if !stop && outcome.Runs[1].Stage != 2 {
				t.Fatalf("second run = %#v", outcome.Runs[1])
			}
		})
	}
}

func TestMissingSetIsFailed(t *testing.T) {
	st := runnerStore(t)
	ctx := context.Background()
	if _, err := st.PutType(ctx, testType("missing-note", "absent"), "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry := testEntry("kb_01arz3ndektsv4rrffq69g5fav", "missing-note", []string{"web"})
	snapshot, _ := st.Snapshot(ctx)
	outcome := check.NewRunner(st, nil).Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot)
	if outcome.Status != domain.ChangeFailed {
		t.Fatalf("status = %s", outcome.Status)
	}
	if len(outcome.Runs) != 1 || outcome.Runs[0].Name != "configuration" || outcome.Runs[0].Status != domain.CheckFailed {
		t.Fatalf("runs = %#v", outcome.Runs)
	}
}

// The workers setting bounds the checks that run at once, across a stage,
// and the default timeout applies to a check without its own.
func TestWorkersSettingBoundsParallelChecksAndTimeout(t *testing.T) {
	st := runnerStore(t)
	ctx := context.Background()
	shared := t.TempDir()
	script := filepath.Join(t.TempDir(), "slow.sh")
	// Each run marks itself, waits, counts the runs marked at that moment
	// and records the count.
	if err := os.WriteFile(script, []byte(`#!/bin/sh
d="$1"
touch "$d/run.$$"
sleep 0.3
ls "$d" | grep -c '^run\.' >> "$d.counts"
rm "$d/run.$$"
`), 0o700); err != nil {
		t.Fatal(err)
	}
	var names []string
	for i := 0; i < 3; i++ {
		name := fmt.Sprintf("slow-%d", i)
		names = append(names, name)
		def := check.Definition{
			Name: name, Kind: check.KindCommand, Enabled: true, Required: true,
			Timeout: "10s", Config: map[string]any{"command": script, "args": []any{shared}, "format": "none"},
		}
		if err := check.SaveDefinition(ctx, st, def, store.Actor{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.PutType(ctx, testType("slow-note", "slow"), "", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := check.SaveSet(ctx, st, check.Set{Name: "slow", Stages: [][]string{names}}, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	entry := testEntry("kb_01arz3ndektsv4rrffq69g5fav", "slow-note", []string{"web"})
	snapshot, _ := st.Snapshot(ctx)
	runner := check.NewRunner(st, nil)
	runner.Defaults = func(context.Context) check.Settings { return check.Settings{Workers: 1} }
	outcome := runner.Run(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot)
	if outcome.Status != domain.ChangeReady || len(outcome.Runs) != 3 {
		t.Fatalf("outcome = %#v", outcome)
	}
	counts, err := os.ReadFile(shared + ".counts")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Fields(string(counts)); strings.Join(got, ",") != "1,1,1" {
		t.Fatalf("checks running at once with 1 worker = %v", got)
	}
	if runner.Active() != 0 {
		t.Fatalf("active after the run = %d", runner.Active())
	}

	// A check without its own timeout takes the setting's.
	hang := filepath.Join(t.TempDir(), "hang.sh")
	if err := os.WriteFile(hang, []byte("#!/bin/sh\nsleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	def := check.Definition{Name: "hang", Kind: check.KindCommand, Enabled: true, Required: true, Config: map[string]any{"command": hang, "format": "none"}}
	runner.Defaults = func(context.Context) check.Settings { return check.Settings{Timeout: 200 * time.Millisecond} }
	start := time.Now()
	run := runner.RunDefinition(ctx, testChange("chg_01arz3ndektsv4rrffq69g5fav", entry), snapshot, def)
	if run.Status != domain.CheckFailed || !strings.Contains(run.Error, "timed out after 200ms") || time.Since(start) > 10*time.Second {
		t.Fatalf("default timeout run = %#v after %s", run, time.Since(start))
	}
}

func TestDisabledChecks(t *testing.T) {
	st := runnerStore(t)
	runner := check.NewRunner(st, nil)
	runner.Disabled = true
	change := testChange("chg_01jd00000000000000000000d1", testEntry("kb_01jd00000000000000000000d1", "note", nil))
	outcome := runner.Run(context.Background(), change, nil)
	if outcome.Status != domain.ChangeReady || len(outcome.Runs) != 1 {
		t.Fatalf("disabled run = %+v", outcome)
	}
	run := outcome.Runs[0]
	if run.Status != domain.CheckSkipped || run.Name != "checks" || !strings.Contains(run.Error, "disabled") {
		t.Fatalf("disabled check = %+v", run)
	}
	post := runner.RunPostForce(context.Background(), change, nil)
	if post.Status != domain.ChangeApplied || len(post.Runs) != 1 || post.Runs[0].Status != domain.CheckSkippedAfterForce {
		t.Fatalf("disabled post-force = %+v", post)
	}
}
