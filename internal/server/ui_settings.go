package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/backup"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/settings"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/internal/transfer"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

// --- banners ------------------------------------------------------------

// bannerTTL is how long the shell's banner checks are reused. They touch the
// database, so a page load must not run them every time.
const bannerTTL = 30 * time.Second

type bannerCache struct {
	mu     sync.Mutex
	at     time.Time
	all    []string
	admins []string
}

func (c *bannerCache) reset() {
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}

// pageBanners returns the shell's warnings: a read-only database or a
// migration pending for everyone, and backup warnings for admins.
func (s *Server) pageBanners(ctx context.Context, admin bool) []string {
	s.banners.mu.Lock()
	defer s.banners.mu.Unlock()
	if s.banners.at.IsZero() || time.Since(s.banners.at) > bannerTTL {
		s.banners.all, s.banners.admins = nil, nil
		if err := s.store.Writable(ctx); err != nil {
			s.banners.all = append(s.banners.all, "The database is read-only: changes, settings and tokens cannot be saved. Check the data volume and its permissions.")
		}
		if err := s.store.Health(ctx); errors.Is(err, store.ErrSchemaBehind) {
			s.banners.all = append(s.banners.all, "A database migration is pending. Restart knowledgebase-server to migrate; it takes a pre-migration backup first.")
		}
		if s.cfg.Checks.Disabled {
			s.banners.all = append(s.banners.all, "Policy checks are disabled in this deployment: changes pass structural validation and record one skipped check.")
		}
		if overview, err := s.backups.Overview(ctx); err == nil {
			s.banners.admins = append(s.banners.admins, overview.Warnings...)
		}
		s.banners.at = time.Now()
	}
	out := append([]string(nil), s.banners.all...)
	if admin {
		out = append(out, s.banners.admins...)
	}
	return out
}

// --- settings page ------------------------------------------------------

type settingField struct {
	settings.Item
	Input string
	Error string
	Below string
	Unit  string
}

type limitRow struct {
	Name  string
	Value string
	Note  string
}

type settingsData struct {
	Version    string
	API        int
	Schema     int
	DBPath     string
	DBBytes    int64
	FTS        bool
	Server     []settings.Item
	Backups    []settingField
	Checks     []settingField
	Review     []settingField
	GlobalSet  settings.Item
	After      settings.Item
	Backup     *backup.Overview
	BackupList []backupRow
	Limits     []limitRow
	Error      string
	Errors     bool
}

type backupRow struct {
	backup.Info
	Short string
}

func (s *Server) settingsData(ctx context.Context, submitted map[string]string, fieldErrors settings.FieldErrors) (settingsData, error) {
	snap, err := s.settings.Snapshot(ctx)
	if err != nil {
		return settingsData{}, err
	}
	data := settingsData{
		Version: version.Get(), API: transfer.API, Schema: domain.SchemaVersion,
		DBPath: s.cfg.DBPath(), FTS: s.store.FTS(), Errors: len(fieldErrors) > 0,
	}
	if info, err := os.Stat(s.cfg.DBPath()); err == nil {
		data.DBBytes = info.Size()
	}
	field := func(item settings.Item) settingField {
		f := settingField{Item: item, Input: item.Value}
		if value, ok := submitted[item.Key]; ok {
			f.Input = value
		}
		f.Error = fieldErrors[item.Key]
		if item.Below != nil {
			f.Below = item.Below.Value + " (" + string(item.Below.Source) + ")"
		}
		return f
	}
	for _, item := range snap.Items {
		switch {
		case item.Scope == settings.ScopeProcess && item.Key == "backup.after":
			data.After = item
		case item.Scope == settings.ScopeProcess:
			data.Server = append(data.Server, item)
		case item.Key == settings.ChecksGlobalSet:
			data.GlobalSet = item
		case item.Group == "backups":
			data.Backups = append(data.Backups, field(item))
		case item.Group == "checks":
			data.Checks = append(data.Checks, field(item))
		case item.Group == "review":
			data.Review = append(data.Review, field(item))
		}
	}
	overview, err := s.backups.Overview(ctx)
	if err != nil {
		return data, err
	}
	data.Backup = overview
	for _, info := range overview.Backups {
		row := backupRow{Info: info}
		if len(info.SHA256) >= 12 {
			row.Short = info.SHA256[:12]
		}
		data.BackupList = append(data.BackupList, row)
	}
	data.Limits = []limitRow{
		{"API request body", humanBytes(s.cfg.RequestBodyLimit()), "limits.request_body in the configuration file; an import upload must fit"},
		{"Check output", humanBytes(domain.MaxCheckOutputBytes), "per stream; fixed in v1"},
		{"Render output", humanBytes(4 * 1024 * 1024), "fixed in v1"},
		{"Record line", humanBytes(transfer.MaxLine), "fixed in v1"},
		{"Change", fmt.Sprintf("%d ops, %s", domain.MaxChangeOps, humanBytes(domain.MaxChangeBytes)), "fixed in v1"},
		{"Entry content", humanBytes(domain.MaxContentBytes), "fixed in v1"},
		{"Key values", fmt.Sprintf("%d per key, %d characters each", domain.MaxKeyValues, domain.MaxKeyValueChars), "fixed in v1"},
	}
	return data, nil
}

