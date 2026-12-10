package server

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/backup"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func reviewToken(t *testing.T, ts *testServer) string {
	t.Helper()
	plain, _, err := ts.store.CreateToken(context.Background(), "reviewer", "custom", []string{store.ScopeReview}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

func TestMaintenanceRoutesNeedAdmin(t *testing.T) {
	ts := newTestServer(t)
	reviewer := reviewToken(t, ts)
	routes := []struct{ method, path string }{
		{"GET", "/api/v1/settings"}, {"PUT", "/api/v1/settings"},
		{"GET", "/api/v1/backups"}, {"POST", "/api/v1/backups"},
		{"GET", "/api/v1/backups/kb-20261128T100000Z.sqlite"},
		{"GET", "/api/v1/export"}, {"POST", "/api/v1/import"},
	}
	for _, route := range routes {
		for name, token := range map[string]string{"client": ts.client, "reviewer": reviewer} {
			rec := ts.call(t, route.method, route.path, token, map[string]any{})
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s %s %s = %d, want 403", name, route.method, route.path, rec.Code)
			}
		}
		if rec := ts.call(t, route.method, route.path, "", nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("anonymous %s %s = %d, want 401", route.method, route.path, rec.Code)
		}
	}
}

func TestSettingsAPIPrecedenceAndAudit(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.call(t, "PUT", "/api/v1/settings", ts.admin, map[string]any{"settings": map[string]any{
		"backup.keep": "5", "checks.workers": "4",
	}})
	if rec.Code != 200 {
		t.Fatalf("put = %d: %s", rec.Code, rec.Body.String())
	}
	resp := decode[api.SettingsResponse](t, rec)
	item := func(key string) api.SettingItem {
		for _, it := range resp.Items {
			if it.Key == key {
				return it
			}
		}
		t.Fatalf("no item %s", key)
		return api.SettingItem{}
	}
	if keep := item("backup.keep"); keep.Value != "5" || keep.Source != "database" {
		t.Fatalf("keep = %+v", keep)
	}
	if every := item("backup.every"); every.Source != "default" || every.Value != "24h" {
		t.Fatalf("every = %+v", every)
	}
	if listen := item("listen"); listen.Scope != "process" || listen.Editable {
		t.Fatalf("listen = %+v", listen)
	}
	if got := ts.server.CheckSettings(context.Background()); got.Workers != 4 {
		t.Fatalf("runner settings = %+v", got)
	}

	// Invalid values are refused as a whole, each named.
	rec = ts.call(t, "PUT", "/api/v1/settings", ts.admin, map[string]any{"settings": map[string]any{
		"backup.keep": "6", "backup.every": "5m", "listen": "0.0.0.0:9",
	}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid put = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "backup.every") || !strings.Contains(body, "process setting") {
		t.Fatalf("invalid put body = %s", body)
	}
	// null resets to the lower layer.
	rec = ts.call(t, "PUT", "/api/v1/settings", ts.admin, map[string]any{"settings": map[string]any{"backup.keep": nil}})
	if rec.Code != 200 {
		t.Fatalf("reset = %d: %s", rec.Code, rec.Body.String())
	}
	resp = decode[api.SettingsResponse](t, rec)
	if keep := item("backup.keep"); keep.Value != "14" || keep.Source != "default" {
		t.Fatalf("reset keep = %+v", keep)
	}
	audit, _ := ts.store.AuditList(context.Background(), 20, 0)
	var details []string
	for _, row := range audit {
		if row.Target == "backup.keep" {
			details = append(details, row.Action+" "+row.Detail)
		}
	}
	want := []string{`setting.reset {"after":null,"before":"5"}`, `setting.set {"after":"5","before":null}`}
	if strings.Join(details, "|") != strings.Join(want, "|") {
		t.Fatalf("audit = %v", details)
	}
}

func TestBackupAPIAndDownload(t *testing.T) {
	ts := newTestServer(t)
	rec := ts.call(t, "POST", "/api/v1/backups?wait=1", ts.admin, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("backup wait = %d: %s", rec.Code, rec.Body.String())
	}
	created := decode[api.BackupCreateResponse](t, rec)
	if created.Run == nil || created.Run.Status != "ok" || !backup.ValidName(created.Run.Name) {
		t.Fatalf("run = %+v", created.Run)
	}
	// A background backup answers 202; a second one while it holds the
	// lock is refused.
	rec = ts.call(t, "POST", "/api/v1/backups", ts.admin, nil)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("backup = %d: %s", rec.Code, rec.Body.String())
	}
	ts.server.Backups().Wait()

	rec = ts.call(t, "GET", "/api/v1/backups", ts.admin, nil)
	list := decode[api.BackupsResponse](t, rec)
	if len(list.Backups) != 2 || list.Last == nil || list.Last.Status != "ok" || list.LastOK == nil {
		t.Fatalf("backups = %+v", list)
	}
	name := created.Run.Name
	rec = ts.call(t, "GET", "/api/v1/backups/"+name, ts.admin, nil)
	if rec.Code != 200 {
		t.Fatalf("download = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="`+name+`"` {
		t.Fatalf("content-disposition = %q", got)
	}
	if rec.Header().Get("X-KNOWLEDGEBASE-SHA256") != created.Run.SHA256 || rec.Header().Get("Content-Type") != "application/vnd.sqlite3" {
		t.Fatalf("download headers = %v", rec.Header())
	}
	onDisk, err := os.ReadFile(filepath.Join(ts.backupDir, name))
	if err != nil || !bytes.Equal(onDisk, rec.Body.Bytes()) {
		t.Fatalf("downloaded bytes differ from the backup (%v)", err)
	}
	for _, bad := range []string{"kb-20990101T000000Z.sqlite", "..%2Fkb.sqlite", "knowledgebase.sqlite"} {
		if rec := ts.call(t, "GET", "/api/v1/backups/"+bad, ts.admin, nil); rec.Code != http.StatusNotFound {
			t.Fatalf("download %s = %d", bad, rec.Code)
		}
	}
	audit, _ := ts.store.AuditList(context.Background(), 50, 0)
	actions := map[string]int{}
	for _, row := range audit {
		actions[row.Action]++
	}
	if actions["backup.create"] != 2 || actions["backup.download"] != 1 {
		t.Fatalf("audit actions = %v", actions)
	}
}

func TestPersonalTokenMaintenanceAuditAttribution(t *testing.T) {
	ts := newTestServer(t)
	ctx := context.Background()
	account, err := ts.store.RegisterGitHubAccount(ctx, 777, "example-admin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleAdmin, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	plain, token, err := ts.store.CreatePersonalToken(ctx, account.ID, "maintenance",
		[]string{store.ScopeAdmin}, store.Actor{ID: account.ID, Name: account.Name})
	if err != nil {
		t.Fatal(err)
	}
	// A failing hook exercises its separate audit event, without failing the
	// backup itself.
	ts.server.backups = backup.NewManager(ts.store, ts.server.backupConfig, "exit 1", nil)
	created := ts.call(t, "POST", "/api/v1/backups?wait=1", plain, nil)
	if created.Code != http.StatusCreated {
		t.Fatalf("backup = %d", created.Code)
	}
	run := decode[api.BackupCreateResponse](t, created)
	if run.Run == nil || run.Run.Hook != store.HookFailed {
		t.Fatalf("backup did not record failed hook: %#v", run.Run)
	}
	if rec := ts.call(t, "GET", "/api/v1/backups/"+run.Run.Name, plain, nil); rec.Code != http.StatusOK {
		t.Fatalf("backup download = %d", rec.Code)
	}
	if rec := ts.call(t, "GET", "/api/v1/export", plain, nil); rec.Code != http.StatusOK {
		t.Fatalf("export = %d", rec.Code)
	}

	source := newTestServer(t)
	source.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "imported-note", "Imported note", "12345")
	input := exportBody(t, source)
	req := httptest.NewRequest("POST", "/api/v1/import", bytes.NewReader(input))
	req.Header.Set("Authorization", "Bearer "+plain)
	req.Header.Set("Content-Type", "application/x-ndjson")
	imported := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(imported, req)
	if imported.Code != http.StatusOK {
		t.Fatalf("import = %d: %s", imported.Code, imported.Body.String())
	}
	report := decode[api.ImportResponse](t, imported)
	if !report.Applied || len(report.Changes) != 1 {
		t.Fatalf("import report = %#v", report)
	}
	change, err := ts.store.Change(ctx, report.Changes[0])
	if err != nil || change.Author.ID != account.ID || change.Author.CredentialID != token.ID ||
		change.Reviewer == nil || change.Reviewer.ID != account.ID || change.Reviewer.CredentialID != token.ID {
		t.Fatalf("import change has incorrect attribution: %#v, %v", change, err)
	}

	audit := ts.call(t, "GET", "/api/v1/audit?limit=100", plain, nil)
	if audit.Code != http.StatusOK {
		t.Fatalf("audit = %d", audit.Code)
	}
	entries := decode[api.AuditResponse](t, audit).Entries
	want := map[string]bool{
		"backup.create": false, "backup.hook": false, "backup.download": false,
		"export": false, "import.apply": false, "change.apply": false,
	}
	for _, entry := range entries {
		if _, ok := want[entry.Action]; ok && entry.ActorID == account.ID && entry.CredentialID == token.ID {
			want[entry.Action] = true
		}
	}
	for action, found := range want {
		if !found {
			t.Errorf("%s audit lacks account and credential attribution", action)
		}
	}
	if strings.Contains(audit.Body.String(), plain) {
		t.Fatal("audit output exposed a personal token")
	}
}

