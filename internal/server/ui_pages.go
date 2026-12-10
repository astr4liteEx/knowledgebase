package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/settings"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

type typeCount struct {
	Name  string
	Title string
	Count int
}

type changeRow struct {
	ID       string
	ShortID  string
	Status   domain.ChangeStatus
	Type     string
	Slug     string
	Title    string
	Author   string
	Message  string
	Age      string
	Checks   string
	Forced   bool
	EntryNum int
}

type dashboardData struct {
	EntryTotal     int
	TypeCounts     []typeCount
	Pending        int
	Ready          int
	Blocked        int
	Failed         int
	ForcedProblems int
	DBBytes        int64
	Version        string
	Review         []changeRow
	Recent         []domain.LogEntry
	Audit          []store.AuditEntry
	Warnings       []string
	Backup         *backupSummary
}

func (s *Server) handleUIRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/admin/" {
		http.Redirect(w, r, "/admin", http.StatusSeeOther)
		return
	}
	s.renderUIError(w, r, http.StatusNotFound, "Not found", "That admin page does not exist.")
}

func (s *Server) handleUIDashboard(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	types, err := s.store.Types(ctx)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Dashboard unavailable", err.Error())
		return
	}
	data := dashboardData{Version: version.Get(), TypeCounts: make([]typeCount, 0, len(types))}
	for _, typ := range types {
		page, err := s.store.ListEntries(ctx, store.EntryFilter{Type: typ.Name, Limit: 1})
		if err != nil {
			s.renderUIError(w, r, http.StatusInternalServerError, "Dashboard unavailable", err.Error())
			return
		}
		data.EntryTotal += page.Total
		data.TypeCounts = append(data.TypeCounts, typeCount{Name: typ.Name, Title: typ.Title, Count: page.Total})
	}
	sort.Slice(data.TypeCounts, func(i, j int) bool { return data.TypeCounts[i].Title < data.TypeCounts[j].Title })

	filter := store.ChangeFilter{Limit: 500}
	if !uiAllowed(tokenFrom(ctx), scopeUIReview) {
		filter.AuthorID = tokenFrom(ctx).PrincipalID()
	}
	changes, err := s.changes.List(ctx, filter)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Dashboard unavailable", err.Error())
		return
	}
	for _, c := range changes {
		switch c.Status {
		case domain.ChangePending:
			data.Pending++
		case domain.ChangeReady:
			data.Ready++
		case domain.ChangeBlocked:
			data.Blocked++
		case domain.ChangeFailed:
			data.Failed++
		case domain.ChangeApplied:
			if c.Forced && hasAfterForceProblem(c.Checks) {
				data.ForcedProblems++
			}
		}
		if len(data.Review) < 6 && reviewable(c.Status) {
			data.Review = append(data.Review, s.changeView(c))
		}
	}
	log, err := s.store.Changelog(ctx, store.ChangelogFilter{Limit: 5})
	if err == nil {
		data.Recent = log
	}
	if tokenFrom(ctx).HasScope(store.ScopeAdmin) {
		audit, err := s.store.AuditList(ctx, 5, 0)
		if err == nil {
			data.Audit = audit
		}
		// Backup warnings reach admins through the page banners.
		data.Backup = s.backupSummary(ctx)
	}
	if info, err := os.Stat(s.cfg.DBPath()); err == nil {
		data.DBBytes = info.Size()
	}
	if uiAllowed(tokenFrom(ctx), scopeUIReview) {
		data.Warnings = append(data.Warnings, s.missingCheckers(ctx)...)
	}
	if data.Failed > 0 {
		data.Warnings = append(data.Warnings, fmt.Sprintf("%d change(s) have failed check infrastructure. Open the review queue to recheck or reject.", data.Failed))
	}
	if data.ForcedProblems > 0 {
		data.Warnings = append(data.Warnings, fmt.Sprintf("%d forced change(s) have post-apply problems. Review them and revert or fix the content.", data.ForcedProblems))
	}
	page := s.newUIPage(r, "Dashboard", "dashboard")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "dashboard", page)
}