func (s *Server) handleUISettings(w http.ResponseWriter, r *http.Request) {
	data, err := s.settingsData(r.Context(), nil, nil)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Settings unavailable", err.Error())
		return
	}
	page := s.newUIPage(r, "Settings", "settings")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "settings", page)
}

// handleUISettingsSave stores the application settings the form names in
// "keys". Only a value that differs from the effective one is written, so
// saving the form does not copy file values into the database; "reset"
// deletes a database value.
func (s *Server) handleUISettingsSave(w http.ResponseWriter, r *http.Request) {
	snap, err := s.settings.Snapshot(r.Context())
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Settings unavailable", err.Error())
		return
	}
	reset := map[string]bool{}
	for _, key := range r.Form["reset"] {
		reset[key] = true
	}
	changes := map[string]*string{}
	submitted := map[string]string{}
	for _, key := range r.Form["keys"] {
		item, ok := snap.Get(key)
		if !ok || !item.Editable {
			continue
		}
		if reset[key] {
			if item.Source == settings.SourceDatabase {
				changes[key] = nil
			}
			continue
		}
		value := strings.TrimSpace(r.FormValue(key))
		if item.Kind == settings.KindBool {
			value = strconv.FormatBool(value != "")
		}
		submitted[key] = value
		if value != item.Value {
			v := value
			changes[key] = &v
		}
	}
	if len(changes) > 0 {
		if _, err := s.updateSettings(r.Context(), changes, s.actor(r)); err != nil {
			var fields settings.FieldErrors
			if !errors.As(err, &fields) {
				s.renderUIError(w, r, http.StatusInternalServerError, "Settings not saved", err.Error())
				return
			}
			data, derr := s.settingsData(r.Context(), submitted, fields)
			if derr != nil {
				s.renderUIError(w, r, http.StatusInternalServerError, "Settings unavailable", derr.Error())
				return
			}
			data.Error = "The settings were not saved. Fix the marked fields."
			page := s.newUIPage(r, "Settings", "settings")
			page.Data = data
			s.renderUI(w, r, http.StatusUnprocessableEntity, "settings", page)
			return
		}
	}
	notice := "Settings+saved"
	if len(changes) == 0 {
		notice = "Nothing+changed"
	}
	http.Redirect(w, r, "/admin/settings?notice="+notice, http.StatusSeeOther)
}

func (s *Server) handleUISettingsChecks(w http.ResponseWriter, r *http.Request) {
	value := formTrim(r, "global_set")
	if value == "" {
		value = "baseline"
	}
	if _, err := s.updateSettings(r.Context(), map[string]*string{settings.ChecksGlobalSet: &value}, s.actor(r)); err != nil {
		var fields settings.FieldErrors
		if errors.As(err, &fields) {
			s.renderUIError(w, r, http.StatusUnprocessableEntity, "Setting refused", "The global check set "+fields[settings.ChecksGlobalSet]+".")
			return
		}
		s.renderUIError(w, r, http.StatusUnprocessableEntity, "Setting refused", err.Error())
		return
	}
	http.Redirect(w, r, "/admin/checks?notice=Global+check+set+saved", http.StatusSeeOther)
}

