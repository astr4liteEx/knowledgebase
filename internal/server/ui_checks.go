package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"github.com/astr4liteEx/kb/internal/check"
	"github.com/astr4liteEx/kb/internal/domain"
	"github.com/astr4liteEx/kb/internal/store"
)

// --- checks list ------------------------------------------------------------

type checkRow struct {
	Definition check.Definition
	UsedIn     string
	LastRun    string
}

type setRow struct {
	Set check.Set
}

type bindingRow struct {
	Type       *domain.Type
	Inherits   bool
	Set        string
	SetMissing bool
}

type runRow struct {
	ChangeID string
	Check    string
	Status   domain.CheckStatus
	Stage    int
	Finished string
	Duration string
	Problems int
	Error    string
}

type checksData struct {
	Checks          []checkRow
	Sets            []setRow
	Bindings        []bindingRow
	Runs            []runRow
	RunFilter       string
	GlobalSet       string
	GlobalSetMissed bool
}

func (s *Server) handleUIChecks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	definitions, err := check.Definitions(ctx, s.store)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Checks unavailable", err.Error())
		return
	}
	sets, err := check.Sets(ctx, s.store)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Checks unavailable", err.Error())
		return
	}
	data := checksData{RunFilter: strings.TrimSpace(r.URL.Query().Get("check"))}
	usage := checkUsage(sets)
	var runs []runRow
	if changes, err := s.changes.List(ctx, store.ChangeFilter{Limit: 100}); err == nil {
		for _, c := range changes {
			for _, run := range c.Checks {
				runs = append(runs, runRow{
					ChangeID: c.ID, Check: run.Name, Status: run.Status, Stage: run.Stage,
					Finished: run.FinishedAt, Duration: checkDuration(run.StartedAt, run.FinishedAt),
					Problems: len(run.Problems), Error: run.Error,
				})
			}
		}
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].Finished > runs[j].Finished })
	last := make(map[string]runRow)
	for _, run := range runs {
		if _, ok := last[run.Check]; !ok {
			last[run.Check] = run
		}
		if (data.RunFilter == "" || run.Check == data.RunFilter) && len(data.Runs) < 25 {
			data.Runs = append(data.Runs, run)
		}
	}
	for _, name := range sortedMapKeys(definitions) {
		row := checkRow{Definition: definitions[name], UsedIn: strings.Join(usage[name], ", ")}
		if run, ok := last[name]; ok {
			row.LastRun = string(run.Status) + " " + shortTime(run.Finished)
		}
		data.Checks = append(data.Checks, row)
	}
	for _, name := range sortedMapKeys(sets) {
		data.Sets = append(data.Sets, setRow{Set: sets[name]})
	}
	data.GlobalSet = "baseline"
	if value, ok, err := s.store.Setting(ctx, "checks.global_set"); err == nil && ok {
		data.GlobalSet = value
	}
	if _, ok := sets[data.GlobalSet]; !ok && data.GlobalSet != "none" && data.GlobalSet != "" {
		data.GlobalSetMissed = true
	}
	if types, err := s.store.Types(ctx); err == nil {
		for _, typ := range types {
			_, ok := sets[typ.Checks.Set]
			data.Bindings = append(data.Bindings, bindingRow{
				Type: typ, Inherits: typ.Checks.Inherits(), Set: typ.Checks.Set, SetMissing: !ok,
			})
		}
	}
	page := s.newUIPage(r, "Checks", "checks")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "checks", page)
}

// checkUsage maps each check to the sets that use it.
func checkUsage(sets map[string]check.Set) map[string][]string {
	usage := make(map[string][]string)
	for _, name := range sortedMapKeys(sets) {
		for _, stage := range sets[name].Stages {
			for _, checkName := range stage {
				usage[checkName] = append(usage[checkName], name)
			}
		}
	}
	for name, list := range usage {
		usage[name] = uniqueStrings(list)
	}
	return usage
}

// --- check editor -------------------------------------------------------------

// checkForm is the check editor's raw input. Each kind has its own section;
// a save reads only the section of the chosen kind. Config members the form
// does not know are kept in Extra so a save never drops them.
type checkForm struct {
	IsNew       bool
	Name        string
	Title       string
	Description string
	Kind        string
	Timeout     string
	Enabled     bool
	Required    bool
	Command     string
	Args        string
	Format      string
	Env         string
	EnvFrom     string
	URL         string
	Headers     string
	HeadersFrom string
	Tags        string
	Relation    string
	Extra       string
}