// missingCheckers warns about enabled command checks in a set whose program
// is not on the server's PATH, grouped by program.
func (s *Server) missingCheckers(ctx context.Context) []string {
	definitions, err := check.Definitions(ctx, s.store)
	if err != nil {
		return nil
	}
	sets, err := check.Sets(ctx, s.store)
	if err != nil {
		return nil
	}
	usage := checkUsage(sets)
	missing := make(map[string][]string)
	for _, name := range sortedMapKeys(definitions) {
		def := definitions[name]
		command := stringFromConfig(def.Config, "command")
		if def.Kind != check.KindCommand || !def.Enabled || command == "" || len(usage[name]) == 0 {
			continue
		}
		if _, err := exec.LookPath(command); err != nil {
			missing[command] = append(missing[command], name)
		}
	}
	var warnings []string
	for _, command := range sortedMapKeys(missing) {
		warnings = append(warnings, fmt.Sprintf("%s is not installed on this server, so the checks %s fail until it is. Changes that need them become failed.",
			command, strings.Join(missing[command], ", ")))
	}
	return warnings
}

func hasAfterForceProblem(runs []domain.CheckRun) bool {
	for _, run := range runs {
		switch run.Status {
		case domain.CheckFailedAfterForce, domain.CheckWarnedAfterForce:
			return true
		}
	}
	return false
}

func reviewable(status domain.ChangeStatus) bool {
	switch status {
	case domain.ChangeReady, domain.ChangeBlocked, domain.ChangeFailed:
		return true
	}
	return false
}

func (s *Server) changeView(c *domain.Change) changeRow {
	row := changeRow{
		ID: c.ID, ShortID: truncateText(22, c.ID), Status: c.Status,
		Author: c.Author.Name, Message: c.Message, Age: formatAge(c.UpdatedAt, s.clock()),
		Forced: c.Forced, Checks: checkSummaryFor(c), EntryNum: len(c.Ops),
	}
	for _, op := range c.Ops {
		entry := op.After
		if entry == nil {
			entry = op.Before
		}
		if entry != nil {
			row.Type, row.Slug, row.Title = entry.Type, entry.Slug, entry.Title
			break
		}
	}
	return row
}

// checkSummaryFor describes a change's check runs. With no runs it says
// whether the worker has not reached the change yet or no check applies.
func checkSummaryFor(c *domain.Change) string {
	if len(c.Checks) == 0 {
		switch c.Status {
		case domain.ChangePending, domain.ChangeChecking:
			return "waiting for the check worker"
		default:
			return "no policy checks apply"
		}
	}
	return checkSummary(c.Checks)
}

func checkSummary(runs []domain.CheckRun) string {
	if len(runs) == 0 {
		return "not run"
	}
	var failed, warned, passed, skipped int
	for _, run := range runs {
		switch run.Status {
		case domain.CheckFailed, domain.CheckFailedAfterForce:
			failed++
		case domain.CheckWarned, domain.CheckWarnedAfterForce:
			warned++
		case domain.CheckSkipped, domain.CheckSkippedAfterForce:
			skipped++
		default:
			passed++
		}
	}
	parts := make([]string, 0, 4)
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", failed))
	}
	if warned > 0 {
		parts = append(parts, fmt.Sprintf("%d warned", warned))
	}
	if passed > 0 {
		parts = append(parts, fmt.Sprintf("%d passed", passed))
	}
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", skipped))
	}
	if len(parts) == 0 {
		return "not run"
	}
	return strings.Join(parts, ", ")
}

// --- entries ------------------------------------------------------------

type entryRow struct {
	Entry      *domain.Entry
	Pending    string
	KeySummary string
}

type entriesData struct {
	Entries      []entryRow
	Types        []*domain.Type
	SelectedType string
	KeyName      string
	KeyValue     string
	Query        string
	TagsText     string
	Sort         string
	Total        int
	Offset       int
	Limit        int
	Page         int
	HasPrev      bool
	HasNext      bool
	PrevQuery    template.URL
	NextQuery    template.URL
	CanPropose   bool
}

