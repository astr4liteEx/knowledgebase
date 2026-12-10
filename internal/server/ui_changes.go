package server

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func (s *Server) renderFragment(w http.ResponseWriter, r *http.Request, name string, data any) {
	var buf bytes.Buffer
	if s.uiTemplates == nil {
		http.Error(w, "admin UI is not available", http.StatusInternalServerError)
		return
	}
	if err := s.uiTemplates.ExecuteTemplate(&buf, name, data); err != nil {
		s.log.Error("render admin fragment", "template", name, "error", err)
		http.Error(w, "fragment failed to render", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = buf.WriteTo(w)
}

type reviewData struct {
	Changes []changeRow
	Status  string
}

func (s *Server) handleUIReview(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	filter := store.ChangeFilter{Limit: 200}
	switch status {
	case "", "open":
		filter.Statuses = []string{string(domain.ChangeReady), string(domain.ChangeBlocked), string(domain.ChangeFailed)}
	case "all":
	default:
		filter.Statuses = []string{status}
	}
	changes, err := s.changes.List(r.Context(), filter)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Review unavailable", err.Error())
		return
	}
	data := reviewData{Status: status}
	for _, c := range changes {
		data.Changes = append(data.Changes, s.changeView(c))
	}
	page := s.newUIPage(r, "Review", "review")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "review", page)
}

type checksPanelData struct {
	ChangeID string
	Checks   []domain.CheckRun
	Checking bool
	Summary  string
	ShowLogs bool
}

type changeData struct {
	Change        *domain.Change
	Title         string
	Error         string
	Diff          change.Diff
	Ops           []opView
	Structure     structureView
	ChecksPanel   checksPanelData
	KnownProblems domain.Problems
	ApplyWhenBy   string
	CanApprove    bool
	CanReject     bool
	CanRecheck    bool
	CanForce      bool
	CanWithdraw   bool
}

// opView is one op of a change prepared for review: per-member diffs with
// line diffs for multi-line text, set diffs for tags, keys and links, and a
// rendered preview of the resulting entry.
type opView struct {
	Op      domain.OpKind
	EntryID string
	Slug    string
	Title   string
	Type    string
	Href    string
	Fields  []fieldDiffView
	Preview template.HTML
}

type fieldDiffView struct {
	Name       string
	Kind       string // lines, set or value
	Lines      []change.DiffLine
	Added      []string
	Removed    []string
	Before     string
	After      string
	ShowBefore bool
	ShowAfter  bool
}

type structureView struct {
	Checked  bool
	OK       bool
	Stale    bool
	Problems domain.Problems
	Note     string
}

func (s *Server) changeViewData(ctx context.Context, c *domain.Change) changeData {
	token := tokenFrom(ctx)
	diff := change.BuildDiff(c)
	data := changeData{Change: c, Title: s.changeView(c).Title, Diff: diff}
	data.ChecksPanel = checksPanel(c)
	if token != nil && token.HasScope(store.ScopeAdmin) {
		data.ChecksPanel.ShowLogs = true
	}
	for _, run := range c.Checks {
		data.KnownProblems = append(data.KnownProblems, run.Problems...)
	}
	if reviewer, ok := change.ApplyWhenReady(c); ok {
		data.ApplyWhenBy = reviewer.Name
	}
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		snapshot = domain.NewMapWorld()
	}
	data.Ops = s.opViews(ctx, c, snapshot)
	data.Structure = structureFor(c, snapshot)
	canReview := token != nil && token.HasScope(store.ScopeReview)
	switch c.Status {
	case domain.ChangeReady:
		data.CanApprove = canReview
		if c.Assistance != nil {
			session := sessionFrom(ctx)
			data.CanApprove = canReview && session != nil && session.AccountID != "" && session.TokenID == "" && session.Kind == "active"
		}
		data.CanReject = canReview
		data.CanRecheck = canReview
	case domain.ChangeBlocked, domain.ChangeFailed:
		data.CanReject = canReview
		data.CanRecheck = canReview
	}
	if c.Assistance != nil {
		session := sessionFrom(ctx)
		data.CanReject = data.CanReject && session != nil && session.AccountID != "" && session.TokenID == "" && session.Kind == "active"
	}
	switch c.Status {
	case domain.ChangeApplied, domain.ChangeRejected, domain.ChangeWithdrawn, domain.ChangeStale:
	default:
		data.CanForce = c.Assistance == nil && token != nil && token.HasScope(store.ScopeForce)
	}
	switch c.Status {
	case domain.ChangePending, domain.ChangeChecking, domain.ChangeBlocked, domain.ChangeReady:
		data.CanWithdraw = uiAllowed(token, scopeUIPropose) && token.PrincipalID() == c.Author.ID
	}
	return data
}