// --- backups ------------------------------------------------------------

func (s *Server) handleUIBackupNow(w http.ResponseWriter, r *http.Request) {
	err := s.backups.Trigger(backup.TriggerManual, s.actor(r))
	s.banners.reset()
	target := "/admin/settings"
	if next := r.FormValue("next"); next != "" {
		target = safeAdminNext(next)
	}
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	switch {
	case errors.Is(err, backup.ErrBusy):
		http.Redirect(w, r, target+sep+"error=A+backup+is+already+running#backups", http.StatusSeeOther)
	case err != nil:
		s.renderUIError(w, r, http.StatusInternalServerError, "Backup not started", err.Error())
	default:
		http.Redirect(w, r, target+sep+"notice=Backup+started#backups", http.StatusSeeOther)
	}
}

// handleUIBackupStatus is the polled backup card. When the backup has
// finished it asks htmx to reload, so the list and status are current.
func (s *Server) handleUIBackupStatus(w http.ResponseWriter, r *http.Request) {
	overview, err := s.backups.Overview(r.Context())
	if err != nil {
		http.Error(w, "backup status unavailable", http.StatusInternalServerError)
		return
	}
	if overview.Running == nil && r.Header.Get("HX-Request") != "" {
		s.banners.reset()
		w.Header().Set("HX-Refresh", "true")
	}
	s.renderFragment(w, r, "backup_status", overview)
}

func (s *Server) handleUIBackupDownload(w http.ResponseWriter, r *http.Request) {
	s.serveBackup(w, r, r.PathValue("name"), true)
}

// --- export -------------------------------------------------------------

type exportData struct {
	Counts  store.Counts
	Cursor  int64
	Version string
}

func (s *Server) handleUIExport(w http.ResponseWriter, r *http.Request) {
	counts, err := s.store.Counts(r.Context())
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Export unavailable", err.Error())
		return
	}
	page := s.newUIPage(r, "Export", "settings")
	page.Data = exportData{Counts: counts, Cursor: counts.Cursor, Version: version.Get()}
	s.renderUI(w, r, http.StatusOK, "export", page)
}

func (s *Server) handleUIExportDownload(w http.ResponseWriter, r *http.Request) { s.serveExport(w, r) }

// --- import -------------------------------------------------------------

// importStage keeps an uploaded export between its dry run and the admin's
// confirmation, in memory only: at most a few uploads, for half an hour, and
// only for the token that uploaded it.
type importStage struct {
	mu      sync.Mutex
	uploads map[string]*stagedUpload
}

type stagedUpload struct {
	data    []byte
	name    string
	tokenID string
	sum     string
	created time.Time
}

const (
	importStageTTL = 30 * time.Minute
	importStageMax = 4
)

func newImportStage() *importStage { return &importStage{uploads: make(map[string]*stagedUpload)} }

func (st *importStage) put(data []byte, name, tokenID string) (string, string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.expire()
	for len(st.uploads) >= importStageMax {
		oldest := ""
		for id, upload := range st.uploads {
			if oldest == "" || upload.created.Before(st.uploads[oldest].created) {
				oldest = id
			}
		}
		delete(st.uploads, oldest)
	}
	var b [16]byte
	_, _ = rand.Read(b[:])
	id := hex.EncodeToString(b[:])
	sum := sha256.Sum256(data)
	st.uploads[id] = &stagedUpload{data: data, name: name, tokenID: tokenID, sum: hex.EncodeToString(sum[:]), created: time.Now()}
	return id, hex.EncodeToString(sum[:])
}

func (st *importStage) take(id, tokenID string) (*stagedUpload, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.expire()
	upload, ok := st.uploads[id]
	if !ok || upload.tokenID != tokenID {
		return nil, false
	}
	delete(st.uploads, id)
	return upload, true
}

func (st *importStage) expire() {
	for id, upload := range st.uploads {
		if time.Since(upload.created) > importStageTTL {
			delete(st.uploads, id)
		}
	}
}

type importData struct {
	Report   *api.ImportResponse
	Name     string
	Bytes    int64
	Stage    string
	SHA256   string
	Limit    int64
	Problems domain.Problems
	Error    string
}

