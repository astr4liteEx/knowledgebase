package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/backup"
	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/settings"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/internal/transfer"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

// Long transfers outlive the server's default deadlines: a backup download,
// an export or an import upload can take minutes on a slow tailnet.
const (
	transferWriteDeadline = time.Hour
	transferReadDeadline  = 10 * time.Minute
	backupWaitDeadline    = 30 * time.Minute
)

func extendWriteDeadline(w http.ResponseWriter, d time.Duration) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d))
}

func extendReadDeadline(w http.ResponseWriter, d time.Duration) {
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(d))
}

// backupConfig reads the backup schedule from the effective settings.
func (s *Server) backupConfig(ctx context.Context) (backup.Config, error) {
	snap, err := s.settings.Snapshot(ctx)
	if err != nil {
		return backup.Config{}, err
	}
	return backupConfigFrom(snap), nil
}

func backupConfigFrom(snap *settings.Snapshot) backup.Config {
	return backup.Config{
		Enabled: snap.Bool(settings.BackupEnabled), Dir: snap.String(settings.BackupDir),
		Every: snap.Duration(settings.BackupEvery), Keep: snap.Int(settings.BackupKeep),
		OnStart: snap.Bool(settings.BackupOnStart),
	}
}

// CheckSettings reads the check runner's settings: parallel checks, the
// default per-check timeout and the change budget.
func (s *Server) CheckSettings(ctx context.Context) check.Settings {
	snap, err := s.settings.Snapshot(ctx)
	if err != nil {
		return check.DefaultSettings()
	}
	return snap.Checks()
}

func (s *Server) newRunner() *check.Runner {
	runner := check.NewRunner(s.store, s.renderer)
	runner.Defaults = s.CheckSettings
	runner.Disabled = s.cfg.Checks.Disabled
	return runner
}

// --- settings -----------------------------------------------------------

func settingsResponse(snap *settings.Snapshot) api.SettingsResponse {
	out := api.SettingsResponse{Settings: snap.Values(), Items: make([]api.SettingItem, 0, len(snap.Items))}
	for _, item := range snap.Items {
		out.Items = append(out.Items, api.SettingItem{
			Key: item.Key, Value: item.Value, Default: item.Default, Source: string(item.Source),
			Scope: item.Scope, Kind: string(item.Kind), Group: item.Group, Title: item.Title,
			Description: item.Description, Editable: item.Editable, Restart: item.Restart,
		})
	}
	return out
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	snap, err := s.settings.Snapshot(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, settingsResponse(snap))
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req api.SettingsWriteRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if req.Settings == nil {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "settings is required", nil)
		return
	}
	snap, err := s.updateSettings(r.Context(), req.Settings, s.actor(r))
	if err != nil {
		var fields settings.FieldErrors
		if errors.As(err, &fields) {
			writeError(w, r, http.StatusBadRequest, api.CodeInput, "invalid settings", fieldProblems(fields))
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, settingsResponse(snap))
}

// updateSettings writes settings and wakes the backup scheduler when the
// schedule changed.
func (s *Server) updateSettings(ctx context.Context, changes map[string]*string, actor store.Actor) (*settings.Snapshot, error) {
	snap, err := s.settings.Update(ctx, changes, actor)
	if err != nil {
		return nil, err
	}
	for key := range changes {
		if strings.HasPrefix(key, "backup.") {
			s.backups.Reschedule()
			break
		}
	}
	s.banners.reset()
	return snap, nil
}

func fieldProblems(fields settings.FieldErrors) []domain.Problem {
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]domain.Problem, 0, len(keys))
	for _, key := range keys {
		out = append(out, domain.NewProblem(domain.RuleInput, "%s %s", key, fields[key]))
	}
	return out
}

// --- backups ------------------------------------------------------------

func runView(run *store.BackupRun) *api.BackupRunView {
	if run == nil {
		return nil
	}
	return &api.BackupRunView{
		Trigger: run.Trigger, Status: run.Status, Name: run.Name, Bytes: run.Bytes, SHA256: run.SHA256,
		Error: run.Error, Pruned: run.Pruned, Hook: run.Hook, HookOutput: run.HookOutput,
		HookError: run.HookError, StartedAt: run.StartedAt, FinishedAt: run.FinishedAt,
	}
}