// structureFor reports the change's structural state. Open changes are
// revalidated against the live store, so a reviewer sees a moved base
// revision before approving.
func structureFor(c *domain.Change, snapshot *domain.MapWorld) structureView {
	switch c.Status {
	case domain.ChangeApplied:
		return structureView{OK: true, Note: fmt.Sprintf("Applied at sequence %d on %s.", c.Sequence, shortTime(c.AppliedAt))}
	case domain.ChangeStale:
		return structureView{Stale: true, Note: "Stale: an entry changed after this change was made. The author syncs and submits a new change."}
	case domain.ChangeRejected, domain.ChangeWithdrawn:
		return structureView{Note: "Closed without applying; structure is not rechecked."}
	}
	view := structureView{Checked: true}
	problems := domain.ValidateChange(c, snapshot)
	if !problems.HasErrors() {
		view.OK = true
		view.Note = "Structurally valid against the current knowledge base."
		return view
	}
	view.Problems = problems.Errors()
	revs := problems.ByRule(domain.RuleRev)
	if len(revs) > 0 && len(revs) == len(problems.Errors()) {
		view.Stale = true
		view.Note = "An entry changed since this change was made. Approving it marks it stale."
	} else {
		view.Note = "Structural validation fails against the current knowledge base; this change cannot apply, even with force."
	}
	return view
}

func (s *Server) opViews(ctx context.Context, c *domain.Change, snapshot *domain.MapWorld) []opView {
	views := make([]opView, 0, len(c.Ops))
	for _, op := range c.Ops {
		entry := op.After
		if entry == nil {
			entry = op.Before
		}
		view := opView{Op: op.Op, EntryID: op.EntryID}
		if entry != nil {
			view.Slug, view.Title, view.Type = entry.Slug, entry.Title, entry.Type
		}
		if op.Op != domain.OpRemove {
			if published, err := s.store.Entry(ctx, op.EntryID); err == nil {
				view.Href = "/admin/entries/" + published.Slug
			}
		}
		var fields []change.FieldDiff
		switch op.Op {
		case domain.OpSet:
			fields = change.DiffEntries(op.Before, op.After)
		case domain.OpAdd:
			fields = change.DiffEntries(nil, op.After)
		case domain.OpRemove:
			fields = change.DiffEntries(op.Before, nil)
		}
		for _, field := range fields {
			item := s.fieldDiffView(ctx, field)
			// An add has no "before" and a remove no "after" to show.
			item.ShowBefore, item.ShowAfter = op.Op != domain.OpAdd, op.Op != domain.OpRemove
			view.Fields = append(view.Fields, item)
		}
		if op.After != nil {
			if typ, ok := snapshot.Type(op.After.Type); ok {
				if rendered, problems := s.renderer.Render(ctx, snapshot, typ, []*domain.Entry{op.After}, "markdown"); !problems.HasErrors() {
					view.Preview = renderMarkdown(rendered)
				}
			}
		}
		views = append(views, view)
	}
	return views
}

func (s *Server) fieldDiffView(ctx context.Context, field change.FieldDiff) fieldDiffView {
	view := fieldDiffView{Name: field.Name}
	switch field.Name {
	case "tags":
		view.Kind = "set"
		view.Added, view.Removed = setDiff(stringValues(field.Before), stringValues(field.After))
		return view
	case "keys":
		view.Kind = "set"
		view.Added, view.Removed = setDiff(keyPairs(field.Before), keyPairs(field.After))
		return view
	case "links":
		view.Kind = "set"
		view.Added, view.Removed = setDiff(s.linkLabels(ctx, field.Before), s.linkLabels(ctx, field.After))
		return view
	}
	before, beforeText := field.Before.(string)
	after, afterText := field.After.(string)
	if (beforeText || field.Before == nil) && (afterText || field.After == nil) &&
		(strings.Contains(before, "\n") || strings.Contains(after, "\n")) {
		view.Kind = "lines"
		view.Lines = change.LineDiff(before, after)
		return view
	}
	view.Kind = "value"
	view.Before, view.After = displayValue(field.Before), displayValue(field.After)
	if field.Before == "" {
		view.Before = "(empty)"
	}
	if field.After == "" {
		view.After = "(empty)"
	}
	return view
}

