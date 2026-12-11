package cli

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

func mustRun(t *testing.T, te *testEnv, code int, args ...string) result {
	t.Helper()
	r := te.run(args...)
	if r.code != code {
		t.Fatalf("knowledgebase %s = exit %d, want %d\nstdout:\n%s\nstderr:\n%s", strings.Join(args, " "), r.code, code, r.stdout, r.stderr)
	}
	return r
}

func TestEntryReadsSelectionFilters(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	for _, tc := range []struct {
		args []string
		want int
	}{
		{[]string{"entry", "get"}, 5},
		{[]string{"entry", "get", "--type", "report-finding"}, 3},
		{[]string{"entry", "get", "--type", "command", "--type", "report-finding", "--sort", "title"}, 5},
		{[]string{"entry", "get", "--tag", "web", "--tag", "git"}, 4},
		{[]string{"entry", "get", "--tag", "web", "--tag", "xss", "--all-tags"}, 1},
		{[]string{"entry", "get", "--key", "nessus.plugin_id=57608"}, 1},
		{[]string{"entry", "get", "--query", "remediate signing"}, 1},
		{[]string{"entry", "get", "--sort", "updated", "--limit", "3"}, 3},
		{[]string{"entry", "get", "reflected-xss", entryID(4), "git-log-graph"}, 3},
		{[]string{"entry", "get", "--emit", "finding", "--type", "report-finding"}, 3},
	} {
		recs := records(t, mustRun(t, te, ExitOK, tc.args...).stdout)
		if len(recs) != tc.want {
			t.Fatalf("%v = %d records, want %d", tc.args, len(recs), tc.want)
		}
	}
	// The reading order is stable: type, then slug unless --sort says else.
	recs := records(t, mustRun(t, te, ExitOK, "entry", "get").stdout)
	if recs[0]["slug"] != "git-branch-show" || recs[len(recs)-1]["slug"] != "tls-weak-protocols" {
		t.Fatalf("default order = %v", recs)
	}
}

func TestDefinitionsAndHistoryReads(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	k.update(entryID(1), func(e *domain.Entry) { e.Summary = "Changed." })
	te := k.clientEnv(t)
	if recs := records(t, mustRun(t, te, ExitOK, "type", "get").stdout); len(recs) < 2 {
		t.Fatalf("type get = %v", recs)
	}
	types := records(t, mustRun(t, te, ExitOK, "type", "get", "report-finding").stdout)
	if len(types) != 1 || types[0]["kind"] != "kb-type" || types[0]["name"] != "report-finding" {
		t.Fatalf("type get report-finding = %v", types)
	}
	keys := records(t, mustRun(t, te, ExitOK, "key", "get", "cve").stdout)
	if len(keys) != 1 || keys[0]["kind"] != "kb-key" {
		t.Fatalf("key get = %v", keys)
	}
	revs := records(t, mustRun(t, te, ExitOK, "entry", "history", "reflected-xss").stdout)
	if len(revs) < 2 || revs[0]["kind"] != "kb-revision" {
		t.Fatalf("history = %v", revs)
	}
	r := mustRun(t, te, ExitProblems, "entry", "history", "nope")
	if !strings.Contains(r.stderr, "no entry nope") {
		t.Fatalf("missing history = %+v", r)
	}
}

func TestEntryGetProblemsAndUsage(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	r := mustRun(t, te, ExitProblems, "entry", "get", "nope", "reflected-xss", "reflected-xss", entryID(1))
	recs := records(t, r.stdout)
	if len(recs) != 2 || recs[0]["slug"] != "reflected-xss" || recs[1]["kind"] != "problem" ||
		recs[1]["rule"] != "exists" || recs[1]["path"] != k.url || recs[1]["message"] != "no entry nope" {
		t.Fatalf("unknown and repeated names = %v", recs)
	}
	for _, args := range [][]string{
		{"entry", "get", "reflected-xss", "--type", "command"},
		{"entry", "get", "--sort", "rank"},
		{"entry", "get", "--key", "cve"},
		{"entry", "get", "--key", "=x"},
		{"entry", "get", "--limit", "0"},
		{"entry", "get", "--all-tags"},
	} {
		if r := te.run(args...); r.code != ExitUsage || !strings.Contains(r.stderr, "usage: knowledgebase entry get") {
			t.Errorf("%v = %+v", args, r)
		}
	}
	// An emit the type lacks is a render problem; the others still come out.
	r = mustRun(t, te, ExitProblems, "entry", "get", "--emit", "finding", "reflected-xss", "git-branch-show")
	recs = records(t, r.stdout)
	if len(recs) != 2 || recs[0]["kind"] != "finding" || recs[1]["rule"] != "render" {
		t.Fatalf("emit across types = %v", recs)
	}
	te.writeFile(filepath.Join(te.configDir(), "config.yaml"), "data:\n  dir: "+k.dir+"\ndefaults:\n  emit: finding\n", 0o600)
	if recs := records(t, mustRun(t, te, ExitOK, "entry", "get", "reflected-xss").stdout); recs[0]["kind"] != "finding" {
		t.Fatalf("defaults.emit = %v", recs)
	}
}