func backupsResponse(o *backup.Overview) api.BackupsResponse {
	out := api.BackupsResponse{
		Schedule: api.BackupScheduleView{
			Enabled: o.Config.Enabled, Dir: o.Config.Dir, Every: backup.FormatDuration(o.Config.Every),
			Keep: o.Config.Keep, OnStart: o.Config.OnStart, After: o.After,
		},
		Last: runView(o.Last), LastOK: runView(o.LastOK),
		Backups: make([]api.BackupView, 0, len(o.Backups)), Warnings: o.Warnings,
	}
	if o.Running != nil {
		out.Running = &api.BackupRunningView{Trigger: o.Running.Trigger, Since: o.Running.Since.UTC().Format(time.RFC3339)}
	}
	if o.Next != nil {
		out.Next = o.Next.UTC().Format(time.RFC3339)
	}
	for _, info := range o.Backups {
		out.Backups = append(out.Backups, api.BackupView{
			Name: info.Name, Kind: info.Kind, Time: info.Time.UTC().Format(time.RFC3339),
			Bytes: info.Bytes, SHA256: info.SHA256, FromSchema: info.FromSchema, ToSchema: info.ToSchema,
		})
	}
	return out
}

func (s *Server) handleBackups(w http.ResponseWriter, r *http.Request) {
	overview, err := s.backups.Overview(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, backupsResponse(overview))
}

// handleCreateBackup starts a backup in the background (202), or with
// ?wait=1 takes it and answers with the run (201, or 500 when it failed).
func (s *Server) handleCreateBackup(w http.ResponseWriter, r *http.Request) {
	if queryFlag(r, "wait") {
		extendWriteDeadline(w, backupWaitDeadline)
		run, err := s.backups.Run(r.Context(), backup.TriggerManual, s.actor(r))
		if errors.Is(err, backup.ErrBusy) {
			writeError(w, r, http.StatusConflict, api.CodeBusy, "a backup is already running", nil)
			return
		}
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		s.banners.reset()
		if run.Status != store.BackupOK {
			writeError(w, r, http.StatusInternalServerError, api.CodeServer, "backup failed: "+run.Error, nil)
			return
		}
		writeJSON(w, http.StatusCreated, api.BackupCreateResponse{Started: true, Run: runView(&run)})
		return
	}
	if err := s.backups.Trigger(backup.TriggerManual, s.actor(r)); err != nil {
		if errors.Is(err, backup.ErrBusy) {
			writeError(w, r, http.StatusConflict, api.CodeBusy, "a backup is already running", nil)
			return
		}
		s.writeStoreError(w, r, err)
		return
	}
	s.banners.reset()
	writeJSON(w, http.StatusAccepted, api.BackupCreateResponse{Started: true})
}