func (s *Server) handleUIEntries(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	limit := 25
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}
	// htmx search, and a live update reading the table again, want only the
	// table: no page context, counts or banners, which a live refresh would
	// otherwise compute on every change. A history restore asks for the
	// whole page, so it gets the full document.
	fragment := r.Header.Get("HX-Request") != "" && r.Header.Get("HX-History-Restore-Request") == ""
	filter := store.EntryFilter{
		Type:      r.URL.Query().Get("type"),
		KeyName:   r.URL.Query().Get("key"),
		KeyValue:  r.URL.Query().Get("value"),
		Query:     r.URL.Query().Get("q"),
		Sort:      r.URL.Query().Get("sort"),
		Limit:     limit,
		Offset:    offset,
		SkipCount: fragment,
	}
	tags := splitCSV(strings.Join(r.URL.Query()["tag"], ","))
	if len(tags) > 0 {
		filter.AllTags = tags
	}
	pageResult, err := s.store.ListEntries(ctx, filter)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Entries unavailable", err.Error())
		return
	}
	types, err := s.store.Types(ctx)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Entries unavailable", err.Error())
		return
	}
	pending, err := s.pendingEntries(ctx)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Entries unavailable", err.Error())
		return
	}
	data := entriesData{
		Types: types, SelectedType: filter.Type, KeyName: filter.KeyName, KeyValue: filter.KeyValue, Query: filter.Query,
		TagsText: strings.Join(tags, ", "), Sort: filter.Sort,
		Total: pageResult.Total, Offset: offset, Limit: limit,
		CanPropose: uiAllowed(tokenFrom(ctx), scopeUIPropose),
	}
	data.Page = offset/limit + 1
	for _, entry := range pageResult.Entries {
		data.Entries = append(data.Entries, entryRow{
			Entry: entry, Pending: pending[entry.ID], KeySummary: keySummary(entry),
		})
	}
	if offset > 0 {
		data.HasPrev = true
		prev := offset - limit
		if prev < 0 {
			prev = 0
		}
		data.PrevQuery = queryURL(r, "offset", strconv.Itoa(prev))
	}
	hasNext := pageResult.More
	if !fragment {
		hasNext = offset+len(data.Entries) < pageResult.Total
	}
	if hasNext {
		data.HasNext = true
		data.NextQuery = queryURL(r, "offset", strconv.Itoa(offset+limit))
	}
	if fragment {
		s.renderFragment(w, r, "entries_table", data)
		return
	}
	page := s.newUIPage(r, "Entries", "entries")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "entries", page)
}

func (s *Server) pendingEntries(ctx context.Context) (map[string]string, error) {
	filter := store.ChangeFilter{
		Statuses: []string{
			string(domain.ChangePending), string(domain.ChangeChecking),
			string(domain.ChangeReady), string(domain.ChangeBlocked), string(domain.ChangeFailed),
		},
		Limit: 500,
	}
	if !uiAllowed(tokenFrom(ctx), scopeUIReview) {
		filter.AuthorID = tokenFrom(ctx).PrincipalID()
	}
	changes, err := s.changes.List(ctx, filter)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string)
	for _, c := range changes {
		for _, op := range c.Ops {
			if _, ok := out[op.EntryID]; !ok {
				out[op.EntryID] = string(c.Status)
			}
		}
	}
	return out, nil
}

func keySummary(entry *domain.Entry) string {
	values := entry.KeyValues()
	if len(values) == 0 {
		return "—"
	}
	parts := make([]string, 0, 2)
	for i, kv := range values {
		if i == 2 {
			parts = append(parts, "…")
			break
		}
		parts = append(parts, kv.Name+"="+kv.Value)
	}
	return strings.Join(parts, "; ")
}

func splitCSV(value string) []string {
	var out []string
	seen := make(map[string]bool)
	for _, part := range strings.Split(value, ",") {
		part = strings.TrimSpace(part)
		if part == "" || seen[part] {
			continue
		}
		seen[part] = true
		out = append(out, part)
	}
	return out
}