func TestLogFilters(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	k.update(entryID(1), func(e *domain.Entry) { e.Summary = "Changed." })
	te := k.clientEnv(t)
	count := func(args ...string) int {
		t.Helper()
		return len(records(t, mustRun(t, te, ExitOK, append([]string{"log"}, args...)...).stdout))
	}
	newest := records(t, mustRun(t, te, ExitOK, "log", "--limit", "1").stdout)[0]["sequence"].(float64)
	for _, tc := range []struct {
		args []string
		want int
	}{
		{nil, 6},
		{[]string{"--limit", "2"}, 2},
		{[]string{"--since", strconv.Itoa(int(newest))}, 1},
		{[]string{"--since", strconv.Itoa(int(newest) - 1)}, 2},
		{[]string{"--since", "2026-11-28T12:05:00Z"}, 2},
		{[]string{"--since", "23h55m"}, 2},
		{[]string{"--since", "1d"}, 6},
		{[]string{"--since", "2026-11-29"}, 0},
		{[]string{"--until", "2026-11-28T12:02:00Z"}, 2},
		{[]string{"--entry", "reflected-xss"}, 2},
		{[]string{"--entry", entryID(4)}, 1},
		{[]string{"--type", "command"}, 2},
		{[]string{"--type", "command", "--since", "2w"}, 2},
	} {
		if got := count(tc.args...); got != tc.want {
			t.Errorf("log %v = %d rows, want %d", tc.args, got, tc.want)
		}
	}
	recs := records(t, mustRun(t, te, ExitOK, "log", "--limit", "1").stdout)
	if recs[0]["kind"] != "kb-log" || recs[0]["action"] != "set" || recs[0]["slug"] != "reflected-xss" {
		t.Fatalf("newest log row = %v", recs[0])
	}
	for _, args := range [][]string{{"--since", "soon"}, {"--until", "12"}, {"--limit", "1001"}, {"--since", "-1"}, {"extra"}} {
		mustRun(t, te, ExitUsage, append([]string{"log"}, args...)...)
	}
}

func TestStatus(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	rec := records(t, mustRun(t, te, ExitOK, "status").stdout)[0]
	if rec["reachable"] != true || rec["cache_path"] != k.url || rec["pending_changes"].(float64) != 0 {
		t.Fatalf("status = %v", rec)
	}
	fresh := newTestEnv(t)
	rec = records(t, mustRun(t, fresh, ExitOK, "status").stdout)[0]
	if rec["reachable"] != false || rec["error"] != "no local database yet" {
		t.Fatalf("status without a database = %v", rec)
	}
}

func TestCompletionFromTheLocalDatabase(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	entry := records(t, mustRun(t, te, ExitOK, "entry", "get", "--limit", "1").stdout)[0]
	slug := entry["slug"].(string)
	cases := map[string]string{
		"type":   "report-finding",
		"key":    "nessus.plugin_id",
		"tag":    "web",
		"entry":  slug,
		"format": "arsenal",
		"emit":   "finding",
	}
	for kind, want := range cases {
		cands, _ := valueCandidates(t.Context(), te.env, Complete(kind), "")
		found := false
		for _, c := range cands {
			if c.name == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s completion lacks %q: %v", kind, want, cands)
		}
	}
	cands, _ := valueCandidates(t.Context(), te.env, CompleteType, "")
	if got := candidateLines(cands, "no-such"); len(got) != 0 {
		t.Fatalf("filter ignored: %v", got)
	}
}