func stringValues(value any) []string {
	switch v := value.(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			out = append(out, displayValue(item))
		}
		return out
	}
	return nil
}

func keyPairs(value any) []string {
	keys, _ := value.(map[string][]string)
	var out []string
	for _, name := range sortedMapKeys(keys) {
		for _, v := range keys[name] {
			out = append(out, name+" = "+v)
		}
	}
	return out
}

func (s *Server) linkLabels(ctx context.Context, value any) []string {
	links, _ := value.([]domain.Link)
	out := make([]string, 0, len(links))
	for _, link := range links {
		target := link.Target
		if entry, err := s.store.EntryAny(ctx, link.Target); err == nil {
			target = entry.Slug
		}
		out = append(out, link.Relation+" → "+target)
	}
	return out
}

// setDiff returns the values only in after (added) and only in before
// (removed), in input order.
func setDiff(before, after []string) (added, removed []string) {
	inBefore := make(map[string]bool, len(before))
	for _, v := range before {
		inBefore[v] = true
	}
	inAfter := make(map[string]bool, len(after))
	for _, v := range after {
		inAfter[v] = true
		if !inBefore[v] {
			added = append(added, v)
		}
	}
	for _, v := range before {
		if !inAfter[v] {
			removed = append(removed, v)
		}
	}
	return added, removed
}

func checksPanel(c *domain.Change) checksPanelData {
	panel := checksPanelData{ChangeID: c.ID, Checks: c.Checks, Summary: checkSummaryFor(c)}
	if c.Status == domain.ChangePending || c.Status == domain.ChangeChecking {
		panel.Checking = true
	}
	for _, run := range c.Checks {
		if run.Status == domain.CheckQueuedAfterForce || run.Status == domain.CheckRunning {
			panel.Checking = true
		}
	}
	return panel
}

func (s *Server) handleUIChange(w http.ResponseWriter, r *http.Request) {
	s.renderChangePage(w, r, r.PathValue("id"), http.StatusOK, "")
}

func (s *Server) renderChangePage(w http.ResponseWriter, r *http.Request, id string, status int, message string) {
	c, err := s.changes.Get(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.renderUIError(w, r, http.StatusNotFound, "Change not found", "That change ID does not exist.")
			return
		}
		s.renderUIError(w, r, http.StatusInternalServerError, "Change unavailable", err.Error())
		return
	}
	if !s.canReadChange(r, c) {
		s.renderUIError(w, r, http.StatusNotFound, "Change not found", "That change ID does not exist.")
		return
	}
	data := s.changeViewData(r.Context(), c)
	data.Error = message
	page := s.newUIPage(r, "Change "+c.ID, "review")
	page.Data = data
	if status == 0 {
		status = http.StatusOK
	}
	s.renderUI(w, r, status, "change", page)
}

func (s *Server) actionErrorStatus(err error) int {
	switch {
	case errors.Is(err, store.ErrInvalid):
		return http.StatusUnprocessableEntity
	case errors.Is(err, store.ErrPermission):
		return http.StatusForbidden
	case errors.Is(err, store.ErrStale):
		return http.StatusConflict
	default:
		return http.StatusInternalServerError
	}
}

func (s *Server) handleUIApprove(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sessionID := ""
	if session := sessionFrom(r.Context()); session != nil && session.AccountID != "" && session.TokenID == "" && session.Kind == "active" {
		sessionID = session.ID
	}
	applied, err := s.changes.ApproveFromAccountSession(r.Context(), id, s.author(r), strings.TrimSpace(r.FormValue("note")), sessionID)
	if err != nil {
		s.renderChangePage(w, r, id, s.actionErrorStatus(err), err.Error())
		return
	}
	http.Redirect(w, r, "/admin/changes/"+applied.ID+"?notice=Approved+and+applied", http.StatusSeeOther)
}

func (s *Server) handleUIReject(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	sessionID := ""
	if session := sessionFrom(r.Context()); session != nil && session.AccountID != "" && session.TokenID == "" && session.Kind == "active" {
		sessionID = session.ID
	}
	if err := s.changes.RejectFromAccountSession(r.Context(), id, s.author(r), strings.TrimSpace(r.FormValue("reason")), sessionID); err != nil {
		s.renderChangePage(w, r, id, s.actionErrorStatus(err), err.Error())
		return
	}
	http.Redirect(w, r, "/admin/changes/"+id+"?notice=Rejected", http.StatusSeeOther)
}

