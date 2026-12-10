package server

import (
	"net/http"
	"sort"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/check"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func (s *Server) handleCreateChange(w http.ResponseWriter, r *http.Request) {
	var req api.ChangeCreateRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	ops := make([]change.InputOp, 0, len(req.Ops))
	for _, op := range req.Ops {
		ops = append(ops, change.InputOp{
			Op: domain.OpKind(op.Op), EntryID: op.EntryID, BaseRev: op.BaseRev, Entry: op.Entry,
		})
	}
	token := tokenFrom(r.Context())
	author := authorOf(token)
	var assistance *domain.Assistance
	if req.AgentAssisted {
		assistance = &domain.Assistance{Source: "agent", PrincipalID: author.ID}
	}
	created, err := s.changes.Create(r.Context(), change.CreateRequest{
		ID: req.ID, Message: req.Message, Ops: ops, Assistance: assistance,
	}, author)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleChanges(w http.ResponseWriter, r *http.Request) {
	token := tokenFrom(r.Context())
	filter := store.ChangeFilter{Limit: 50}
	if token != nil && (token.HasScope(store.ScopeReview) || token.HasScope(store.ScopeAdmin)) &&
		(r.URL.Query().Get("review") == "1" || r.URL.Query().Get("all") == "1") {
		// all changes
	} else if token != nil {
		filter.AuthorID = token.PrincipalID()
	}
	if raw := r.URL.Query().Get("status"); raw != "" {
		for _, status := range strings.Split(raw, ",") {
			if status != "" {
				filter.Statuses = append(filter.Statuses, status)
			}
		}
	}
	limit, err := queryIntDefault(r, "limit", 50, 500)
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	offset, err := queryIntDefault(r, "offset", 0, 0)
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	filter.Limit, filter.Offset = limit, offset
	changes, err := s.changes.List(r.Context(), filter)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	out := make([]domain.Change, 0, len(changes))
	for _, c := range changes {
		out = append(out, *c)
	}
	writeJSON(w, http.StatusOK, api.ChangesResponse{Changes: out})
}

func (s *Server) handleChange(w http.ResponseWriter, r *http.Request) {
	c, err := s.changes.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if !s.canReadChange(r, c) {
		writeError(w, r, http.StatusNotFound, api.CodeExists, "change not found", nil)
		return
	}
	diff := change.BuildDiff(c)
	writeJSON(w, http.StatusOK, api.ChangeDetailResponse{Change: *c, Diff: diff.Ops, TextDiff: diff.Text})
}

func (s *Server) handleWithdraw(w http.ResponseWriter, r *http.Request) {
	token := tokenFrom(r.Context())
	if err := s.changes.Withdraw(r.Context(), r.PathValue("id"), authorOf(token)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.returnChange(w, r, http.StatusOK)
}

func (s *Server) handleRecheck(w http.ResponseWriter, r *http.Request) {
	c, err := s.changes.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if !s.canReadChange(r, c) {
		writeError(w, r, http.StatusNotFound, api.CodeExists, "change not found", nil)
		return
	}
	if err := s.changes.Recheck(r.Context(), r.PathValue("id")); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.returnChange(w, r, http.StatusAccepted)
}

func (s *Server) handleApprove(w http.ResponseWriter, r *http.Request) {
	var req api.DecisionRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	token := tokenFrom(r.Context())
	applied, err := s.changes.Approve(r.Context(), r.PathValue("id"), authorOf(token), req.Note)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, applied)
}

func (s *Server) handleReject(w http.ResponseWriter, r *http.Request) {
	var req api.DecisionRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	token := tokenFrom(r.Context())
	if err := s.changes.Reject(r.Context(), r.PathValue("id"), authorOf(token), req.Reason); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	s.returnChange(w, r, http.StatusOK)
}

func (s *Server) handleForce(w http.ResponseWriter, r *http.Request) {
	var req api.DecisionRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	token := tokenFrom(r.Context())
	applied, err := s.changes.Force(r.Context(), r.PathValue("id"), authorOf(token), req.Reason)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, applied)
}

func (s *Server) returnChange(w http.ResponseWriter, r *http.Request, status int) {
	c, err := s.changes.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, status, c)
}

func (s *Server) canReadChange(r *http.Request, c *domain.Change) bool {
	token := tokenFrom(r.Context())
	if token == nil {
		return false
	}
	return token.PrincipalID() == c.Author.ID || token.HasScope(store.ScopeReview) || token.HasScope(store.ScopeAdmin)
}