func splitLines(value string) []string {
	var out []string
	for _, line := range strings.Split(value, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// --- entry detail -------------------------------------------------------

type fieldView struct {
	Label      string
	Value      string
	IsMarkdown bool
	Preview    string
}

type keyView struct {
	Name       string
	Values     []string
	Collisions []string
}

type linkView struct {
	Relation    string
	TargetID    string
	TargetSlug  string
	TargetTitle string
}

type incomingView struct {
	FromID    string
	FromSlug  string
	FromTitle string
	Relation  string
}

type entryData struct {
	Entry          *domain.Entry
	Type           *domain.Type
	Rendered       any
	Raw            string
	Format         string
	Formats        []string
	Fields         []fieldView
	Keys           []keyView
	Links          []linkView
	Incoming       []incomingView
	History        []domain.Revision
	Changes        []changeRow
	RawJSON        string
	RenderProblems domain.Problems
}

func (s *Server) handleUIEntry(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	entry, err := s.store.Entry(ctx, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.renderUIError(w, r, http.StatusNotFound, "Entry not found", "That slug or ID is not published.")
			return
		}
		s.renderUIError(w, r, http.StatusInternalServerError, "Entry unavailable", err.Error())
		return
	}
	typ, err := s.store.Type(ctx, entry.Type)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Entry unavailable", err.Error())
		return
	}
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Entry unavailable", err.Error())
		return
	}
	format := r.URL.Query().Get("format")
	if format == "" {
		format = typ.DefaultFormat
	}
	if format == "" {
		format = "markdown"
	}
	if !formatKnown(typ, format) {
		format = "markdown"
	}
	rendered, problems := s.renderer.Render(ctx, snapshot, typ, []*domain.Entry{entry}, format)
	data := entryData{
		Entry: entry, Type: typ, Format: format,
		RawJSON: entryJSON(entry), RenderProblems: problems,
	}
	data.Formats = entryFormats(typ)
	data.Raw = rendered
	if format == "markdown" {
		data.Rendered = renderMarkdown(rendered)
	}
	for _, field := range typ.Fields {
		value := contentString(entry, field.Name)
		data.Fields = append(data.Fields, fieldView{
			Label: field.LabelText(), Value: value,
			IsMarkdown: field.Type == domain.FieldMarkdown,
			Preview:    truncateText(90, value),
		})
	}
	data.Keys = s.entryKeys(ctx, entry)
	data.Links = s.entryLinks(ctx, entry)
	data.Incoming = s.entryIncoming(ctx, entry)
	history, err := s.store.History(ctx, entry.ID, 50)
	if err == nil {
		data.History = history
	}
	data.Changes, _ = s.changesForEntry(ctx, entry.ID)
	page := s.newUIPage(r, entry.Title, "entries")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "entry", page)
}

func (s *Server) entryKeys(ctx context.Context, entry *domain.Entry) []keyView {
	var out []keyView
	for _, name := range sortedMapKeys(entry.Keys) {
		view := keyView{Name: name, Values: append([]string(nil), entry.Keys[name]...)}
		for _, value := range entry.Keys[name] {
			matches, err := s.store.Lookup(ctx, name, []string{value}, entry.Type)
			if err != nil {
				continue
			}
			for _, match := range matches {
				for _, other := range match.Entries {
					if other.ID != entry.ID {
						view.Collisions = append(view.Collisions, other.Slug)
					}
				}
			}
		}
		view.Collisions = uniqueStrings(view.Collisions)
		out = append(out, view)
	}
	return out
}

func (s *Server) entryLinks(ctx context.Context, entry *domain.Entry) []linkView {
	var out []linkView
	for _, link := range entry.Links {
		view := linkView{Relation: link.Relation, TargetID: link.Target, TargetSlug: link.Target, TargetTitle: "missing target"}
		if target, err := s.store.Entry(ctx, link.Target); err == nil {
			view.TargetSlug, view.TargetTitle = target.Slug, target.Title
		}
		out = append(out, view)
	}
	return out
}

func (s *Server) entryIncoming(ctx context.Context, entry *domain.Entry) []incomingView {
	refs, err := s.store.IncomingLinks(ctx, entry.ID)
	if err != nil {
		return nil
	}
	var out []incomingView
	for _, ref := range refs {
		view := incomingView{FromID: ref.FromID, FromSlug: ref.FromID, FromTitle: ref.FromID, Relation: ref.Relation}
		if source, err := s.store.Entry(ctx, ref.FromID); err == nil {
			view.FromSlug, view.FromTitle = source.Slug, source.Title
		}
		out = append(out, view)
	}
	return out
}

func (s *Server) changesForEntry(ctx context.Context, entryID string) ([]changeRow, error) {
	filter := store.ChangeFilter{Limit: 500}
	if !uiAllowed(tokenFrom(ctx), scopeUIReview) {
		filter.AuthorID = tokenFrom(ctx).PrincipalID()
	}
	changes, err := s.changes.List(ctx, filter)
	if err != nil {
		return nil, err
	}
	var out []changeRow
	for _, c := range changes {
		for _, op := range c.Ops {
			if op.EntryID == entryID {
				out = append(out, s.changeView(c))
				break
			}
		}
	}
	return out, nil
}

func formatKnown(typ *domain.Type, format string) bool {
	if format == "markdown" || format == "text" {
		return true
	}
	_, ok := typ.Renderers[format]
	return ok
}