func (s *Server) handleUIRecheck(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.changes.Recheck(r.Context(), id); err != nil {
		s.renderChangePage(w, r, id, s.actionErrorStatus(err), err.Error())
		return
	}
	http.Redirect(w, r, "/admin/changes/"+id+"?notice=Recheck+queued", http.StatusSeeOther)
}

func (s *Server) handleUIForce(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if r.FormValue("ack") != "1" {
		s.renderChangePage(w, r, id, http.StatusUnprocessableEntity, "Force needs the risk acknowledgement.")
		return
	}
	if _, err := s.changes.Force(r.Context(), id, s.author(r), strings.TrimSpace(r.FormValue("reason"))); err != nil {
		s.renderChangePage(w, r, id, s.actionErrorStatus(err), err.Error())
		return
	}
	http.Redirect(w, r, "/admin/changes/"+id+"?notice=Forced+and+applied", http.StatusSeeOther)
}

func (s *Server) handleUIChangeChecks(w http.ResponseWriter, r *http.Request) {
	c, err := s.changes.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		http.Error(w, "change not found", http.StatusNotFound)
		return
	}
	if !s.canReadChange(r, c) {
		http.Error(w, "change not found", http.StatusNotFound)
		return
	}
	panel := checksPanel(c)
	if token := tokenFrom(r.Context()); token != nil && token.HasScope(store.ScopeAdmin) {
		panel.ShowLogs = true
	}
	if !panel.Checking && r.Header.Get("HX-Request") != "" {
		// The poll found a terminal state: reload the page so the decision
		// bar and structure reflect it. A page that renders in a terminal
		// state does not poll, so this cannot loop.
		w.Header().Set("HX-Refresh", "true")
	}
	s.renderFragment(w, r, "checks_fragment", panel)
}

func (s *Server) handleUIWithdraw(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.changes.Withdraw(r.Context(), id, s.author(r)); err != nil {
		s.renderChangePage(w, r, id, s.actionErrorStatus(err), err.Error())
		return
	}
	http.Redirect(w, r, "/admin/changes/"+id+"?notice=Withdrawn", http.StatusSeeOther)
}

type changelogData struct {
	Entries []domain.LogEntry
	Entry   string
}

func (s *Server) handleUIChangelog(w http.ResponseWriter, r *http.Request) {
	entries, err := s.store.Changelog(r.Context(), store.ChangelogFilter{Limit: 500})
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Changelog unavailable", err.Error())
		return
	}
	entry := strings.TrimSpace(r.URL.Query().Get("entry"))
	data := changelogData{Entry: entry}
	for _, item := range entries {
		if entry != "" && item.EntryID != entry && item.Slug != entry {
			continue
		}
		data.Entries = append(data.Entries, item)
		if len(data.Entries) >= 300 {
			break
		}
	}
	page := s.newUIPage(r, "Changelog", "changelog")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "changelog", page)
}

type auditData struct {
	Entries []store.AuditEntry
	Actor   string
	Action  string
	Target  string
}

func (s *Server) handleUIAudit(w http.ResponseWriter, r *http.Request) {
	entries, err := s.store.AuditList(r.Context(), 1000, 0)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Audit unavailable", err.Error())
		return
	}
	actor := strings.TrimSpace(r.URL.Query().Get("actor"))
	action := strings.TrimSpace(r.URL.Query().Get("action"))
	target := strings.TrimSpace(r.URL.Query().Get("target"))
	data := auditData{Actor: actor, Action: action, Target: target}
	for _, entry := range entries {
		if actor != "" && !containsFold(entry.ActorID, actor) && !containsFold(entry.ActorName, actor) {
			continue
		}
		if action != "" && !containsFold(entry.Action, action) {
			continue
		}
		if target != "" && !containsFold(entry.Target, target) {
			continue
		}
		data.Entries = append(data.Entries, entry)
		if len(data.Entries) >= 300 {
			break
		}
	}
	page := s.newUIPage(r, "Audit", "audit")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "audit", page)
}

func containsFold(value, needle string) bool {
	return strings.Contains(strings.ToLower(value), strings.ToLower(needle))
}