func queryFlag(r *http.Request, name string) bool {
	switch strings.ToLower(r.URL.Query().Get(name)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func (s *Server) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	s.serveBackup(w, r, r.PathValue("name"), false)
}

// serveBackup sends one backup file to an admin. The name must be a backup
// name in the configured directory; the download is audited.
func (s *Server) serveBackup(w http.ResponseWriter, r *http.Request, name string, ui bool) {
	notFound := func() {
		if ui {
			s.renderUIError(w, r, http.StatusNotFound, "Backup not found", "There is no backup with that name in the backup directory.")
			return
		}
		writeError(w, r, http.StatusNotFound, api.CodeExists, "backup not found", nil)
	}
	cfg, err := s.backupConfig(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	info, err := backup.Find(cfg.Dir, name)
	if err != nil {
		notFound()
		return
	}
	file, err := os.Open(info.Path)
	if err != nil {
		notFound()
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		notFound()
		return
	}
	actor := s.actor(r)
	_ = s.store.AppendAudit(r.Context(), store.AuditEntry{
		ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID, Action: "backup.download",
		Target: info.Name, RequestID: requestID(r),
	})
	extendWriteDeadline(w, transferWriteDeadline)
	w.Header().Set("Content-Type", "application/vnd.sqlite3")
	w.Header().Set("Content-Disposition", `attachment; filename="`+info.Name+`"`)
	if info.SHA256 != "" {
		w.Header().Set("X-KNOWLEDGEBASE-SHA256", info.SHA256)
	}
	http.ServeContent(w, r, "", stat.ModTime(), file)
}

// --- export -------------------------------------------------------------

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) { s.serveExport(w, r) }

// serveExport streams the JSONL export as an attachment and audits it. An
// error after the first bytes cuts the stream; the header's counts let an
// importer notice.
func (s *Server) serveExport(w http.ResponseWriter, r *http.Request) {
	now := s.clock().UTC()
	extendWriteDeadline(w, transferWriteDeadline)
	w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="kb-export-`+now.Format("20060102T150405Z")+`.jsonl"`)
	cw := &countingWriter{w: w}
	header, err := transfer.Export(r.Context(), s.store, cw, now, version.Get())
	if err != nil {
		s.log.Error("export failed", "request_id", requestID(r), "bytes", cw.n, "error", err)
		if cw.n == 0 {
			w.Header().Del("Content-Disposition")
			writeError(w, r, http.StatusInternalServerError, api.CodeServer, "export failed", nil)
		}
		return
	}
	detail, _ := json.Marshal(map[string]any{"cursor": header.Cursor, "counts": header.Counts})
	actor := s.actor(r)
	_ = s.store.AppendAudit(r.Context(), store.AuditEntry{
		ActorID: actor.ID, ActorName: actor.Name, CredentialID: actor.CredentialID, Action: "export",
		Target: header.ExportedAt, Detail: string(detail), RequestID: requestID(r),
	})
}

// --- import -------------------------------------------------------------

// importReport runs a parsed export through the store: a dry run or the
// import itself. The parse problems come first.
func (s *Server) importReport(ctx context.Context, bundle *store.ImportBundle, header *domain.ExportHeader, parsed domain.Problems, dryRun bool, actor store.Actor) (api.ImportResponse, error) {
	report := api.ImportResponse{
		DryRun: dryRun, Header: header, TypesCreated: []string{}, TypesUnchanged: []string{},
		KeysCreated: []string{}, KeysUnchanged: []string{}, Changes: []string{}, Problems: []domain.Problem{},
	}
	report.Problems = append(report.Problems, parsed...)
	if parsed.HasErrors() || header == nil {
		return report, nil
	}
	source, _ := json.Marshal(header)
	result, err := s.store.Import(ctx, bundle, store.ImportOptions{
		DryRun: dryRun, Actor: actor, Message: importMessage(header), Source: source,
	})
	if err != nil {
		return report, err
	}
	report.Applied = result.Applied
	report.ImportID = result.ImportID
	report.TypesCreated, report.TypesUnchanged = result.TypesCreated, result.TypesUnchanged
	report.KeysCreated, report.KeysUnchanged = result.KeysCreated, result.KeysUnchanged
	report.EntriesCreated, report.ChangeCount, report.Changes = result.EntriesCreated, result.ChangeCount, result.Changes
	report.Problems = append(report.Problems, result.Problems...)
	report.OK = !domain.Problems(report.Problems).HasErrors()
	return report, nil
}

func importMessage(h *domain.ExportHeader) string {
	return fmt.Sprintf("Import %d entries from a knowledgebase %s export of %s", h.Counts.Entries, h.Server.Version, h.ExportedAt)
}

// importStatus maps a refused import's problems to an HTTP status and code:
// conflicts are 409, oversized records 413, invalid records 422.
func importStatus(problems domain.Problems) (int, string) {
	for _, prob := range problems.Errors() {
		switch prob.Rule {
		case domain.RuleExists:
			return http.StatusConflict, api.CodeExists
		case domain.RuleSlug:
			return http.StatusConflict, api.CodeSlug
		}
	}
	for _, prob := range problems.Errors() {
		if prob.Rule == domain.RuleLimit {
			return http.StatusRequestEntityTooLarge, api.CodeLimit
		}
	}
	return http.StatusUnprocessableEntity, api.CodeSchema
}

// handleImport reads a JSONL export from the body. ?dry_run=1 answers 200
// with what the import would do, problems included. Otherwise the import
// applies all or nothing: 200 with the report, or the error envelope with
// every problem.
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request) {
	dryRun := queryFlag(r, "dry_run")
	extendReadDeadline(w, transferReadDeadline)
	body := http.MaxBytesReader(w, r.Body, s.cfg.RequestBodyLimit())
	bundle, header, parsed, err := transfer.Read(body, "request")
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, r, http.StatusRequestEntityTooLarge, api.CodeLimit, "import body is larger than the request limit; use knowledgebase-server import for large exports", nil)
			return
		}
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "could not read the import body", nil)
		return
	}
	report, err := s.importReport(r.Context(), bundle, header, parsed, dryRun, s.actor(r))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if dryRun || report.OK {
		writeJSON(w, http.StatusOK, report)
		return
	}
	problems := domain.Problems(report.Problems)
	status, code := importStatus(problems)
	writeError(w, r, status, code, "import refused: "+problems.Error(), report.Problems)
}