func entryFormats(typ *domain.Type) []string {
	set := map[string]bool{"markdown": true, "text": true}
	for name := range typ.Renderers {
		set[name] = true
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func uniqueStrings(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	sort.Strings(out)
	return out
}

// --- entry editor -------------------------------------------------------

type entryFormData struct {
	Type           *domain.Type
	Entry          *domain.Entry
	IsNew          bool
	BaseRev        string
	Message        string
	TagsText       string
	KeyValues      map[string]string
	LinkValues     map[string]string
	Problems       domain.Problems
	FieldErrors    map[string]string
	GeneralErrors  []string
	ApplyIfChecks  bool
	RawFields      map[string]string
	HasRawFields   bool
	AIEnabled      bool
	AIVisible      bool
	AIModel        string
	AIPrompt       string
	AIContext      string
	AIConsent      bool
	AIReceipt      string
	AIStatus       string
	AIError        string
	ChecksDisabled bool
}

func (s *Server) handleUIEntryNew(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	typeName := r.URL.Query().Get("type")
	if typeName == "" {
		types, err := s.store.Types(ctx)
		if err != nil {
			s.renderUIError(w, r, http.StatusInternalServerError, "New entry unavailable", err.Error())
			return
		}
		page := s.newUIPage(r, "New entry", "entries")
		page.Data = struct{ Types []*domain.Type }{Types: types}
		s.renderUI(w, r, http.StatusOK, "entry_type_picker", page)
		return
	}
	typ, err := s.store.Type(ctx, typeName)
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Type not found", "That type is not registered.")
		return
	}
	id, err := domain.NewEntryID()
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "New entry unavailable", err.Error())
		return
	}
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: id, Type: typ.Name, Content: map[string]any{}, Tags: []string{},
	}
	for _, field := range typ.Fields {
		if len(field.Default) > 0 {
			var value any
			if err := json.Unmarshal(field.Default, &value); err == nil {
				entry.Content[field.Name] = value
			}
		}
	}
	data := s.entryForm(typ, entry, true, "", nil, nil)
	s.configureAssistForm(r, &data)
	page := s.newUIPage(r, "New "+typ.Title, "entries")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "entry_edit", page)
}

func (s *Server) handleUIEntryEdit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	entry, err := s.store.Entry(ctx, r.PathValue("id"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Entry not found", "That slug or ID is not published.")
		return
	}
	typ, err := s.store.Type(ctx, entry.Type)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Entry unavailable", err.Error())
		return
	}
	data := s.entryForm(typ, entry, false, entry.Rev, nil, nil)
	page := s.newUIPage(r, "Edit "+entry.Title, "entries")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "entry_edit", page)
}

func (s *Server) entryForm(typ *domain.Type, entry *domain.Entry, isNew bool, baseRev string, problems domain.Problems, fieldErrors map[string]string) entryFormData {
	data := entryFormData{
		Type: typ, Entry: entry, IsNew: isNew, BaseRev: baseRev,
		Message:    defaultMessage(entry, isNew),
		TagsText:   strings.Join(entry.Tags, ", "),
		KeyValues:  map[string]string{},
		LinkValues: map[string]string{},
		Problems:   problems, FieldErrors: fieldErrors,
	}
	for _, binding := range typ.Keys {
		data.KeyValues[binding.Name] = strings.Join(entry.Keys[binding.Name], ", ")
	}
	for _, relation := range typ.Relations {
		var targets []string
		for _, link := range entry.Links {
			if link.Relation == relation.Name {
				targets = append(targets, link.Target)
			}
		}
		data.LinkValues[relation.Name] = strings.Join(targets, ", ")
	}
	return data
}

func defaultMessage(entry *domain.Entry, isNew bool) string {
	if entry == nil {
		return ""
	}
	if isNew {
		if entry.Title != "" {
			return "Add " + entry.Title
		}
		return "Add entry"
	}
	return "Update " + entry.Title
}