func TestBackupAPIBusy(t *testing.T) {
	ts := newTestServer(t)
	// A post-backup command that waits for a flag file holds the backup lock
	// for as long as the test needs.
	flag := filepath.Join(t.TempDir(), "release")
	ts.server.backups = backup.NewManager(ts.store, ts.server.backupConfig,
		`while [ ! -f "`+flag+`" ]; do sleep 0.02; done`, nil)
	if rec := ts.call(t, "POST", "/api/v1/backups", ts.admin, nil); rec.Code != http.StatusAccepted {
		t.Fatalf("first backup = %d: %s", rec.Code, rec.Body.String())
	}
	defer ts.server.Backups().Wait()
	defer os.WriteFile(flag, nil, 0o600)
	rec := ts.call(t, "POST", "/api/v1/backups", ts.admin, nil)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"busy"`) {
		t.Fatalf("second backup = %d: %s", rec.Code, rec.Body.String())
	}
	list := decode[api.BackupsResponse](t, ts.call(t, "GET", "/api/v1/backups", ts.admin, nil))
	if list.Running == nil || list.Running.Trigger != backup.TriggerManual {
		t.Fatalf("running = %+v", list.Running)
	}
}

func exportBody(t *testing.T, ts *testServer) []byte {
	t.Helper()
	rec := ts.call(t, "GET", "/api/v1/export", ts.admin, nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("export = %d %s", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.HasPrefix(rec.Header().Get("Content-Disposition"), `attachment; filename="kb-export-`) {
		t.Fatalf("content-disposition = %q", rec.Header().Get("Content-Disposition"))
	}
	return rec.Body.Bytes()
}

