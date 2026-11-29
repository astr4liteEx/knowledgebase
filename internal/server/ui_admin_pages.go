package server

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"github.com/astr4liteEx/kb/internal/domain"
	"github.com/astr4liteEx/kb/internal/store"
	"github.com/astr4liteEx/kb/internal/version"
)

// --- types --------------------------------------------------------------

type typeRow struct {
	Type       *domain.Type
	EntryCount int
}

type typesData struct {
	Types []typeRow
}

func (s *Server) handleUITypes(w http.ResponseWriter, r *http.Request) {
	types, err := s.store.Types(r.Context())
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Types unavailable", err.Error())
		return
	}
	data := typesData{}
	for _, typ := range types {
		page, err := s.store.ListEntries(r.Context(), store.EntryFilter{Type: typ.Name, Limit: 1})
		if err != nil {
			s.renderUIError(w, r, http.StatusInternalServerError, "Types unavailable", err.Error())
			return
		}
		data.Types = append(data.Types, typeRow{Type: typ, EntryCount: page.Total})
	}
	page := s.newUIPage(r, "Types", "types")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "types", page)
}

func validationOrError(err error) (domain.Problems, string) {
	var validation *store.ValidationError
	if errors.As(err, &validation) {
		return validation.Problems, ""
	}
	return nil, err.Error()
}

// --- keys ---------------------------------------------------------------

type keyRow struct {
	Key   *domain.KeyDef
	Usage int
}

type keysData struct {
	Keys []keyRow
}

func (s *Server) handleUIKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.store.Keys(r.Context())
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Keys unavailable", err.Error())
		return
	}
	data := keysData{}
	for _, key := range keys {
		usage, _ := s.store.KeyUsage(r.Context(), key.Name)
		data.Keys = append(data.Keys, keyRow{Key: key, Usage: usage})
	}
	page := s.newUIPage(r, "Keys", "keys")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "keys", page)
}

type keyEditData struct {
	Key      *domain.KeyDef
	IsNew    bool
	Usage    int
	BoundTo  []string
	Problems domain.Problems
	Error    string
}

// keyBoundTo lists the types that bind a key.
func (s *Server) keyBoundTo(r *http.Request, name string) []string {
	types, err := s.store.Types(r.Context())
	if err != nil {
		return nil
	}
	var out []string
	for _, typ := range types {
		for _, binding := range typ.Keys {
			if binding.Name == name {
				out = append(out, typ.Name)
			}
		}
	}
	return out
}

func (s *Server) handleUIKeyNew(w http.ResponseWriter, r *http.Request) {
	key := &domain.KeyDef{Kind: domain.KindKey, SchemaVersion: domain.SchemaVersion}
	page := s.newUIPage(r, "New key", "keys")
	page.Data = keyEditData{Key: key, IsNew: true}
	s.renderUI(w, r, http.StatusOK, "key_edit", page)
}

