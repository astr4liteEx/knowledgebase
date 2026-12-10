package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/backup"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/settings"
	"github.com/astr4liteEx/knowledgebase/internal/store"
	"github.com/astr4liteEx/knowledgebase/internal/version"
	"github.com/astr4liteEx/knowledgebase/web"
)

// uiPage is the shared shell data. Page-specific handlers put their own view
// model in Data.
type uiPage struct {
	Title      string
	Active     string
	ServerName string
	Version    string
	Token      *store.Token
	CSRF       string
	Notice     string
	Error      string

	CanAdmin          bool
	CanRead           bool
	CanPropose        bool
	CanReview         bool
	CanApplyWhenReady bool
	CanForce          bool
	ReviewCount       int
	Banners           []string

	Data any

	Status       int
	ErrorTitle   string
	ErrorMessage string

	Next           string
	GitHubEnabled  bool
	AccountSession bool

	// Live is the page's live position; a page without one opens no stream.
	Live string
}

func (s *Server) parseUITemplates() (*template.Template, error) {
	funcs := template.FuncMap{
		"shorttime":     shortTime,
		"truncate":      truncateText,
		"bytes":         humanBytes,
		"join":          strings.Join,
		"display":       displayValue,
		"entryJSON":     entryJSON,
		"contentString": contentString,
		"contentBool":   contentBool,
		"contentLines":  contentLines,
		"duration":      checkDuration,
		"add":           func(a, b int) int { return a + b },
		"sub":           func(a, b int) int { return a - b },
		"markdown":      renderMarkdown,
		"interval":      backup.FormatDuration,
		"sizeText":      sizeText,
	}
	return template.New("knowledgebase").Funcs(funcs).ParseFS(web.Files, "templates/*.html")
}

func (s *Server) clock() time.Time {
	if s.now == nil {
		return time.Now()
	}
	return s.now()
}

func (s *Server) newUIPage(r *http.Request, title, active string) *uiPage {
	token := tokenFrom(r.Context())
	page := &uiPage{
		Title: title, Active: active,
		ServerName: s.serverName(r),
		Version:    version.Get(),
		Token:      token,
		CSRF:       csrfValue(r),
		Notice:     strings.TrimSpace(r.URL.Query().Get("notice")),
		Error:      strings.TrimSpace(r.URL.Query().Get("error")),
		Live:       livePositionFrom(r.Context()),
	}
	if token != nil {
		page.CanAdmin = token.HasScope(store.ScopeAdmin)
		page.CanRead = uiAllowed(token, scopeUIView)
		page.CanPropose = uiAllowed(token, scopeUIPropose)
		page.CanReview = token.HasScope(store.ScopeReview) || page.CanAdmin
		page.CanForce = token.HasScope(store.ScopeForce)
		if session := sessionFrom(r.Context()); session != nil {
			page.AccountSession = session.AccountID != "" && session.TokenID == "" && session.Kind == "active"
		}
		if token.HasScope(store.ScopeReview) {
			if snap, err := s.settings.Snapshot(r.Context()); err == nil {
				page.CanApplyWhenReady = !snap.Bool(settings.ReviewFourEyes)
			}
		}
	}
	if page.CanReview {
		page.ReviewCount = s.reviewCount(r.Context())
		page.Banners = s.pageBanners(r.Context(), page.CanAdmin)
	}
	return page
}

func (s *Server) serverName(r *http.Request) string {
	if s.cfg.BaseURL != "" {
		if u, err := url.Parse(s.cfg.BaseURL); err == nil && u.Host != "" {
			return u.Host
		}
		return s.cfg.BaseURL
	}
	if r != nil && r.Host != "" {
		return r.Host
	}
	return "knowledgebase-server"
}

func (s *Server) reviewCount(ctx context.Context) int {
	changes, err := s.changes.List(ctx, store.ChangeFilter{
		Statuses: []string{string(domain.ChangeReady), string(domain.ChangeBlocked)},
		Limit:    500,
	})
	if err != nil {
		return 0
	}
	return len(changes)
}