func importCall(t *testing.T, ts *testServer, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+ts.admin)
	req.Header.Set("Content-Type", "application/x-ndjson")
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	return rec
}

func TestExportImportAPI(t *testing.T) {
	src := newTestServer(t)
	src.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "reflected-xss", "Reflected XSS", "12345")
	src.addEntry(t, "kb_01arz3ndektsv4rrffq69g5faw", "smb-signing", "SMB signing", "67890")
	data := exportBody(t, src)
	if strings.Contains(string(data), src.admin) || strings.Contains(string(data), "tok_") {
		t.Fatal("export carries tokens")
	}
	audit, _ := src.store.AuditList(context.Background(), 1, 0)
	if len(audit) != 1 || audit[0].Action != "export" {
		t.Fatalf("export audit = %+v", audit)
	}

	dst := newTestServer(t)
	rec := importCall(t, dst, "/api/v1/import?dry_run=1", data)
	if rec.Code != 200 {
		t.Fatalf("dry run = %d: %s", rec.Code, rec.Body.String())
	}
	report := decode[api.ImportResponse](t, rec)
	if !report.OK || report.Applied || report.EntriesCreated != 2 || report.Header == nil {
		t.Fatalf("dry run report = %+v", report)
	}
	if _, err := dst.store.Entry(context.Background(), "reflected-xss"); err == nil {
		t.Fatal("dry run wrote an entry")
	}
	rec = importCall(t, dst, "/api/v1/import", data)
	if rec.Code != 200 {
		t.Fatalf("import = %d: %s", rec.Code, rec.Body.String())
	}
	report = decode[api.ImportResponse](t, rec)
	if !report.Applied || len(report.Changes) != 1 || len(report.TypesUnchanged) == 0 {
		t.Fatalf("import report = %+v", report)
	}
	a, _ := src.store.Entry(context.Background(), "reflected-xss")
	b, err := dst.store.Entry(context.Background(), "reflected-xss")
	if err != nil || a.Rev != b.Rev || a.ID != b.ID {
		t.Fatalf("imported entry = %+v %v", b, err)
	}
	// The imported change is applied, approved by the admin and marked.
	change := decode[api.ChangeDetailResponse](t, dst.call(t, "GET", "/api/v1/changes/"+report.Changes[0], dst.admin, nil)).Change
	if change.Status != domain.ChangeApplied || change.Reviewer == nil || change.Extra[store.ImportMember] == nil {
		t.Fatalf("import change = %+v", change)
	}
	// Sync carries the imported entries to clients.
	sync := decode[api.SyncResponse](t, dst.call(t, "GET", "/api/v1/sync", dst.client, nil))
	if len(sync.Entries) != 2 {
		t.Fatalf("sync entries = %d", len(sync.Entries))
	}

	// The same export again conflicts and writes nothing.
	rec = importCall(t, dst, "/api/v1/import", data)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"exists"`) {
		t.Fatalf("conflicting import = %d: %s", rec.Code, rec.Body.String())
	}
	rec = importCall(t, dst, "/api/v1/import?dry_run=1", data)
	report = decode[api.ImportResponse](t, rec)
	if rec.Code != 200 || report.OK || len(report.Problems) != 2 {
		t.Fatalf("conflict dry run = %d %+v", rec.Code, report)
	}
	// A malformed stream is refused with its lines.
	bad := []byte(strings.SplitN(string(data), "\n", 2)[0] + "\nnot json\n")
	rec = importCall(t, dst, "/api/v1/import", bad)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `"line":2`) {
		t.Fatalf("malformed import = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestImportAPIBodyLimit(t *testing.T) {
	ts := newTestServer(t)
	ts.server.cfg.Limits.RequestBody = 1024
	rec := importCall(t, ts, "/api/v1/import", bytes.Repeat([]byte("x"), 4096))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized import = %d: %s", rec.Code, rec.Body.String())
	}
}

func multipartForm(t *testing.T, fields map[string]string, file string, content []byte) (string, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for key, value := range fields {
		if err := w.WriteField(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if file != "" {
		part, err := w.CreateFormFile("export", file)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return w.FormDataContentType(), &buf
}

func uiUpload(t *testing.T, ts *testServer, session, csrf *http.Cookie, name string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	contentType, body := multipartForm(t, map[string]string{"_csrf": csrf.Value, "_ui": "1"}, name, content)
	req := httptest.NewRequest("POST", "/admin/import", body)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "text/html")
	req.AddCookie(session)
	req.AddCookie(csrf)
	rec := httptest.NewRecorder()
	ts.server.Handler().ServeHTTP(rec, req)
	return rec
}

func TestUIImportDryRunAndConfirm(t *testing.T) {
	src := newTestServer(t)
	src.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "reflected-xss", "Reflected XSS", "12345")
	data := exportBody(t, src)

	dst := seededUIServer(t)
	session, csrf := uiLogin(t, dst, dst.admin)
	if rec := uiCall(t, dst, "GET", "/admin/import", session, csrf, nil, nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), `enctype="multipart/form-data"`) {
		t.Fatalf("import page = %d", rec.Code)
	}
	rec := uiUpload(t, dst, session, csrf, "export.jsonl", data)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Dry run of export.jsonl") {
		t.Fatalf("dry run page = %d: %s", rec.Code, rec.Body.String())
	}
	page := rec.Body.String()
	stage := formValue(t, page, "stage")
	sum := formValue(t, page, "sha256")
	if _, err := dst.store.Entry(context.Background(), "reflected-xss"); err == nil {
		t.Fatal("dry run wrote an entry")
	}
	// Another admin token cannot confirm someone else's upload.
	otherPlain, _, err := dst.store.CreateToken(context.Background(), "other-admin", "admin", nil, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	otherSession, otherCSRF := uiLogin(t, dst, otherPlain)
	if rec := uiCall(t, dst, "POST", "/admin/import/confirm", otherSession, otherCSRF, url.Values{"_csrf": {otherCSRF.Value}, "stage": {stage}, "sha256": {sum}}, nil); rec.Code != http.StatusConflict {
		t.Fatalf("confirm by another token = %d", rec.Code)
	}
	rec = uiCall(t, dst, "POST", "/admin/import/confirm", session, csrf, url.Values{"_csrf": {csrf.Value}, "stage": {stage}, "sha256": {sum}}, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Imported") {
		t.Fatalf("confirm = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := dst.store.Entry(context.Background(), "reflected-xss"); err != nil {
		t.Fatalf("confirmed import did not write: %v", err)
	}
	// The staged upload is used up.
	if rec := uiCall(t, dst, "POST", "/admin/import/confirm", session, csrf, url.Values{"_csrf": {csrf.Value}, "stage": {stage}, "sha256": {sum}}, nil); rec.Code != http.StatusConflict {
		t.Fatalf("second confirm = %d", rec.Code)
	}
	// A conflicting upload shows its problems and offers no confirm button.
	rec = uiUpload(t, dst, session, csrf, "export.jsonl", data)
	if rec.Code != http.StatusUnprocessableEntity || strings.Contains(rec.Body.String(), `name="stage"`) || !strings.Contains(rec.Body.String(), "already exists") {
		t.Fatalf("conflicting upload = %d: %s", rec.Code, rec.Body.String())
	}
	// The upload form needs CSRF like every other form.
	contentType, body := multipartForm(t, map[string]string{"_ui": "1"}, "export.jsonl", data)
	req := httptest.NewRequest("POST", "/admin/import", body)
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "text/html")
	req.AddCookie(session)
	req.AddCookie(csrf)
	missing := httptest.NewRecorder()
	dst.server.Handler().ServeHTTP(missing, req)
	if missing.Code != http.StatusForbidden {
		t.Fatalf("upload without csrf = %d", missing.Code)
	}
}

func formValue(t *testing.T, page, name string) string {
	t.Helper()
	marker := `name="` + name + `" value="`
	i := strings.Index(page, marker)
	if i < 0 {
		t.Fatalf("no %s field in the page", name)
	}
	rest := page[i+len(marker):]
	return rest[:strings.Index(rest, `"`)]
}