func (s *Server) handleUIKeyEdit(w http.ResponseWriter, r *http.Request) {
	key, err := s.store.Key(r.Context(), r.PathValue("name"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Key not found", "That key is not registered.")
		return
	}
	usage, _ := s.store.KeyUsage(r.Context(), key.Name)
	page := s.newUIPage(r, "Key "+key.Name, "keys")
	page.Data = keyEditData{Key: key, Usage: usage, BoundTo: s.keyBoundTo(r, key.Name)}
	s.renderUI(w, r, http.StatusOK, "key_edit", page)
}

func (s *Server) handleUIKeySave(w http.ResponseWriter, r *http.Request) {
	pathName := r.PathValue("name")
	isNew := pathName == ""
	name := strings.TrimSpace(r.FormValue("name"))
	if !isNew {
		name = pathName
	}
	key := &domain.KeyDef{
		Kind: domain.KindKey, SchemaVersion: domain.SchemaVersion,
		Name: name, Title: strings.TrimSpace(r.FormValue("title")),
		Description: strings.TrimSpace(formText(r, "description")),
		Input:       strings.TrimSpace(r.FormValue("input")),
		Normalize:   domain.NormalizeMode(strings.TrimSpace(r.FormValue("normalize"))),
		Pattern:     strings.TrimSpace(r.FormValue("pattern")),
	}
	baseRev := ""
	if !isNew {
		baseRev = r.FormValue("base_rev")
	}
	saved, err := s.store.PutKey(r.Context(), key, baseRev, s.actor(r))
	if err != nil {
		problems, message := validationOrError(err)
		usage, _ := s.store.KeyUsage(r.Context(), name)
		page := s.newUIPage(r, "Key "+name, "keys")
		page.Data = keyEditData{Key: key, IsNew: isNew, Usage: usage, Problems: problems, Error: message}
		s.renderUI(w, r, http.StatusUnprocessableEntity, "key_edit", page)
		return
	}
	http.Redirect(w, r, "/admin/keys/"+saved.Name+"?notice=Saved", http.StatusSeeOther)
}

func (s *Server) handleUIKeyDelete(w http.ResponseWriter, r *http.Request) {
	key, err := s.store.Key(r.Context(), r.PathValue("name"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Key not found", "That key is not registered.")
		return
	}
	usage, _ := s.store.KeyUsage(r.Context(), key.Name)
	page := s.newUIPage(r, "Delete key "+key.Name, "keys")
	page.Data = keyEditData{Key: key, Usage: usage, BoundTo: s.keyBoundTo(r, key.Name)}
	s.renderUI(w, r, http.StatusOK, "key_delete", page)
}

func (s *Server) handleUIKeyDeleteSubmit(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.store.DeleteKey(r.Context(), name, s.actor(r)); err != nil {
		problems, message := validationOrError(err)
		key, _ := s.store.Key(r.Context(), name)
		if key == nil {
			key = &domain.KeyDef{Name: name}
		}
		page := s.newUIPage(r, "Delete key "+name, "keys")
		page.Data = keyEditData{Key: key, Problems: problems, Error: message}
		s.renderUI(w, r, http.StatusConflict, "key_delete", page)
		return
	}
	http.Redirect(w, r, "/admin/keys?notice=Key+deleted", http.StatusSeeOther)
}

// --- checks and sets ----------------------------------------------------

type deleteConfirmData struct {
	Title    string
	Name     string
	Text     string
	Action   string
	Button   string
	Cancel   string
	Blocked  bool
	Problems domain.Problems
	Error    string
}

// --- tokens -------------------------------------------------------------

type tokenCreated struct {
	Plain string
	Meta  *store.Token
}

type tokensData struct {
	Tokens  []*store.Token
	Created *tokenCreated
	Error   string
}

func (s *Server) tokensData(r *http.Request) tokensData {
	tokens, _ := s.store.Tokens(r.Context())
	return tokensData{Tokens: tokens}
}

func (s *Server) handleUITokens(w http.ResponseWriter, r *http.Request) {
	page := s.newUIPage(r, "Tokens", "tokens")
	page.Data = s.tokensData(r)
	s.renderUI(w, r, http.StatusOK, "tokens", page)
}

func (s *Server) handleUITokenCreate(w http.ResponseWriter, r *http.Request) {
	scopes := splitCSV(r.FormValue("scopes"))
	plain, token, err := s.store.CreateToken(r.Context(), strings.TrimSpace(r.FormValue("name")), strings.TrimSpace(r.FormValue("role")), scopes, s.actor(r))
	if err != nil {
		data := s.tokensData(r)
		data.Error = err.Error()
		page := s.newUIPage(r, "Tokens", "tokens")
		page.Data = data
		s.renderUI(w, r, http.StatusUnprocessableEntity, "tokens", page)
		return
	}
	data := s.tokensData(r)
	data.Created = &tokenCreated{Plain: plain, Meta: token}
	page := s.newUIPage(r, "Token created", "tokens")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "tokens", page)
}

func (s *Server) handleUITokenRevoke(w http.ResponseWriter, r *http.Request) {
	token, err := s.store.Token(r.Context(), r.PathValue("id"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Token not found", "That token does not exist.")
		return
	}
	page := s.newUIPage(r, "Revoke token", "tokens")
	page.Data = deleteConfirmData{
		Title: "Revoke token", Name: token.Name + " (" + token.Prefix + "…)",
		Text:   "Revoking this token deletes its sessions. The action cannot be undone; create a new token instead.",
		Action: "/admin/tokens/" + token.ID + "/revoke", Button: "Revoke token", Cancel: "/admin/tokens",
	}
	s.renderUI(w, r, http.StatusOK, "delete_confirm", page)
}

func (s *Server) handleUITokenRevokeSubmit(w http.ResponseWriter, r *http.Request) {
	if err := s.store.RevokeToken(r.Context(), r.PathValue("id"), s.actor(r)); err != nil {
		s.renderUIError(w, r, http.StatusUnprocessableEntity, "Revoke refused", err.Error())
		return
	}
	http.Redirect(w, r, "/admin/tokens?notice=Token+revoked", http.StatusSeeOther)
}

// --- settings -----------------------------------------------------------

type settingRow struct {
	Key   string
	Value string
}

type settingsData struct {
	Version      string
	API          int
	Schema       int
	BaseURL      string
	Listen       string
	DataDir      string
	DBPath       string
	DBBytes      int64
	FTS          bool
	Workers      int
	CheckTimeout string
	ChangeBudget string
	GlobalSet    string
	SettingRows  []settingRow
	Error        string
}

func (s *Server) handleUISettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.Settings(r.Context())
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Settings unavailable", err.Error())
		return
	}
	data := settingsData{
		Version: version.Get(), API: 1, Schema: domain.SchemaVersion,
		BaseURL: s.cfg.BaseURL, Listen: s.cfg.Listen, DataDir: s.cfg.DataDir,
		DBPath: s.cfg.DBPath(), FTS: s.store.FTS(),
		Workers: s.cfg.Checks.Workers, CheckTimeout: s.cfg.Checks.Timeout,
		ChangeBudget: s.cfg.Checks.ChangeBudget,
	}
	if info, err := os.Stat(s.cfg.DBPath()); err == nil {
		data.DBBytes = info.Size()
	}
	for _, key := range sortedMapKeys(settings) {
		data.SettingRows = append(data.SettingRows, settingRow{Key: key, Value: settings[key]})
		if key == "checks.global_set" {
			data.GlobalSet = settings[key]
		}
	}
	if data.GlobalSet == "" {
		data.GlobalSet = "baseline"
	}
	page := s.newUIPage(r, "Settings", "settings")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "settings", page)
}