var checkKindKeys = map[check.Kind][]string{
	check.KindCommand: {"command", "args", "format", "env", "env_from"},
	check.KindHTTP:    {"url", "headers", "headers_from"},
	check.KindBuiltin: {"tags", "relation"},
}

func checkFormFrom(def check.Definition, isNew bool) checkForm {
	cfg := def.Config
	form := checkForm{
		IsNew: isNew, Name: def.Name, Title: def.Title, Description: def.Description,
		Kind: string(def.Kind), Timeout: def.Timeout, Enabled: def.Enabled, Required: def.Required,
		Command: stringFromConfig(cfg, "command"), Format: stringFromConfig(cfg, "format"),
		Args: strings.Join(listFromConfig(cfg, "args"), "\n"),
		Env:  pairLines(cfg, "env", "="), EnvFrom: strings.Join(listFromConfig(cfg, "env_from"), ", "),
		URL: stringFromConfig(cfg, "url"), Headers: pairLines(cfg, "headers", ": "),
		HeadersFrom: strings.Join(listFromConfig(cfg, "headers_from"), ", "),
		Tags:        strings.Join(listFromConfig(cfg, "tags"), ", "), Relation: stringFromConfig(cfg, "relation"),
	}
	known := make(map[string]bool)
	for _, key := range checkKindKeys[def.Kind] {
		known[key] = true
	}
	extra := make(map[string]any)
	for key, value := range cfg {
		if !known[key] {
			extra[key] = value
		}
	}
	if len(extra) > 0 {
		if data, err := json.MarshalIndent(extra, "", "  "); err == nil {
			form.Extra = string(data)
		}
	}
	return form
}

func stringFromConfig(cfg map[string]any, key string) string {
	value, _ := cfg[key].(string)
	return value
}

