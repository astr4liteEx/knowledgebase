package server

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/astr4liteEx/knowledgebase/internal/assist"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func accountEditorSession(r *http.Request) *store.Session {
	session := sessionFrom(r.Context())
	if session == nil || session.AccountID == "" || session.TokenID != "" || session.Kind != "active" {
		return nil
	}
	return session
}

func (s *Server) configureAssistForm(r *http.Request, data *entryFormData) {
	if !data.IsNew || accountEditorSession(r) == nil {
		return
	}
	data.AIEnabled = s.assistant != nil
	// With drafting off the widget only appears for a draft generated before
	// it was turned off, which may still need to renew its receipt.
	data.AIVisible = data.AIEnabled || r.PostFormValue("ai_receipt") != ""
	if s.assistant != nil {
		data.AIModel = s.assistant.Model
	}
	data.ChecksDisabled = s.cfg.Checks.Disabled
}

// restoreAssistForm retains the author's exact field values across an
// assistance action or a failed submission, including invalid numeric input.
func (s *Server) restoreAssistForm(r *http.Request, data *entryFormData) {
	s.configureAssistForm(r, data)
	data.AIPrompt = formText(r, "ai_prompt")
	data.AIContext = formText(r, "ai_context")
	data.AIConsent = r.FormValue("ai_consent") == "1" &&
		r.FormValue("ai_disclosed_provider") == assist.Provider && r.FormValue("ai_disclosed_model") == data.AIModel
	data.AIReceipt = r.FormValue("ai_receipt")
	data.RawFields = make(map[string]string, len(data.Type.Fields))
	data.HasRawFields = true
	for _, field := range data.Type.Fields {
		data.RawFields[field.Name] = formText(r, "field."+field.Name)
	}
}

func (s *Server) assistFormFromPost(r *http.Request) (entryFormData, error) {
	if r.FormValue("base_rev") != "" {
		return entryFormData{}, fmt.Errorf("a new-entry editor is required")
	}
	typ, err := s.store.Type(r.Context(), r.FormValue("type"))
	if err != nil || !domain.IsEntryID(r.FormValue("entry_id")) {
		return entryFormData{}, fmt.Errorf("the editor type or entry ID is invalid")
	}
	entry, _ := entryFromForm(r, typ, r.FormValue("entry_id"), nil)
	entry.Title, entry.Slug, entry.Summary = r.FormValue("title"), r.FormValue("slug"), r.FormValue("summary")
	data := s.entryForm(typ, entry, true, "", nil, nil)
	data.TagsText, data.Message = r.FormValue("tags"), r.FormValue("message")
	data.ApplyIfChecks = r.FormValue("apply") == "1"
	for _, binding := range typ.Keys {
		data.KeyValues[binding.Name] = r.FormValue("key." + binding.Name)
	}
	for _, relation := range typ.Relations {
		data.LinkValues[relation.Name] = r.FormValue("link." + relation.Name)
	}
	s.restoreAssistForm(r, &data)
	return data, nil
}

func (s *Server) renderAssistForm(w http.ResponseWriter, r *http.Request, status int, data entryFormData) {
	page := s.newUIPage(r, "New "+data.Type.Title, "entries")
	page.Data = data
	s.renderUI(w, r, status, "entry_edit", page)
}

func (s *Server) renderAssistFormError(w http.ResponseWriter, r *http.Request, message string) {
	data, err := s.assistFormFromPost(r)
	if err != nil {
		s.renderUIError(w, r, http.StatusBadRequest, "Assisted draft unavailable", err.Error())
		return
	}
	data.AIError = message
	s.renderAssistForm(w, r, http.StatusUnprocessableEntity, data)
}

func (s *Server) handleUIAssistScan(w http.ResponseWriter, r *http.Request) {
	data, err := s.assistFormFromPost(r)
	if err != nil {
		s.renderUIError(w, r, http.StatusForbidden, "Local scan unavailable", err.Error())
		return
	}
	if accountEditorSession(r) == nil {
		data.AIError = "An approved account session is required. Your input is unchanged."
		s.renderAssistForm(w, r, http.StatusForbidden, data)
		return
	}
	if !data.AIEnabled {
		data.AIError = "AI drafting is disabled."
	} else if found, err := assist.Preflight(data.AIPrompt, data.AIContext); err != nil {
		data.AIError = "Local scan did not run: prompt or context is too large."
	} else if found {
		data.AIStatus = "Local scan found a possible secret in the submitted text. Review it before sending. This scan cannot find all sensitive data; scan again after editing."
	} else {
		data.AIStatus = "Local scan ran on the submitted text and found no matching patterns. This does not guarantee the data is safe to send; scan again after editing."
	}
	s.renderAssistForm(w, r, http.StatusOK, data)
}