func (s *Server) handleUIEntrySave(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if r.FormValue("apply") == "1" {
		if r.FormValue("ai_receipt") != "" && r.FormValue("base_rev") == "" {
			s.renderAssistFormError(w, r, "Automatic apply is unavailable for an assisted draft; your draft is unchanged.")
			return
		}
		snap, err := s.settings.Snapshot(ctx)
		if err != nil || snap.Bool(settings.ReviewFourEyes) || !tokenFrom(ctx).HasScope(store.ScopeReview) {
			s.renderUIError(w, r, http.StatusForbidden, "Approval not available", "A separate reviewer is required or your account cannot approve changes.")
			return
		}
	}
	typ, err := s.store.Type(ctx, r.FormValue("type"))
	if err != nil {
		s.renderUIError(w, r, http.StatusBadRequest, "Unknown type", "The submitted type is not registered.")
		return
	}
	entryID := strings.TrimSpace(r.FormValue("entry_id"))
	if entryID == "" {
		entryID, err = domain.NewEntryID()
		if err != nil {
			s.renderUIError(w, r, http.StatusInternalServerError, "Save failed", err.Error())
			return
		}
	}
	isNew := r.FormValue("base_rev") == ""
	var existing *domain.Entry
	if !isNew {
		existing, err = s.store.Entry(ctx, entryID)
		if err != nil {
			s.renderUIError(w, r, http.StatusNotFound, "Entry not found", "That entry is not published.")
			return
		}
	}
	entry, parseProblems := entryFromForm(r, typ, entryID, existing)
	s.resolveLinkTargets(ctx, entry)
	problems := append(domain.Problems{}, parseProblems...)
	fieldErrors := make(map[string]string)
	general := make([]string, 0)
	for _, problem := range problems {
		message := problem.Message
		if problem.XKBField != "" {
			fieldErrors[formFieldName(problem.XKBField)] = message
		} else {
			general = append(general, message)
		}
	}
	if len(parseProblems) > 0 {
		var data = s.entryForm(typ, entry, isNew, r.FormValue("base_rev"), problems, fieldErrors)
		data.GeneralErrors = general
		data.TagsText = r.FormValue("tags")
		data.Message = r.FormValue("message")
		data.ApplyIfChecks = r.FormValue("apply") == "1"
		s.restoreAssistForm(r, &data)
		for _, binding := range typ.Keys {
			data.KeyValues[binding.Name] = r.FormValue("key." + binding.Name)
		}
		for _, relation := range typ.Relations {
			data.LinkValues[relation.Name] = r.FormValue("link." + relation.Name)
		}
		page := s.newUIPage(r, "Edit "+entry.Title, "entries")
		page.Data = data
		s.renderUI(w, r, http.StatusUnprocessableEntity, "entry_edit", page)
		return
	}
	message := strings.TrimSpace(r.FormValue("message"))
	if message == "" {
		message = defaultMessage(entry, isNew)
	}
	op := domain.OpAdd
	baseRev := ""
	if !isNew {
		op = domain.OpSet
		baseRev = r.FormValue("base_rev")
	}
	changeID, err := domain.NewChangeID()
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Save failed", err.Error())
		return
	}
	req := change.CreateRequest{
		ID: changeID, Message: message,
		Ops: []change.InputOp{{Op: op, EntryID: entryID, BaseRev: baseRev, Entry: entry}},
	}
	if receipt := r.FormValue("ai_receipt"); receipt != "" {
		session := sessionFrom(ctx)
		if session == nil || session.AccountID == "" || session.TokenID != "" || session.Kind != "active" {
			s.renderAssistFormError(w, r, "The originating account session is required; your draft is unchanged.")
			return
		}
		if !domain.IsEntryID(entryID) || !isNew {
			s.renderAssistFormError(w, r, "The assisted draft is not a valid new entry.")
			return
		}
		// The draft's stable entry ULID also gives it a stable change ID, so
		// retrying after a lost response cannot consume the receipt twice.
		req.ID = "chg_" + strings.TrimPrefix(entryID, "kb_")
		req.DraftProof = &store.DraftProof{SessionID: session.ID, Receipt: receipt}
		req.Assistance, err = s.store.DraftAssistance(ctx, entryID, req.ID, s.author(r).ID, req.DraftProof)
		if err != nil {
			s.renderAssistFormError(w, r, "The draft receipt is invalid or expired. Renew it below without losing your work.")
			return
		}
	}
	applyWhenReady := r.FormValue("apply") == "1" && tokenFrom(ctx).HasScope(store.ScopeReview)
	if applyWhenReady {
		reviewer := s.author(r)
		req.ApplyWhenReady = &reviewer
	}
	created, err := s.changes.Create(ctx, req, s.author(r))
	if err != nil {
		problems, fieldErrors, general := validationProblems(err)
		data := s.entryForm(typ, entry, isNew, baseRev, problems, fieldErrors)
		data.GeneralErrors = general
		data.TagsText = r.FormValue("tags")
		data.Message = r.FormValue("message")
		data.ApplyIfChecks = r.FormValue("apply") == "1"
		s.restoreAssistForm(r, &data)
		for _, binding := range typ.Keys {
			data.KeyValues[binding.Name] = r.FormValue("key." + binding.Name)
		}
		for _, relation := range typ.Relations {
			data.LinkValues[relation.Name] = r.FormValue("link." + relation.Name)
		}
		page := s.newUIPage(r, "Edit "+entry.Title, "entries")
		page.Data = data
		s.renderUI(w, r, http.StatusUnprocessableEntity, "entry_edit", page)
		return
	}
	notice := "Submitted for review"
	if applyWhenReady {
		notice = "Submitted. It applies as soon as its checks pass."
	}
	if !created.Status.Open() {
		// A draft's change ID is fixed, so submitting a closed draft again
		// returns its existing change instead of a new one.
		notice = "This draft was already submitted; its change is shown."
	}
	http.Redirect(w, r, "/admin/changes/"+created.ID+"?notice="+url.QueryEscape(notice), http.StatusSeeOther)
}