func csrfValue(r *http.Request) string {
	cookie, err := r.Cookie(csrfCookie)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func (s *Server) renderUI(w http.ResponseWriter, r *http.Request, status int, name string, page *uiPage) {
	var buf bytes.Buffer
	if s.uiTemplates == nil {
		http.Error(w, "admin UI is not available", http.StatusInternalServerError)
		return
	}
	if err := s.uiTemplates.ExecuteTemplate(&buf, name, page); err != nil {
		s.log.Error("render admin page", "template", name, "error", err)
		http.Error(w, "admin page failed to render", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

func (s *Server) renderUIError(w http.ResponseWriter, r *http.Request, status int, title, message string) {
	page := s.newUIPage(r, title, "")
	page.Status = status
	page.ErrorTitle = title
	page.ErrorMessage = message
	if tokenFrom(r.Context()) == nil {
		s.renderUI(w, r, status, "error_public", page)
		return
	}
	s.renderUI(w, r, status, "error", page)
}

// ui wraps a page handler with session authentication and a scope check.
func (s *Server) ui(scope string, next http.HandlerFunc) http.HandlerFunc {
	return s.withUISession(func(w http.ResponseWriter, r *http.Request) {
		if scope != "" && !uiAllowed(tokenFrom(r.Context()), scope) {
			s.renderUIError(w, r, http.StatusForbidden, "Forbidden", "This token does not have the required scope for this area.")
			return
		}
		next(w, r)
	})
}

// uiAction wraps an unsafe form handler with session, scope and CSRF checks.
func (s *Server) uiAction(scope string, next http.HandlerFunc) http.HandlerFunc {
	return s.withUISession(func(w http.ResponseWriter, r *http.Request) {
		if scope != "" && !uiAllowed(tokenFrom(r.Context()), scope) {
			s.renderUIError(w, r, http.StatusForbidden, "Forbidden", "This token does not have the required scope for this action.")
			return
		}
		s.requireCSRF(next)(w, r)
	})
}

const (
	scopeUIView    = "ui:view"
	scopeUIPropose = "ui:propose"
	scopeUIReview  = "ui:review"
)

func uiAllowed(token *store.Token, scope string) bool {
	if token == nil {
		return false
	}
	if scope == scopeUIView {
		return token.HasScope(store.ScopeRead) || token.HasScope(store.ScopeReview) || token.HasScope(store.ScopeAdmin)
	}
	if scope == scopeUIPropose {
		return token.HasScope(store.ScopePropose) || token.HasScope(store.ScopeAdmin)
	}
	if scope == scopeUIReview {
		return token.HasScope(store.ScopeReview) || token.HasScope(store.ScopeAdmin)
	}
	return token.HasScope(scope)
}

func (s *Server) withUISession(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// The page's live position is taken before anything is read, so a
		// commit that races the page is replayed when its stream opens.
		position := ""
		if s.live != nil {
			position = s.live.Position()
		}
		cookie, err := r.Cookie(sessionCookie)
		if err != nil || cookie.Value == "" {
			s.redirectToLogin(w, r)
			return
		}
		session, token, err := s.resolveUISession(r.Context(), cookie.Value)
		if err != nil {
			s.redirectToLogin(w, r)
			return
		}
		if session.Kind == "pending" {
			http.Redirect(w, r, "/admin/account/pending", http.StatusSeeOther)
			return
		}
		if info := requestInfoFrom(r.Context()); info != nil {
			info.tokenID = token.ID
		}
		ctx := context.WithValue(r.Context(), sessionKey{}, session)
		ctx = context.WithValue(ctx, tokenKey{}, token)
		ctx = context.WithValue(ctx, livePositionKey{}, position)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) redirectToLogin(w http.ResponseWriter, r *http.Request) {
	next := r.URL.RequestURI()
	if r.Header.Get("HX-Request") != "" {
		// An htmx request (search, preview, polling) must not swap the login
		// page into a fragment. HX-Redirect makes htmx load the login page.
		if current := r.Header.Get("HX-Current-URL"); current != "" {
			if u, err := url.Parse(current); err == nil {
				next = u.RequestURI()
			}
		}
		w.Header().Set("HX-Redirect", "/admin/login?next="+url.QueryEscape(safeAdminNext(next)))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if !strings.HasPrefix(next, "/admin") || strings.HasPrefix(next, "/admin/login") {
		next = "/admin"
	}
	http.Redirect(w, r, "/admin/login?next="+url.QueryEscape(next), http.StatusSeeOther)
}

func safeAdminNext(raw string) string {
	if raw == "" {
		return "/admin"
	}
	u, err := url.Parse(raw)
	if err != nil || u.IsAbs() || u.Host != "" || !strings.HasPrefix(u.Path, "/admin") || strings.HasPrefix(u.Path, "/admin/login") {
		return "/admin"
	}
	return u.RequestURI()
}

func acceptsHTML(r *http.Request) bool {
	return r.Header.Get("HX-Request") != "" || strings.Contains(r.Header.Get("Accept"), "text/html")
}

func wantsHTML(r *http.Request) bool {
	if !strings.HasPrefix(r.URL.Path, "/admin") {
		return false
	}
	return acceptsHTML(r) || r.FormValue("_ui") != ""
}

// normalizeNewlines undoes the CRLF line breaks browsers send for textarea
// values, so a form round trip does not rewrite stored text.
func normalizeNewlines(value string) string {
	value = strings.ReplaceAll(value, "\r\n", "\n")
	return strings.ReplaceAll(value, "\r", "\n")
}

// formText reads a multi-line form value with normalized line breaks.
func formText(r *http.Request, name string) string { return normalizeNewlines(r.FormValue(name)) }

func shortTime(value string) string {
	if value == "" {
		return "—"
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}
	return t.UTC().Format("2006-01-02 15:04 UTC")
}

func truncateText(limit int, value string) string {
	if limit <= 0 {
		return value
	}
	runes := []rune(value)
	if len(runes) <= limit {
		return value
	}
	if limit < 2 {
		return string(runes[:limit])
	}
	return string(runes[:limit-1]) + "…"
}

func humanBytes(n int64) string {
	if n < 0 {
		return "—"
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	value := float64(n)
	unit := 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d %s", n, units[unit])
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}

// sizeText shows a byte count setting such as limits.request_body.
func sizeText(value string) string {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return value
	}
	return humanBytes(n)
}

func displayValue(value any) string {
	switch v := value.(type) {
	case nil:
		return "—"
	case string:
		return v
	case bool:
		if v {
			return "true"
		}
		return "false"
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(data)
	}
}

func entryJSON(entry *domain.Entry) string {
	if entry == nil {
		return ""
	}
	data, err := json.MarshalIndent(entry, "", "  ")
	if err != nil {
		return err.Error()
	}
	return string(data)
}

func contentString(entry *domain.Entry, name string) string {
	if entry == nil {
		return ""
	}
	value, ok := entry.Content[name]
	if !ok || value == nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		if v {
			return "true"
		}
		return "false"
	case []string:
		return strings.Join(v, ", ")
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, displayValue(item))
		}
		return strings.Join(parts, ", ")
	default:
		return displayValue(v)
	}
}

func contentBool(entry *domain.Entry, name string) bool {
	if entry == nil {
		return false
	}
	switch v := entry.Content[name].(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

func contentLines(entry *domain.Entry, name string) string {
	if entry == nil {
		return ""
	}
	switch v := entry.Content[name].(type) {
	case []string:
		return strings.Join(v, "\n")
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			parts = append(parts, displayValue(item))
		}
		return strings.Join(parts, "\n")
	default:
		return contentString(entry, name)
	}
}

func checkDuration(start, finish string) string {
	if start == "" || finish == "" {
		return "—"
	}
	a, err := time.Parse(time.RFC3339, start)
	if err != nil {
		return "—"
	}
	b, err := time.Parse(time.RFC3339, finish)
	if err != nil {
		return "—"
	}
	d := b.Sub(a)
	if d < 0 {
		return "—"
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

func formatAge(value string, now time.Time) string {
	if value == "" {
		return "—"
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return "—"
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// queryURL is the current page's query with one parameter replaced, as a
// relative URL. It is typed so html/template keeps "=" and "&" intact; the
// value is built by url.Values.Encode and is already safe.
func queryURL(r *http.Request, key, value string) template.URL {
	return template.URL("?" + replaceQuery(r, key, value))
}

func replaceQuery(r *http.Request, key, value string) string {
	values := r.URL.Query()
	if value == "" {
		values.Del(key)
	} else {
		values.Set(key, value)
	}
	return values.Encode()
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func safeStaticPath(name string) bool {
	if name == "" || strings.Contains(name, "..") || strings.HasPrefix(name, "/") || path.Clean(name) != name {
		return false
	}
	return true
}

func (s *Server) handleUIStatic(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/admin/static/")
	if !safeStaticPath(name) {
		http.NotFound(w, r)
		return
	}
	data, err := web.Files.ReadFile("static/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch {
	case strings.HasSuffix(name, ".css"):
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case strings.HasSuffix(name, ".js"):
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case strings.HasSuffix(name, ".svg"):
		w.Header().Set("Content-Type", "image/svg+xml")
	case strings.HasSuffix(name, ".woff2"):
		w.Header().Set("Content-Type", "font/woff2")
	default:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(data)
}

func (s *Server) author(r *http.Request) domain.Author {
	token := tokenFrom(r.Context())
	if token == nil {
		return domain.Author{}
	}
	return authorOf(token)
}