func authorOf(token *store.Token) domain.Author {
	if token == nil {
		return domain.Author{}
	}
	author := domain.Author{ID: token.PrincipalID(), Name: token.ActorName()}
	if token.AccountID != "" && token.ID != token.AccountID {
		author.CredentialID = token.ID
	}
	return author
}

// --- checks and check sets ---------------------------------------------

func (s *Server) handleChecks(w http.ResponseWriter, r *http.Request) {
	definitions, err := check.Definitions(r.Context(), s.store)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	names := make([]string, 0, len(definitions))
	for name := range definitions {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]check.Definition, 0, len(names))
	for _, name := range names {
		out = append(out, definitions[name])
	}
	writeJSON(w, http.StatusOK, map[string]any{"checks": out})
}

func (s *Server) handleCheck(w http.ResponseWriter, r *http.Request) {
	definition, err := check.DefinitionByName(r.Context(), s.store, r.PathValue("name"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, definition)
}

func (s *Server) handleCreateCheck(w http.ResponseWriter, r *http.Request) {
	var definition check.Definition
	if !s.decodeJSON(w, r, &definition) {
		return
	}
	if definition.Name == "" {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "check name is required", nil)
		return
	}
	if err := definition.Validate(); err != nil {
		writeError(w, r, http.StatusUnprocessableEntity, api.CodeSchema, err.Error(), nil)
		return
	}
	if err := check.SaveDefinition(r.Context(), s.store, definition, s.actor(r)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, definition)
}

func (s *Server) handleUpdateCheck(w http.ResponseWriter, r *http.Request) {
	var definition check.Definition
	if !s.decodeJSON(w, r, &definition) {
		return
	}
	if definition.Name == "" {
		definition.Name = r.PathValue("name")
	}
	if definition.Name != r.PathValue("name") {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "check name must match the path", nil)
		return
	}
	if err := definition.Validate(); err != nil {
		writeError(w, r, http.StatusUnprocessableEntity, api.CodeSchema, err.Error(), nil)
		return
	}
	if err := check.SaveDefinition(r.Context(), s.store, definition, s.actor(r)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, definition)
}

func (s *Server) handleDeleteCheck(w http.ResponseWriter, r *http.Request) {
	if err := check.DeleteDefinition(r.Context(), s.store, r.PathValue("name"), s.actor(r)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCheckSets(w http.ResponseWriter, r *http.Request) {
	sets, err := check.Sets(r.Context(), s.store)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	names := make([]string, 0, len(sets))
	for name := range sets {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]check.Set, 0, len(names))
	for _, name := range names {
		out = append(out, sets[name])
	}
	writeJSON(w, http.StatusOK, map[string]any{"check_sets": out})
}

func (s *Server) handleCheckSet(w http.ResponseWriter, r *http.Request) {
	set, err := check.SetByName(r.Context(), s.store, r.PathValue("name"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, set)
}

func (s *Server) handleCreateCheckSet(w http.ResponseWriter, r *http.Request) {
	var set check.Set
	if !s.decodeJSON(w, r, &set) {
		return
	}
	if set.Name == "" {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "check set name is required", nil)
		return
	}
	if err := check.SaveSet(r.Context(), s.store, set, s.actor(r)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, set)
}

func (s *Server) handleUpdateCheckSet(w http.ResponseWriter, r *http.Request) {
	var set check.Set
	if !s.decodeJSON(w, r, &set) {
		return
	}
	if set.Name == "" {
		set.Name = r.PathValue("name")
	}
	if set.Name != r.PathValue("name") {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "check set name must match the path", nil)
		return
	}
	if err := check.SaveSet(r.Context(), s.store, set, s.actor(r)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, set)
}

func (s *Server) handleDeleteCheckSet(w http.ResponseWriter, r *http.Request) {
	if err := check.DeleteSet(r.Context(), s.store, r.PathValue("name"), s.actor(r)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestCheck(w http.ResponseWriter, r *http.Request) {
	var req struct {
		EntryID string `json:"entry_id"`
	}
	if !s.decodeJSON(w, r, &req) {
		return
	}
	definition, err := check.DefinitionByName(r.Context(), s.store, r.PathValue("name"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	entry, err := s.store.Entry(r.Context(), req.EntryID)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	snapshot, err := s.store.Snapshot(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	change := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: "chg_01arz3ndektsv4rrffq69g5fav", Author: domain.Author{ID: "test", Name: "test"},
		Message: "test check", Ops: []domain.Op{{Op: domain.OpAdd, EntryID: entry.ID, After: entry}},
	}
	// The service's runner shares the workers gate and the checks settings.
	run := s.changes.Runner().RunDefinition(r.Context(), change, snapshot, *definition)
	writeJSON(w, http.StatusOK, run)
}