func (s *Server) handleUIImport(w http.ResponseWriter, r *http.Request) {
	page := s.newUIPage(r, "Import", "settings")
	page.Data = importData{Limit: s.cfg.RequestBodyLimit()}
	s.renderUI(w, r, http.StatusOK, "import", page)
}

// handleUIImportCheck reads the uploaded export and dry-runs it. A clean dry
// run stages the upload for the confirm step.
func (s *Server) handleUIImportCheck(w http.ResponseWriter, r *http.Request) {
	extendReadDeadline(w, transferReadDeadline)
	render := func(status int, data importData) {
		data.Limit = s.cfg.RequestBodyLimit()
		page := s.newUIPage(r, "Import", "settings")
		page.Data = data
		s.renderUI(w, r, status, "import", page)
	}
	file, header, err := r.FormFile("export")
	if err != nil {
		render(http.StatusBadRequest, importData{Error: "Choose an export file (JSON Lines) to check."})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, s.cfg.RequestBodyLimit()+1))
	if err != nil || int64(len(data)) > s.cfg.RequestBodyLimit() {
		render(http.StatusRequestEntityTooLarge, importData{Error: "The file is larger than the request limit. Import it with knowledgebase-server import instead."})
		return
	}
	name := header.Filename
	report, err := s.readAndImport(r.Context(), data, name, true, s.actor(r))
	if err != nil {
		render(http.StatusInternalServerError, importData{Name: name, Error: err.Error()})
		return
	}
	out := importData{Report: &report, Name: name, Bytes: int64(len(data)), Problems: report.Problems}
	status := http.StatusOK
	if report.OK {
		out.Stage, out.SHA256 = s.imports.put(data, name, tokenFrom(r.Context()).ID)
	} else {
		status = http.StatusUnprocessableEntity
	}
	render(status, out)
}

func (s *Server) handleUIImportConfirm(w http.ResponseWriter, r *http.Request) {
	render := func(status int, data importData) {
		data.Limit = s.cfg.RequestBodyLimit()
		page := s.newUIPage(r, "Import", "settings")
		page.Data = data
		s.renderUI(w, r, status, "import", page)
	}
	upload, ok := s.imports.take(r.FormValue("stage"), tokenFrom(r.Context()).ID)
	if !ok || upload.sum != r.FormValue("sha256") {
		render(http.StatusConflict, importData{Error: "That upload is no longer staged (uploads are kept for 30 minutes). Upload the file again."})
		return
	}
	report, err := s.readAndImport(r.Context(), upload.data, upload.name, false, s.actor(r))
	if err != nil {
		render(http.StatusInternalServerError, importData{Name: upload.name, Error: err.Error()})
		return
	}
	status := http.StatusOK
	if !report.OK {
		status, _ = importStatus(domain.Problems(report.Problems))
	}
	render(status, importData{Report: &report, Name: upload.name, Bytes: int64(len(upload.data)), Problems: report.Problems})
}

func (s *Server) readAndImport(ctx context.Context, data []byte, name string, dryRun bool, actor store.Actor) (api.ImportResponse, error) {
	if name == "" {
		name = "upload"
	}
	bundle, header, parsed, err := transfer.Read(bytes.NewReader(data), name)
	if err != nil {
		return api.ImportResponse{}, err
	}
	return s.importReport(ctx, bundle, header, parsed, dryRun, actor)
}

// --- dashboard ----------------------------------------------------------

type backupSummary struct {
	LastOK   *store.BackupRun
	Age      string
	Next     string
	Running  bool
	Warnings []string
}

func (s *Server) backupSummary(ctx context.Context) *backupSummary {
	overview, err := s.backups.Overview(ctx)
	if err != nil {
		return nil
	}
	out := &backupSummary{LastOK: overview.LastOK, Running: overview.Running != nil, Warnings: overview.Warnings}
	if overview.LastOK != nil {
		out.Age = formatAge(overview.LastOK.StartedAt, s.clock())
	}
	if overview.Next != nil {
		out.Next = overview.Next.UTC().Format(time.RFC3339)
	}
	return out
}
