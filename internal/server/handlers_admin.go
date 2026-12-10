package server

import (
	"net/http"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func (s *Server) handleCreateType(w http.ResponseWriter, r *http.Request) {
	var req api.TypeWriteRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if req.BaseRev != "" {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "create does not take a base_rev", nil)
		return
	}
	if req.Type.Name == "" {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "type.name is required", nil)
		return
	}
	created, err := s.store.PutType(r.Context(), &req.Type, "", s.actor(r))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, *created)
}

func (s *Server) handleUpdateType(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req api.TypeWriteRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if req.Type.Name == "" {
		req.Type.Name = name
	}
	if req.Type.Name != name {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "type.name must match the path", nil)
		return
	}
	if req.BaseRev == "" {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "base_rev is required", nil)
		return
	}
	updated, err := s.store.PutType(r.Context(), &req.Type, req.BaseRev, s.actor(r))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, *updated)
}

func (s *Server) handleDeleteType(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteType(r.Context(), r.PathValue("name"), s.actor(r)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	var req api.KeyWriteRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if req.BaseRev != "" {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "create does not take a base_rev", nil)
		return
	}
	if req.Key.Name == "" {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "key.name is required", nil)
		return
	}
	created, err := s.store.PutKey(r.Context(), &req.Key, "", s.actor(r))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, *created)
}

func (s *Server) handleUpdateKey(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req api.KeyWriteRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if req.Key.Name == "" {
		req.Key.Name = name
	}
	if req.Key.Name != name {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "key.name must match the path", nil)
		return
	}
	if req.BaseRev == "" {
		writeError(w, r, http.StatusBadRequest, api.CodeInput, "base_rev is required", nil)
		return
	}
	updated, err := s.store.PutKey(r.Context(), &req.Key, req.BaseRev, s.actor(r))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, *updated)
}

func (s *Server) handleDeleteKey(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteKey(r.Context(), r.PathValue("name"), s.actor(r)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := s.store.Tokens(r.Context())
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	out := make([]api.TokenView, 0, len(tokens))
	for _, token := range tokens {
		out = append(out, tokenView(token))
	}
	writeJSON(w, http.StatusOK, api.TokensResponse{Tokens: out})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request) {
	var req api.TokenCreateRequest
	if !s.decodeJSON(w, r, &req) {
		return
	}
	if !canDelegateToken(tokenFrom(r.Context()), req.Role, req.Scopes) {
		writeError(w, r, http.StatusForbidden, api.CodePermission, "cannot grant scopes you do not hold", nil)
		return
	}
	plain, token, err := s.store.CreateToken(r.Context(), req.Name, req.Role, req.Scopes, s.actor(r))
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, api.TokenCreateResponse{Token: plain, Meta: tokenView(token)})
}

// Account credentials cannot mint a service credential with broader scopes.
// Legacy service tokens retain their existing administrative behaviour.
func canDelegateToken(token *store.Token, role string, scopes []string) bool {
	if token == nil {
		return false
	}
	if token.AccountID == "" {
		return true
	}
	switch role {
	case "admin":
		scopes = []string{store.ScopeRead, store.ScopePropose, store.ScopeReview, store.ScopeAdmin, store.ScopeForce}
	case "client":
		scopes = []string{store.ScopeRead, store.ScopePropose}
	}
	for _, scope := range scopes {
		if !token.HasScope(scope) {
			return false
		}
	}
	return true
}

func (s *Server) handleRevokeToken(w http.ResponseWriter, r *http.Request) {
	if err := s.store.RevokeToken(r.Context(), r.PathValue("id"), s.actor(r)); err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request) {
	limit, err := queryIntDefault(r, "limit", 100, 1000)
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	offset, err := queryIntDefault(r, "offset", 0, 0)
	if err != nil {
		s.inputError(w, r, err)
		return
	}
	entries, err := s.store.AuditList(r.Context(), limit, offset)
	if err != nil {
		s.writeStoreError(w, r, err)
		return
	}
	out := make([]api.AuditView, 0, len(entries))
	for _, entry := range entries {
		out = append(out, api.AuditView{
			ID: entry.ID, Time: entry.Time, ActorID: entry.ActorID, ActorName: entry.ActorName,
			CredentialID: entry.CredentialID,
			Action:       entry.Action, Target: entry.Target, Detail: entry.Detail, RequestID: entry.RequestID,
		})
	}
	writeJSON(w, http.StatusOK, api.AuditResponse{Entries: out})
}

func tokenView(token *store.Token) api.TokenView {
	return api.TokenView{
		ID: token.ID, Name: token.Name, Role: token.Role, Scopes: token.Scopes,
		Prefix: token.Prefix, CreatedAt: token.CreatedAt, LastUsedAt: token.LastUsedAt,
		AccountID: token.AccountID,
		Disabled:  token.Disabled, RevokedAt: token.RevokedAt,
	}
}

func (s *Server) actor(r *http.Request) store.Actor {
	return actorOfToken(tokenFrom(r.Context()))
}

func actorOfToken(token *store.Token) store.Actor {
	if token == nil {
		return store.Actor{}
	}
	actor := store.Actor{ID: token.PrincipalID(), Name: token.ActorName()}
	if token.AccountID != "" && token.ID != token.AccountID {
		actor.CredentialID = token.ID
	}
	return actor
}