func TestUISettingsSaveOnlyChangedValues(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	rec := uiCall(t, ts, "GET", "/admin/settings", session, csrf, nil, nil)
	if rec.Code != 200 {
		t.Fatalf("settings page = %d", rec.Code)
	}
	page := rec.Body.String()
	for _, want := range []string{`name="backup.every"`, `name="checks.workers"`, "Back up now", "Post-backup command", "Limits", `action="/admin/backups"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("settings page lacks %q", want)
		}
	}
	form := url.Values{
		"_csrf": {csrf.Value}, "_ui": {"1"},
		"keys":                 {"backup.enabled", "backup.dir", "backup.every", "backup.keep", "backup.on_start", "checks.workers", "checks.timeout", "checks.change_budget"},
		"backup.enabled":       {"true"},
		"backup.dir":           {ts.backupDir},
		"backup.every":         {"24h"},
		"backup.keep":          {"7"},
		"checks.workers":       {"2"},
		"checks.timeout":       {"120s"},
		"checks.change_budget": {"10m"},
	}
	rec = uiCall(t, ts, "POST", "/admin/settings", session, csrf, form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save = %d: %s", rec.Code, rec.Body.String())
	}
	stored, _ := ts.store.Settings(context.Background())
	// Only keep changed (7); on_start was unchecked but is already false.
	if stored["backup.keep"] != "7" || len(stored) != 2 { // checks.global_set from the fixture
		t.Fatalf("stored settings = %v", stored)
	}
	// Invalid input is refused, kept in the form and marked.
	form.Set("backup.every", "10m")
	form.Set("backup.keep", "9")
	rec = uiCall(t, ts, "POST", "/admin/settings", session, csrf, form, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), `value="10m"`) || !strings.Contains(rec.Body.String(), `aria-invalid="true"`) {
		t.Fatalf("invalid save = %d: %s", rec.Code, rec.Body.String())
	}
	if stored, _ := ts.store.Settings(context.Background()); stored["backup.keep"] != "7" {
		t.Fatal("an invalid save wrote another field")
	}
	// Reset deletes the database value.
	form.Set("backup.every", "24h")
	form.Set("reset", "backup.keep")
	rec = uiCall(t, ts, "POST", "/admin/settings", session, csrf, form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("reset = %d", rec.Code)
	}
	if stored, _ := ts.store.Settings(context.Background()); stored["backup.keep"] != "" {
		t.Fatalf("reset left %v", stored)
	}
}

func TestUIBackupNowStatusAndDownload(t *testing.T) {
	ts := seededUIServer(t)
	session, csrf := uiLogin(t, ts, ts.admin)
	rec := uiCall(t, ts, "POST", "/admin/backups", session, csrf, url.Values{"_csrf": {csrf.Value}, "_ui": {"1"}}, nil)
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "Backup+started") {
		t.Fatalf("back up now = %d %s", rec.Code, rec.Header().Get("Location"))
	}
	ts.server.Backups().Wait()
	rec = uiCall(t, ts, "GET", "/admin/backups/status", session, csrf, nil, map[string]string{"HX-Request": "true"})
	if rec.Code != 200 || rec.Header().Get("HX-Refresh") != "true" || strings.Contains(rec.Body.String(), "<!doctype") {
		t.Fatalf("status fragment = %d %v", rec.Code, rec.Header())
	}
	list, err := backup.List(ts.backupDir)
	if err != nil || len(list) != 1 {
		t.Fatalf("backups = %v %v", list, err)
	}
	rec = uiCall(t, ts, "GET", "/admin/settings", session, csrf, nil, nil)
	if !strings.Contains(rec.Body.String(), "/admin/backups/"+list[0].Name) {
		t.Fatal("settings page does not link the backup")
	}
	rec = uiCall(t, ts, "GET", "/admin/backups/"+list[0].Name, session, csrf, nil, nil)
	if rec.Code != 200 || rec.Header().Get("Content-Disposition") == "" {
		t.Fatalf("ui download = %d", rec.Code)
	}
	rec = uiCall(t, ts, "GET", "/admin", session, csrf, nil, nil)
	if !strings.Contains(rec.Body.String(), "Last backup") {
		t.Fatal("dashboard lacks the backup stat")
	}

	// A reviewer can neither download nor start a backup.
	reviewer := reviewToken(t, ts)
	rs, rc := uiLogin(t, ts, reviewer)
	if rec := uiCall(t, ts, "GET", "/admin/backups/"+list[0].Name, rs, rc, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("reviewer download = %d", rec.Code)
	}
	if rec := uiCall(t, ts, "POST", "/admin/backups", rs, rc, url.Values{"_csrf": {rc.Value}}, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("reviewer back up now = %d", rec.Code)
	}
	for _, path := range []string{"/admin/export", "/admin/export/download", "/admin/import", "/admin/backups/status"} {
		if rec := uiCall(t, ts, "GET", path, rs, rc, nil, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("reviewer %s = %d", path, rec.Code)
		}
	}
}

func TestUIExportPageAndDownload(t *testing.T) {
	ts := seededUIServer(t)
	ts.addEntry(t, "kb_01arz3ndektsv4rrffq69g5fav", "reflected-xss", "Reflected XSS", "12345")
	session, csrf := uiLogin(t, ts, ts.admin)
	rec := uiCall(t, ts, "GET", "/admin/export", session, csrf, nil, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Download export") {
		t.Fatalf("export page = %d", rec.Code)
	}
	rec = uiCall(t, ts, "GET", "/admin/export/download", session, csrf, nil, nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Body.String(), `{"kind":"kb-export"`) {
		t.Fatalf("export download = %d %.60s", rec.Code, rec.Body.String())
	}
	lines := strings.Count(rec.Body.String(), "\n")
	counts, _ := ts.store.Counts(context.Background())
	if lines != 1+counts.Types+counts.Keys+counts.Entries {
		t.Fatalf("export has %d lines for %+v", lines, counts)
	}
}

func TestBackupFailureBanner(t *testing.T) {
	ts := seededUIServer(t)
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := ts.call(t, "PUT", "/api/v1/settings", ts.admin, map[string]any{"settings": map[string]any{"backup.dir": filepath.Join(blocker, "sub")}}); rec.Code != 200 {
		t.Fatalf("set dir = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := ts.call(t, "POST", "/api/v1/backups?wait=1", ts.admin, nil); rec.Code != http.StatusInternalServerError {
		t.Fatalf("failing backup = %d: %s", rec.Code, rec.Body.String())
	}
	session, csrf := uiLogin(t, ts, ts.admin)
	rec := uiCall(t, ts, "GET", "/admin/entries", session, csrf, nil, nil)
	if !strings.Contains(rec.Body.String(), "The last backup failed") {
		t.Fatal("admin pages lack the failed-backup banner")
	}
	reviewer := reviewToken(t, ts)
	rs, rc := uiLogin(t, ts, reviewer)
	rec = uiCall(t, ts, "GET", "/admin/entries", rs, rc, nil, nil)
	if strings.Contains(rec.Body.String(), "The last backup failed") {
		t.Fatal("a reviewer sees backup banners")
	}
	if _, err := os.Stat(filepath.Join(blocker, "sub")); err == nil {
		t.Fatal("a failed backup created its directory")
	}
}