func listFromConfig(cfg map[string]any, key string) []string {
	switch v := cfg[key].(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

func pairLines(cfg map[string]any, key, sep string) string {
	values, _ := cfg[key].(map[string]any)
	lines := make([]string, 0, len(values))
	for _, name := range sortedMapKeys(values) {
		if text, ok := values[name].(string); ok {
			lines = append(lines, name+sep+text)
		}
	}
	return strings.Join(lines, "\n")
}

func parseCheckForm(r *http.Request) checkForm {
	form := checkForm{
		IsNew: r.PathValue("name") == "", Name: formTrim(r, "name"), Title: formTrim(r, "title"),
		Description: strings.TrimSpace(formText(r, "description")), Kind: formTrim(r, "kind"),
		Timeout: formTrim(r, "timeout"), Enabled: formBool(r, "enabled"), Required: formBool(r, "required"),
		Command: formTrim(r, "command.command"), Args: formText(r, "command.args"),
		Format: formTrim(r, "command.format"), Env: formText(r, "command.env"),
		EnvFrom: formTrim(r, "command.env_from"), URL: formTrim(r, "http.url"),
		Headers: formText(r, "http.headers"), HeadersFrom: formTrim(r, "http.headers_from"),
		Tags: formTrim(r, "builtin.tags"), Relation: formTrim(r, "builtin.relation"),
		Extra: formText(r, "extra"),
	}
	if name := r.PathValue("name"); name != "" {
		form.Name = name
	}
	return form
}

func parsePairs(text, sep string) (map[string]any, error) {
	out := make(map[string]any)
	for i, line := range splitLines(text) {
		name, value, ok := strings.Cut(line, sep)
		name = strings.TrimSpace(name)
		if !ok || name == "" {
			return nil, fmt.Errorf("line %d must look like NAME%sVALUE", i+1, strings.TrimSpace(sep))
		}
		out[name] = strings.TrimSpace(value)
	}
	return out, nil
}

func (f checkForm) toDefinition() (check.Definition, map[string]string) {
	errs := make(map[string]string)
	def := check.Definition{
		Name: f.Name, Title: f.Title, Description: f.Description, Kind: check.Kind(f.Kind),
		Enabled: f.Enabled, Required: f.Required, Timeout: f.Timeout, Config: map[string]any{},
	}
	if strings.TrimSpace(f.Extra) != "" {
		if err := json.Unmarshal([]byte(f.Extra), &def.Config); err != nil || def.Config == nil {
			errs["extra"] = "must be a JSON object"
			def.Config = map[string]any{}
		}
	}
	setList := func(key, text string, lines bool) {
		var values []string
		if lines {
			values = splitLines(text)
		} else {
			values = splitCSV(text)
		}
		if len(values) > 0 {
			list := make([]any, 0, len(values))
			for _, value := range values {
				list = append(list, value)
			}
			def.Config[key] = list
		}
	}
	setString := func(key, value string) {
		if value != "" {
			def.Config[key] = value
		}
	}
	switch def.Kind {
	case check.KindCommand:
		setString("command", f.Command)
		setList("args", f.Args, true)
		setString("format", f.Format)
		if env, err := parsePairs(f.Env, "="); err != nil {
			errs["command.env"] = err.Error()
		} else if len(env) > 0 {
			def.Config["env"] = env
		}
		setList("env_from", f.EnvFrom, false)
	case check.KindHTTP:
		setString("url", f.URL)
		if headers, err := parsePairs(f.Headers, ":"); err != nil {
			errs["http.headers"] = err.Error()
		} else if len(headers) > 0 {
			def.Config["headers"] = headers
		}
		setList("headers_from", f.HeadersFrom, false)
	case check.KindBuiltin:
		setList("tags", f.Tags, false)
		setString("relation", f.Relation)
	}
	return def, errs
}

type checkEditData struct {
	Form       checkForm
	Definition check.Definition
	ConfigJSON string
	ReadOnly   bool
	UsedIn     []string
	Entries    []*domain.Entry
	TestResult *domain.CheckRun
	Errors     map[string]string
	Error      string
	Formats    []string
}

func (s *Server) checkEditPage(w http.ResponseWriter, r *http.Request, status int, data checkEditData) {
	ctx := r.Context()
	if data.Errors == nil {
		data.Errors = map[string]string{}
	}
	data.Formats = []string{"markdown", "text", "records", "none"}
	if data.Definition.Config != nil {
		if encoded, err := json.MarshalIndent(data.Definition.Config, "", "  "); err == nil {
			data.ConfigJSON = string(encoded)
		}
	}
	if sets, err := check.Sets(ctx, s.store); err == nil {
		data.UsedIn = checkUsage(sets)[data.Form.Name]
	}
	if entries, err := s.store.ListEntries(ctx, store.EntryFilter{Limit: 100, Sort: "title"}); err == nil {
		data.Entries = entries.Entries
	}
	title := "New check"
	if !data.Form.IsNew {
		title = "Check " + data.Form.Name
	}
	page := s.newUIPage(r, title, "checks")
	data.ReadOnly = !page.CanAdmin
	page.Data = data
	s.renderUI(w, r, status, "check_edit", page)
}

func (s *Server) handleUICheckNew(w http.ResponseWriter, r *http.Request) {
	def := check.Definition{Kind: check.KindCommand, Enabled: true, Required: true, Timeout: "120s",
		Config: map[string]any{"format": "markdown"}}
	s.checkEditPage(w, r, http.StatusOK, checkEditData{Form: checkFormFrom(def, true), Definition: def})
}

func (s *Server) handleUICheckEdit(w http.ResponseWriter, r *http.Request) {
	def, err := check.DefinitionByName(r.Context(), s.store, r.PathValue("name"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Check not found", "That check is not configured.")
		return
	}
	s.checkEditPage(w, r, http.StatusOK, checkEditData{Form: checkFormFrom(*def, false), Definition: *def})
}

func (s *Server) handleUICheckSave(w http.ResponseWriter, r *http.Request) {
	form := parseCheckForm(r)
	def, errs := form.toDefinition()
	if len(errs) > 0 {
		s.checkEditPage(w, r, http.StatusUnprocessableEntity, checkEditData{
			Form: form, Definition: def, Errors: errs, Error: "Some inputs need fixing before the check can be saved.",
		})
		return
	}
	if err := check.SaveDefinition(r.Context(), s.store, def, s.actor(r)); err != nil {
		_, message := validationOrError(err)
		s.checkEditPage(w, r, http.StatusUnprocessableEntity, checkEditData{Form: form, Definition: def, Error: message})
		return
	}
	http.Redirect(w, r, "/admin/checks/"+def.Name+"?notice=Saved", http.StatusSeeOther)
}

func (s *Server) handleUICheckTest(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	def, err := check.DefinitionByName(ctx, s.store, r.PathValue("name"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Check not found", "That check is not configured.")
		return
	}
	data := checkEditData{Form: checkFormFrom(*def, false), Definition: *def}
	entry, err := s.store.Entry(ctx, r.FormValue("entry_id"))
	if err != nil {
		data.Error = "Choose an existing entry to test against."
		s.checkEditPage(w, r, http.StatusUnprocessableEntity, data)
		return
	}
	snapshot, err := s.store.Snapshot(ctx)
	if err != nil {
		s.renderUIError(w, r, http.StatusInternalServerError, "Test failed", err.Error())
		return
	}
	// The test stages the entry as if it were being added, without creating
	// or storing a change.
	staged := &domain.Change{
		Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
		ID: "chg_01arz3ndektsv4rrffq69g5fav", Author: s.author(r),
		Message: "Check test", Ops: []domain.Op{{Op: domain.OpAdd, EntryID: entry.ID, After: entry}},
	}
	run := check.NewRunner(s.store, s.renderer).RunDefinition(ctx, staged, snapshot, *def)
	data.TestResult = &run
	s.checkEditPage(w, r, http.StatusOK, data)
}

func (s *Server) handleUICheckDelete(w http.ResponseWriter, r *http.Request) {
	def, err := check.DefinitionByName(r.Context(), s.store, r.PathValue("name"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Check not found", "That check is not configured.")
		return
	}
	data := deleteConfirmData{
		Title: "Delete check", Name: def.Name,
		Text:   "This removes the check definition. It is refused while a check set uses it.",
		Action: "/admin/checks/" + def.Name + "/delete", Button: "Delete check",
		Cancel: "/admin/checks/" + def.Name,
	}
	if sets, err := check.Sets(r.Context(), s.store); err == nil {
		if used := checkUsage(sets)[def.Name]; len(used) > 0 {
			data.Blocked = true
			data.Text = "The sets " + strings.Join(used, ", ") + " use this check. Remove it from them first."
		}
	}
	page := s.newUIPage(r, "Delete check "+def.Name, "checks")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "delete_confirm", page)
}

func (s *Server) handleUICheckDeleteSubmit(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := check.DeleteDefinition(r.Context(), s.store, name, s.actor(r)); err != nil {
		problems, message := validationOrError(err)
		page := s.newUIPage(r, "Delete check "+name, "checks")
		page.Data = deleteConfirmData{
			Title: "Delete check", Name: name, Problems: problems, Error: message, Blocked: errors.Is(err, store.ErrInUse),
			Text: "This check cannot be deleted yet.", Action: "/admin/checks/" + name + "/delete",
			Button: "Delete check", Cancel: "/admin/checks/" + name,
		}
		s.renderUI(w, r, http.StatusConflict, "delete_confirm", page)
		return
	}
	http.Redirect(w, r, "/admin/checks?notice=Check+deleted", http.StatusSeeOther)
}

// --- check sets -------------------------------------------------------------

type checkSetEditData struct {
	Set        check.Set
	StagesText string
	IsNew      bool
	Available  []check.Definition
	Problems   domain.Problems
	Error      string
}

func (s *Server) checkSetPage(w http.ResponseWriter, r *http.Request, status int, data checkSetEditData) {
	if definitions, err := check.Definitions(r.Context(), s.store); err == nil {
		for _, name := range sortedMapKeys(definitions) {
			data.Available = append(data.Available, definitions[name])
		}
	}
	title := "New check set"
	if !data.IsNew {
		title = "Check set " + data.Set.Name
	}
	page := s.newUIPage(r, title, "checks")
	page.Data = data
	s.renderUI(w, r, status, "check_set_edit", page)
}

func stagesText(stages [][]string) string {
	lines := make([]string, 0, len(stages))
	for _, stage := range stages {
		lines = append(lines, strings.Join(stage, ", "))
	}
	return strings.Join(lines, "\n")
}

func (s *Server) handleUICheckSetNew(w http.ResponseWriter, r *http.Request) {
	s.checkSetPage(w, r, http.StatusOK, checkSetEditData{IsNew: true, StagesText: "secrets, key-collisions\nrequired-tags"})
}

func (s *Server) handleUICheckSetEdit(w http.ResponseWriter, r *http.Request) {
	set, err := check.SetByName(r.Context(), s.store, r.PathValue("name"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Check set not found", "That set is not configured.")
		return
	}
	s.checkSetPage(w, r, http.StatusOK, checkSetEditData{Set: *set, StagesText: stagesText(set.Stages)})
}

func (s *Server) handleUICheckSetSave(w http.ResponseWriter, r *http.Request) {
	pathName := r.PathValue("name")
	isNew := pathName == ""
	name := formTrim(r, "name")
	if !isNew {
		name = pathName
	}
	stages := make([][]string, 0)
	for _, line := range splitLines(formText(r, "stages")) {
		if stage := splitCSV(line); len(stage) > 0 {
			stages = append(stages, stage)
		}
	}
	set := check.Set{
		Name: name, Title: formTrim(r, "title"),
		Strict: formBool(r, "strict"), StopOnError: formBool(r, "stop_on_error"),
		Stages: stages,
	}
	if err := check.SaveSet(r.Context(), s.store, set, s.actor(r)); err != nil {
		problems, message := validationOrError(err)
		s.checkSetPage(w, r, http.StatusUnprocessableEntity, checkSetEditData{
			Set: set, StagesText: formText(r, "stages"), IsNew: isNew, Problems: problems, Error: message,
		})
		return
	}
	http.Redirect(w, r, "/admin/check-sets/"+set.Name+"?notice=Saved", http.StatusSeeOther)
}

func (s *Server) setReferences(r *http.Request, name string) []string {
	var refs []string
	if value, ok, err := s.store.Setting(r.Context(), "checks.global_set"); err == nil && ok && value == name {
		refs = append(refs, "the global binding")
	} else if err == nil && !ok && name == "baseline" {
		refs = append(refs, "the global binding (default)")
	}
	if types, err := s.store.Types(r.Context()); err == nil {
		for _, typ := range types {
			if typ.Checks.Set == name {
				refs = append(refs, "type "+typ.Name)
			}
		}
	}
	return refs
}

func (s *Server) handleUICheckSetDelete(w http.ResponseWriter, r *http.Request) {
	set, err := check.SetByName(r.Context(), s.store, r.PathValue("name"))
	if err != nil {
		s.renderUIError(w, r, http.StatusNotFound, "Check set not found", "That set is not configured.")
		return
	}
	data := deleteConfirmData{
		Title: "Delete check set", Name: set.Name,
		Text:   "Deleting a set does not delete its checks.",
		Action: "/admin/check-sets/" + set.Name + "/delete", Button: "Delete set",
		Cancel: "/admin/check-sets/" + set.Name,
	}
	if refs := s.setReferences(r, set.Name); len(refs) > 0 {
		data.Text = "Deleting a set does not delete its checks. It is referenced by " + strings.Join(refs, ", ") +
			"; changes that need it fail their checks with a configuration problem until the binding changes."
	}
	page := s.newUIPage(r, "Delete check set "+set.Name, "checks")
	page.Data = data
	s.renderUI(w, r, http.StatusOK, "delete_confirm", page)
}

func (s *Server) handleUICheckSetDeleteSubmit(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := check.DeleteSet(r.Context(), s.store, name, s.actor(r)); err != nil {
		problems, message := validationOrError(err)
		page := s.newUIPage(r, "Delete check set "+name, "checks")
		page.Data = deleteConfirmData{
			Title: "Delete check set", Name: name, Problems: problems, Error: message,
			Text: "This set cannot be deleted yet.", Action: "/admin/check-sets/" + name + "/delete",
			Button: "Delete set", Cancel: "/admin/check-sets/" + name,
		}
		s.renderUI(w, r, http.StatusConflict, "delete_confirm", page)
		return
	}
	http.Redirect(w, r, "/admin/checks?notice=Check+set+deleted", http.StatusSeeOther)
}

func (s *Server) handleUISettingsChecks(w http.ResponseWriter, r *http.Request) {
	value := formTrim(r, "global_set")
	if value == "" {
		value = "baseline"
	}
	if value != "none" {
		if _, err := check.SetByName(r.Context(), s.store, value); err != nil {
			s.renderUIError(w, r, http.StatusUnprocessableEntity, "Setting refused", "The check set "+value+" does not exist. Use none to run no global set.")
			return
		}
	}
	if err := s.store.SetSetting(r.Context(), "checks.global_set", value, s.actor(r)); err != nil {
		s.renderUIError(w, r, http.StatusUnprocessableEntity, "Setting refused", err.Error())
		return
	}
	http.Redirect(w, r, "/admin/checks?notice=Global+check+set+saved", http.StatusSeeOther)
}