func entryFromForm(r *http.Request, typ *domain.Type, entryID string, existing *domain.Entry) (*domain.Entry, domain.Problems) {
	var problems domain.Problems
	title := strings.TrimSpace(r.FormValue("title"))
	slug := strings.TrimSpace(r.FormValue("slug"))
	if slug == "" {
		slug = domain.Slugify(title)
	}
	if existing != nil {
		slug = existing.Slug
	}
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion,
		ID: entryID, Type: typ.Name, Slug: slug, Title: title,
		Summary: strings.TrimSpace(r.FormValue("summary")),
		Tags:    splitCSV(r.FormValue("tags")),
		Content: map[string]any{},
		Keys:    map[string][]string{},
	}
	if existing != nil {
		entry.CreatedAt = existing.CreatedAt
	}
	for _, field := range typ.Fields {
		raw := formText(r, "field."+field.Name)
		switch field.Type {
		case domain.FieldBool:
			entry.Content[field.Name] = r.FormValue("field."+field.Name) == "true"
		case domain.FieldNumber:
			if strings.TrimSpace(raw) == "" {
				continue
			}
			number, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
			if err != nil {
				problems.AddAt(domain.RuleSchema, entryID, "content."+field.Name, "field %q must be a number", field.Name)
				continue
			}
			entry.Content[field.Name] = number
		case domain.FieldList:
			entry.Content[field.Name] = splitLines(raw)
		default:
			entry.Content[field.Name] = raw
		}
	}
	for _, binding := range typ.Keys {
		values := splitCSV(r.FormValue("key." + binding.Name))
		if len(values) > 0 {
			entry.Keys[binding.Name] = values
		}
	}
	for _, relation := range typ.Relations {
		for _, target := range splitCSV(r.FormValue("link." + relation.Name)) {
			entry.Links = append(entry.Links, domain.Link{Relation: relation.Name, Target: target})
		}
	}
	return entry, problems
}

func (s *Server) resolveLinkTargets(ctx context.Context, entry *domain.Entry) {
	for i := range entry.Links {
		target := entry.Links[i].Target
		if domain.IsEntryID(target) {
			continue
		}
		if resolved, err := s.store.Entry(ctx, target); err == nil {
			entry.Links[i].Target = resolved.ID
		}
	}
}

func formFieldName(field string) string {
	switch {
	case strings.HasPrefix(field, "content."):
		return "field." + strings.TrimPrefix(field, "content.")
	case strings.HasPrefix(field, "keys."):
		return "key." + strings.TrimPrefix(field, "keys.")
	case field == "links":
		return "links"
	default:
		return field
	}
}

func validationProblems(err error) (domain.Problems, map[string]string, []string) {
	var validation *store.ValidationError
	fieldErrors := make(map[string]string)
	var general []string
	if errors.As(err, &validation) {
		for _, problem := range validation.Problems {
			if problem.XKBField != "" {
				fieldErrors[formFieldName(problem.XKBField)] = problem.Message
			} else {
				general = append(general, problem.Message)
			}
		}
		return validation.Problems, fieldErrors, general
	}
	general = append(general, err.Error())
	return nil, fieldErrors, general
}

type entryPreviewData struct {
	Rendered template.HTML
	Message  string
	Problems domain.Problems
}

