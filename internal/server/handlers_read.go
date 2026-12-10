package server

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/internal/version"
)

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, api.HealthResponse{Status: "ok"})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if err := s.store.Health(r.Context()); err != nil {
		writeError(w, r, http.StatusServiceUnavailable, api.CodeUnavailable, "database is not ready", nil)
		return
	}
	writeJSON(w, http.StatusOK, api.HealthResponse{Status: "ready"})
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	cursor, err := s.store.Cursor(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	capabilities := []string{"agent-assistance-v1", "live", "lookup", "sync", api.CapabilityDefinitionTombstones}
	if s.store.FTS() {
		capabilities = append(capabilities, "fts5")
	} else {
		capabilities = append(capabilities, "search-like")
	}
	if s.cfg.Checks.Disabled {
		capabilities = append(capabilities, "checks-disabled")
	}
	if s.lifecycle != nil {
		capabilities = append(capabilities, "lifecycle")
	}
	if s.softwareLifecycle != nil {
		capabilities = append(capabilities, "lifecycle-software-v1")
	}
	writeJSON(w, http.StatusOK, domain.ServerInfo{
		Kind: domain.KindServerInfo, SchemaVersion: domain.SchemaVersion,
		Name: "knowledgebase", Version: version.Get(), API: 1, Cursor: cursor,
		Capabilities: capabilities,
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	token := tokenFrom(r.Context())
	if token == nil {
		writeError(w, r, http.StatusUnauthorized, api.CodeAuth, "missing token", nil)
		return
	}
	writeJSON(w, http.StatusOK, api.MeResponse{
		Name: token.Name, Role: token.Role, Scopes: token.Scopes,
		AccountID: token.AccountID, AccountName: token.PrincipalName,
	})
}

func (s *Server) handleEntries(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	limit, err := queryLimit(r)
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	offset, err := queryOffset(r)
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	filter := store.EntryFilter{
		Type: query.Get("type"),
		Tags: query["tag"], AllTags: query["all_tags"],
		KeyName: query.Get("key"), KeyValue: query.Get("value"),
		Query: query.Get("q"), Sort: query.Get("sort"),
		Limit: limit, Offset: offset,
	}
	page, err := s.store.ListEntries(r.Context(), filter)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	entries := make([]domain.Entry, 0, len(page.Entries))
	for _, entry := range page.Entries {
		entries = append(entries, *entry)
	}
	var next *string
	if offset+len(page.Entries) < page.Total {
		cursor := api.EncodeCursor(offset + len(page.Entries))
		next = &cursor
	}
	writeJSON(w, http.StatusOK, api.EntriesResponse{Entries: entries, Next: next, Total: page.Total})
}

func (s *Server) handleEntry(w http.ResponseWriter, r *http.Request) {
	entry, err := s.store.Entry(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	response := api.EntryResponse{Entry: *entry}
	if r.URL.Query().Get("incoming") == "1" {
		refs, err := s.store.IncomingLinks(r.Context(), entry.ID)
		if err != nil {
			s.writeStoreError(w, r, err)
			return
		}
		response.Incoming = refs
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	// The path names the entry by ID or slug; revisions are kept by ID.
	entry, err := s.store.EntryAny(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	limit, err := queryIntDefault(r, "limit", 50, 500)
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	revisions, err := s.store.History(r.Context(), entry.ID, limit)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if revisions == nil {
		revisions = []domain.Revision{}
	}
	writeJSON(w, http.StatusOK, api.HistoryResponse{Revisions: revisions})
}

// handleRevision returns one revision's entry snapshot. A revert restores it,
// and the client cannot build that op from the revision list alone.
func (s *Server) handleRevision(w http.ResponseWriter, r *http.Request) {
	entry, err := s.store.EntryAny(r.Context(), r.PathValue("id"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	revision, err := s.store.EntryVersion(r.Context(), entry.ID, r.PathValue("rev"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, revision)
}

func (s *Server) handleTypes(w http.ResponseWriter, r *http.Request) {
	types, err := s.store.Types(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	out := make([]domain.Type, 0, len(types))
	for _, typ := range types {
		out = append(out, *typ)
	}
	writeJSON(w, http.StatusOK, api.TypesResponse{Types: out})
}

func (s *Server) handleType(w http.ResponseWriter, r *http.Request) {
	typ, err := s.store.Type(r.Context(), r.PathValue("name"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, *typ)
}

func (s *Server) handleTypeSchema(w http.ResponseWriter, r *http.Request) {
	typ, err := s.store.Type(r.Context(), r.PathValue("name"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, api.GenerateTypeSchema(typ))
}

func (s *Server) handleKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.Keys(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	out := make([]domain.KeyDef, 0, len(keys))
	for _, key := range keys {
		out = append(out, *key)
	}
	writeJSON(w, http.StatusOK, api.KeysResponse{Keys: out})
}

func (s *Server) handleKey(w http.ResponseWriter, r *http.Request) {
	key, err := s.store.Key(r.Context(), r.PathValue("name"))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, *key)
}

func (s *Server) handleTags(w http.ResponseWriter, r *http.Request) {
	counts, err := s.store.TagCounts(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	out := make([]api.TagCount, 0, len(counts))
	for _, count := range counts {
		out = append(out, api.TagCount{Tag: count.Tag, Count: count.Count})
	}
	writeJSON(w, http.StatusOK, api.TagsResponse{Tags: out})
}

// handleLog is the changelog, newest first. since is a sequence number or an
// RFC 3339 time; until is a time; entry is an entry ID or slug; type is a
// type name. Every filter narrows the rows; the times are inclusive.
func (s *Server) handleLog(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	filter := store.ChangelogFilter{Entry: query.Get("entry"), Type: query.Get("type")}
	if raw := query.Get("since"); raw != "" {
		if seq, err := strconv.ParseInt(raw, 10, 64); err == nil && seq >= 0 {
			filter.SinceSeq = seq
		} else if t, err := queryTime(raw); err == nil {
			filter.SinceTime = t
		} else {
			s.inputError(w, r, fmt.Errorf("since must be a sequence number or an RFC 3339 time"))
			return
		}
	}
	if raw := query.Get("until"); raw != "" {
		t, err := queryTime(raw)
		if err != nil {
			s.inputError(w, r, fmt.Errorf("until must be an RFC 3339 time"))
			return
		}
		filter.UntilTime = t
	}
	limit, err := queryIntDefault(r, "limit", 100, 1000)
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	filter.Limit = limit
	entries, err := s.store.Changelog(r.Context(), filter)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if entries == nil {
		entries = []domain.LogEntry{}
	}
	writeJSON(w, http.StatusOK, api.LogResponse{Entries: entries})
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	since, err := querySince(r)
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	limit, err := queryIntDefault(r, "limit", 2000, 5000)
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	batch, err := s.store.Sync(r.Context(), since, limit)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	response := api.SyncResponse{
		Cursor: batch.Cursor, More: batch.More,
		Types:   make([]api.SyncType, 0, len(batch.Types)),
		Keys:    make([]api.SyncKey, 0, len(batch.Keys)),
		Entries: make([]api.SyncEntry, 0, len(batch.Entries)),
		Deleted: make([]api.DeletedEntry, 0, len(batch.Deleted)),
	}
	for _, typ := range batch.Types {
		response.Types = append(response.Types, api.SyncType{Record: typ.Type, UpdatedSeq: typ.UpdatedSeq})
	}
	for _, key := range batch.Keys {
		response.Keys = append(response.Keys, api.SyncKey{Record: key.Key, UpdatedSeq: key.UpdatedSeq})
	}
	for _, entry := range batch.Entries {
		response.Entries = append(response.Entries, api.SyncEntry{Record: entry.Entry, UpdatedSeq: entry.UpdatedSeq})
	}
	for _, deleted := range batch.Deleted {
		response.Deleted = append(response.Deleted, api.DeletedEntry{ID: deleted.ID, Seq: deleted.Seq})
	}
	for _, deleted := range batch.DeletedTypes {
		response.DeletedTypes = append(response.DeletedTypes, api.DeletedDefinition{Name: deleted.Name, Seq: deleted.Seq})
	}
	for _, deleted := range batch.DeletedKeys {
		response.DeletedKeys = append(response.DeletedKeys, api.DeletedDefinition{Name: deleted.Name, Seq: deleted.Seq})
	}
	writeJSON(w, http.StatusOK, response)
}

func (s *Server) handleLookup(w http.ResponseWriter, r *http.Request) {
	var req api.LookupRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if req.Key == "" {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "key is required", nil)
		return
	}
	if len(req.Values) == 0 {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "values must contain at least one value", nil)
		return
	}
	if len(req.Values) > 10000 {
		writeError(w, r, http.StatusRequestEntityTooLarge, api.CodeLimit, "at most 10000 values are allowed", nil)
		return
	}
	key, err := s.store.Key(r.Context(), req.Key)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	if req.Type != "" {
		if _, err := s.store.Type(r.Context(), req.Type); err != nil {
			s.writeStoreError(w, r, err)
			return
		}
	}
	values := make([]string, 0, len(req.Values))
	seen := make(map[string]bool, len(req.Values))
	var problems domain.Problems
	for _, raw := range req.Values {
		normal, p := domain.ValidateKeyValue(key, raw)
		if p.HasErrors() {
			problems = append(problems, p...)
			continue
		}
		if seen[normal] {
			continue
		}
		seen[normal] = true
		values = append(values, normal)
	}
	if problems.HasErrors() {
		s.writeStoreError(w, r, &store.ValidationError{Problems: problems})
		return
	}
	lookup, err := s.store.Lookup(r.Context(), req.Key, values, req.Type)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	matches := make([]api.LookupMatch, 0, len(lookup))
	for _, match := range lookup {
		entries := make([]domain.Entry, 0, len(match.Entries))
		for _, entry := range match.Entries {
			entries = append(entries, *entry)
		}
		matches = append(matches, api.LookupMatch{Value: match.Value, Entries: entries})
	}
	writeJSON(w, http.StatusOK, api.LookupResponse{Matches: matches})
}