func (s *Server) handleUIAssistGenerate(w http.ResponseWriter, r *http.Request) {
	data, err := s.assistFormFromPost(r)
	if err != nil {
		s.renderUIError(w, r, http.StatusForbidden, "AI drafting unavailable", err.Error())
		return
	}
	if accountEditorSession(r) == nil {
		data.AIError = "An approved account session is required. Your input is unchanged."
		s.renderAssistForm(w, r, http.StatusForbidden, data)
		return
	}
	if !data.AIEnabled {
		data.AIError = "AI drafting is disabled."
	} else if r.FormValue("ai_consent") == "1" &&
		(r.FormValue("ai_disclosed_provider") != assist.Provider || r.FormValue("ai_disclosed_model") != s.assistant.Model) {
		data.AIConsent = false
		data.AIError = "The provider or model changed. Review the disclosure and consent again; nothing was sent."
	} else if !data.AIConsent {
		data.AIError = "Confirm the disclosure before generating. Nothing was sent."
	} else if strings.TrimSpace(data.AIPrompt) == "" || len(data.AIPrompt) > assist.MaxPromptBytes || len(data.AIContext) > assist.MaxContextBytes {
		data.AIError = "A prompt is required; the prompt or selected excerpts exceed the limit. Nothing was sent."
	} else if !s.assistLimiter.Allow(accountEditorSession(r).AccountID) {
		data.AIError = "Generation rate limit reached; wait before trying again. Nothing was sent."
	} else {
		select {
		case s.assistGate <- struct{}{}:
			defer func() { <-s.assistGate }()
			if err := s.store.RecordAssistanceStart(r.Context(), data.Entry.ID, accountEditorSession(r).ID,
				s.actor(r), assist.Provider, s.assistant.Model); err != nil {
				data.AIError = "A suggestion cannot be generated for this editor: it may already be submitted or belong to another session. Nothing was sent; your input is unchanged."
				break
			}
			draft, err := s.assistant.Generate(r.Context(), data.Type, data.AIPrompt, data.AIContext)
			if err != nil {
				data.AIError = "The provider could not produce a valid suggestion. Your input is unchanged."
				break
			}
			receipt, err := s.store.IssueAssistedDraft(r.Context(), data.Entry.ID, accountEditorSession(r).ID,
				s.actor(r), assist.Provider, s.assistant.Model)
			if err != nil {
				data.AIError = "The suggestion could not be attached to this editor. Your input is unchanged."
				break
			}
			mergeSuggestion(r, data.Type, draft)
			setFormValue(r, "ai_receipt", receipt)
			setFormValue(r, "apply", "")
			data, err = s.assistFormFromPost(r)
			if err != nil {
				s.renderUIError(w, r, http.StatusInternalServerError, "AI drafting unavailable", "The editor could not be restored.")
				return
			}
			data.AIStatus = "Suggestion added to empty fields. Review it and verify all claims and references; nothing has been submitted. No scan ran as part of generation."
		default:
			data.AIError = "The drafting service is busy. Nothing was sent; try again."
		}
	}
	s.renderAssistForm(w, r, http.StatusOK, data)
}

func (s *Server) handleUIAssistRenew(w http.ResponseWriter, r *http.Request) {
	data, err := s.assistFormFromPost(r)
	if err != nil {
		s.renderUIError(w, r, http.StatusForbidden, "Draft receipt unavailable", err.Error())
		return
	}
	session := accountEditorSession(r)
	if session == nil {
		data.AIError = "The originating account session is required. Your input is unchanged."
		s.renderAssistForm(w, r, http.StatusForbidden, data)
		return
	}
	receipt, err := s.store.RenewAssistedDraft(r.Context(), data.Entry.ID, session.ID, session.AccountID)
	if err != nil {
		data.AIError = "The draft receipt cannot be renewed in this session. Your input is unchanged."
	} else {
		data.AIReceipt = receipt
		data.ApplyIfChecks = false
		data.AIStatus = "Draft receipt renewed. Your input has not been submitted."
	}
	s.renderAssistForm(w, r, http.StatusOK, data)
}

func setFormValue(r *http.Request, key, value string) {
	r.Form.Set(key, value)
	r.PostForm.Set(key, value)
}

// Suggestions fill only blank text/list fields; existing author input and
// boolean controls are not overwritten.
func mergeSuggestion(r *http.Request, typ *domain.Type, draft *assist.Draft) {
	fill := func(name, value string) {
		if value != "" && strings.TrimSpace(r.FormValue(name)) == "" {
			setFormValue(r, name, value)
		}
	}
	fill("title", draft.Title)
	fill("summary", draft.Summary)
	fill("tags", strings.Join(draft.Tags, ", "))
	for _, field := range typ.Fields {
		value, ok := draft.Content[field.Name]
		if !ok || field.Type == domain.FieldBool {
			continue
		}
		switch v := value.(type) {
		case string:
			fill("field."+field.Name, v)
		case float64:
			fill("field."+field.Name, strconv.FormatFloat(v, 'f', -1, 64))
		case []any:
			lines := make([]string, 0, len(v))
			for _, item := range v {
				if text, ok := item.(string); ok {
					lines = append(lines, text)
				}
			}
			fill("field."+field.Name, strings.Join(lines, "\n"))
		}
	}
	links := map[string][]string{}
	for _, link := range draft.Links {
		links[link.Relation] = append(links[link.Relation], link.Target)
	}
	for relation, targets := range links {
		fill("link."+relation, strings.Join(targets, ", "))
	}
}