// handleUIEntryPreview renders the whole entry with the type's Markdown
// renderer and runs the shared structural validator, so the editor shows
// problems before the change is submitted.
func (s *Server) handleUIEntryPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	typ, err := s.store.Type(ctx, r.FormValue("type"))
	if err != nil {
		s.renderFragment(w, r, "preview", entryPreviewData{Message: "Unknown type."})
		return
	}
	var existing *domain.Entry
	if r.FormValue("base_rev") != "" {
		existing, _ = s.store.Entry(ctx, r.FormValue("entry_id"))
	}
	entry, parseProblems := entryFromForm(r, typ, r.FormValue("entry_id"), existing)
	s.resolveLinkTargets(ctx, entry)
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		s.renderFragment(w, r, "preview", entryPreviewData{Message: "Preview unavailable."})
		return
	}
	data := entryPreviewData{Problems: append(parseProblems, domain.ValidateEntry(domain.NormalizeEntry(entry, snapshot), snapshot).Errors()...)}
	rendered, problems := s.renderer.Render(ctx, snapshot, typ, []*domain.Entry{entry}, "markdown")
	if problems.HasErrors() {
		data.Message = "The renderer failed: " + problems.Error()
	} else {
		data.Rendered = renderMarkdown(rendered)
	}
	s.renderFragment(w, r, "preview", data)
}

// --- entry removal ------------------------------------------------------

type entryRemoveData struct {
	Entry    *domain.Entry
	Type     *domain.Type
	Incoming []incomingView
	Problems domain.Problems
	Message  string
	Cleanup  bool
}

func (s *Server) handleUIEntryRemove(w http.ResponseWriter, r *http.Request) {
	entry, err := s.store.Entry(r.Context(), r.PathValue("id"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Entry not found", "That slug or ID is not published.")
		return
	}
	typ, _ := s.store.Type(r.Context(), entry.Type)
	page := s.newUIPage(r, "Remove "+entry.Title, "entries")
	page.Data = entryRemoveData{Entry: entry, Type: typ, Incoming: s.entryIncoming(r.Context(), entry), Message: "Remove " + entry.Title}
	s.renderUI(w, r, http.StatusOK, "entry_remove", page)
}

func (s *Server) handleUIEntryRemoveSubmit(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	entry, err := s.store.Entry(ctx, r.PathValue("id"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Entry not found", "That slug or ID is not published.")
		return
	}
	typ, _ := s.store.Type(ctx, entry.Type)
	baseRev := strings.TrimSpace(r.FormValue("base_rev"))
	if baseRev == "" {
		baseRev = entry.Rev
	}
	cleanup := r.FormValue("cleanup") == "1"
	var ops []change.InputOp
	if cleanup {
		incoming := s.entryIncoming(ctx, entry)
		sources := make(map[string]bool)
		for _, ref := range incoming {
			if sources[ref.FromID] {
				continue
			}
			sources[ref.FromID] = true
			source, err := s.store.Entry(ctx, ref.FromID)
			if err != nil {
				continue
			}
			updated := cloneEntry(source)
			links := updated.Links[:0]
			for _, link := range updated.Links {
				if link.Target != entry.ID {
					links = append(links, link)
				}
			}
			updated.Links = links
			ops = append(ops, change.InputOp{Op: domain.OpSet, EntryID: source.ID, BaseRev: source.Rev, Entry: updated})
		}
	}
	ops = append(ops, change.InputOp{Op: domain.OpRemove, EntryID: entry.ID, BaseRev: baseRev})
	message := strings.TrimSpace(r.FormValue("message"))
	if message == "" {
		message = "Remove " + entry.Title
	}
	changeID, err := domain.NewChangeID()
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Remove failed", err.Error())
		return
	}
	created, err := s.changes.Create(ctx, change.CreateRequest{ID: changeID, Message: message, Ops: ops}, s.author(r))
	if err != nil {
		problems, _ := validationOrError(err)
		data := entryRemoveData{
			Entry: entry, Type: typ, Incoming: s.entryIncoming(ctx, entry),
			Problems: problems, Message: message, Cleanup: cleanup,
		}
		page := s.newUIPage(r, "Remove "+entry.Title, "entries")
		page.Data = data
		s.renderUI(w, r, http.StatusUnprocessableEntity, "entry_remove", page)
		return
	}
	http.Redirect(w, r, "/admin/changes/"+created.ID+"?notice=Removal+submitted", http.StatusSeeOther)
}

func cloneEntry(entry *domain.Entry) *domain.Entry {
	if entry == nil {
		return nil
	}
	out := *entry
	out.Tags = append([]string(nil), entry.Tags...)
	out.Links = append([]domain.Link(nil), entry.Links...)
	out.Keys = make(map[string][]string, len(entry.Keys))
	for name, values := range entry.Keys {
		out.Keys[name] = append([]string(nil), values...)
	}
	out.Content = make(map[string]any, len(entry.Content))
	for name, value := range entry.Content {
		out.Content[name] = value
	}
	return &out
}
