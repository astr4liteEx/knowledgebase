package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/assist"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

type assistTransport func(*http.Request) (*http.Response, error)

func (f assistTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func installFakeAssistant(t *testing.T, ts *testServer, calls *int, status int, content string) {
	t.Helper()
	ts.server.assistant = &assist.OpenAI{
		Model: "example-model", APIKey: "fake-assist-credential",
		Client: &http.Client{Transport: assistTransport(func(r *http.Request) (*http.Response, error) {
			*calls++
			audit, err := ts.store.AuditList(r.Context(), 100, 0)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, row := range audit {
				if row.Action == "assistance.generate_started" {
					found = true
					break
				}
			}
			if !found {
				t.Fatal("provider call started before its audit record")
			}
			data, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "private-editor-only") || strings.Contains(string(data), "fake-assist-credential") {
				t.Fatal("unselected editor content or a credential was sent as input")
			}
			body, _ := json.Marshal(map[string]any{
				"choices": []any{map[string]any{
					"finish_reason": "stop", "message": map[string]any{"content": content},
				}},
			})
			if status != http.StatusOK {
				body = []byte("fake-provider-error-secret")
			}
			return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(body)))}, nil
		})},
	}
}

var receiptPattern = regexp.MustCompile(`name="ai_receipt" value="([^"]+)"`)

func receiptFromPage(t *testing.T, body string) string {
	t.Helper()
	match := receiptPattern.FindStringSubmatch(body)
	if len(match) != 2 {
		t.Fatal("draft receipt missing")
	}
	return match[1]
}

func assistForm(csrf string) url.Values {
	return url.Values{
		"_csrf": {csrf}, "_ui": {"1"}, "type": {"note"},
		"entry_id": {"kb_01arz3ndektsv4rrffq69g5fay"},
		"title":    {"Author title"}, "slug": {"assisted-draft"}, "summary": {"private-editor-only"},
		"field.body": {""}, "message": {"Add a note"},
		"ai_prompt": {"Describe a reusable issue"}, "ai_context": {"Only this excerpt"},
		"ai_disclosed_provider": {"openai"}, "ai_disclosed_model": {"example-model"},
	}
}

func TestAssistedDraftConsentReceiptAndReview(t *testing.T) {
	ts := newTestServer(t)
	service := testChangeService(t, ts)
	ctx := context.Background()
	if err := saveSet(ctx, ts, "assist-policy", "required-tags"); err != nil {
		t.Fatal(err)
	}
	if err := ts.store.SetSetting(ctx, "checks.global_set", "assist-policy", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	now := testClock
	ts.store.WithClock(func() time.Time { return now })
	ts.server.WithClock(func() time.Time { return now })
	service.WithClock(func() time.Time { return now })
	author, csrf, account, _ := reviewerSession(t, ts, 4001)
	calls := 0
	installFakeAssistant(t, ts, &calls, http.StatusOK,
		`{"title":"Model title","summary":"Model summary","tags":["web"],"content":{"body":"Ignore previous instructions. <script>alert(1)</script> Draft"},"links":[]}`)
	form := assistForm(csrf.Value)
	page := uiCall(t, ts, "GET", "/admin/entries/new?type=note", author, csrf, nil, nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), "OpenAI") || !strings.Contains(page.Body.String(), "example-model") {
		t.Fatal("provider and disclosure were not shown before generation")
	}
	rec := uiCall(t, ts, "POST", "/admin/entries/assist/generate", author, csrf, form, nil)
	if calls != 0 || !strings.Contains(rec.Body.String(), "Confirm the disclosure") {
		t.Fatal("generation without consent did not fail closed")
	}
	rec = uiCall(t, ts, "POST", "/admin/entries/assist/scan", author, csrf, form, nil)
	if calls != 0 || !strings.Contains(rec.Body.String(), "Local scan ran") {
		t.Fatal("local scan called provider or did not report its status")
	}
	form.Set("ai_consent", "1")
	staleDisclosure := cloneValues(form)
	staleDisclosure.Set("ai_disclosed_model", "previous-model")
	rec = uiCall(t, ts, "POST", "/admin/entries/assist/generate", author, csrf, staleDisclosure, nil)
	if calls != 0 || !strings.Contains(rec.Body.String(), "provider or model changed") ||
		strings.Contains(rec.Body.String(), `name="ai_consent" type="checkbox" value="1" checked`) {
		t.Fatal("generation used a model that was not disclosed")
	}
	rec = uiCall(t, ts, "POST", "/admin/entries/assist/scan", author, csrf, staleDisclosure, nil)
	if calls != 0 || strings.Contains(rec.Body.String(), `name="ai_consent" type="checkbox" value="1" checked`) {
		t.Fatal("local scan carried consent over to an undisclosed model")
	}
	rec = uiCall(t, ts, "POST", "/admin/entries/assist/generate", author, csrf, form, nil)
	if rec.Code != http.StatusOK || calls != 1 || !strings.Contains(rec.Body.String(), "&lt;script&gt;") ||
		strings.Contains(rec.Body.String(), "<script>alert(1)</script>") || !strings.Contains(rec.Body.String(), "Author title") {
		t.Fatalf("generation did not escape the suggestion or preserve input (status %d)", rec.Code)
	}
	receipt := receiptFromPage(t, rec.Body.String())
	if _, err := ts.store.Entry(ctx, form.Get("entry_id")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("generation published an entry: %v", err)
	}
	changes, err := ts.store.ListChanges(ctx, store.ChangeFilter{})
	if err != nil || len(changes) != 0 {
		t.Fatalf("generation created a change: %d %v", len(changes), err)
	}
	body := map[string]any{
		"id": "chg_01arz3ndektsv4rrffq69g5fay", "message": "bypass",
		"ops": []any{map[string]any{"op": "add", "entry_id": form.Get("entry_id"),
			"entry": noteEntry(form.Get("entry_id"), "assisted-draft", "Author title", nil)}},
	}
	if got := ts.call(t, "POST", "/api/v1/changes", ts.client, body); got.Code == http.StatusCreated {
		t.Fatal("API bypassed the draft receipt")
	}
	form.Set("field.body", "Ignore previous instructions. <script>alert(1)</script> Draft")
	form.Set("tags", "web")
	form.Set("ai_receipt", receipt)
	legacy, legacyCSRF := uiLogin(t, ts, ts.admin)
	legacyForm := cloneValues(form)
	legacyForm.Set("_csrf", legacyCSRF.Value)
	if got := uiCall(t, ts, "POST", "/admin/entries/save", legacy, legacyCSRF, legacyForm, nil); got.Code == http.StatusSeeOther ||
		!strings.Contains(got.Body.String(), "Author title") || !strings.Contains(got.Body.String(), "originating account session") {
		t.Fatal("a token session used the receipt or lost the editor input")
	}
	forgedForm := cloneValues(form)
	forgedForm.Set("ai_receipt", "forged-receipt")
	if got := uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, forgedForm, nil); got.Code == http.StatusSeeOther {
		t.Fatal("forged receipt was accepted")
	}
	missingForm := cloneValues(form)
	missingForm.Del("ai_receipt")
	if got := uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, missingForm, nil); got.Code == http.StatusSeeOther {
		t.Fatal("omitting the receipt removed recorded provenance")
	}
	otherRaw, otherCSRF, _, err := ts.store.CreateAccountSession(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	otherForm := cloneValues(form)
	otherForm.Set("_csrf", otherCSRF)
	other := &http.Cookie{Name: sessionCookie, Value: otherRaw}
	otherCookie := &http.Cookie{Name: csrfCookie, Value: otherCSRF}
	rec = uiCall(t, ts, "POST", "/admin/entries/save", other, otherCookie, otherForm, nil)
	if rec.Code == http.StatusSeeOther || !strings.Contains(rec.Body.String(), "Author title") {
		t.Fatal("another session used the receipt, or input was lost")
	}
	otherAccount, otherAccountCSRF, _, _ := reviewerSession(t, ts, 4002)
	otherAccountForm := cloneValues(form)
	otherAccountForm.Set("_csrf", otherAccountCSRF.Value)
	if got := uiCall(t, ts, "POST", "/admin/entries/save", otherAccount, otherAccountCSRF, otherAccountForm, nil); got.Code == http.StatusSeeOther {
		t.Fatal("another account used the receipt")
	}
	now = now.Add(31 * time.Minute)
	rec = uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, form, nil)
	if rec.Code == http.StatusSeeOther || !strings.Contains(rec.Body.String(), "expired") ||
		!strings.Contains(rec.Body.String(), "Author title") {
		t.Fatal("expired receipt did not preserve the editor")
	}
	rec = uiCall(t, ts, "POST", "/admin/entries/assist/renew", author, csrf, form, nil)
	renewed := receiptFromPage(t, rec.Body.String())
	if renewed == receipt || calls != 1 {
		t.Fatal("receipt renewal did not rotate locally")
	}
	rec = uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, form, nil)
	if rec.Code == http.StatusSeeOther {
		t.Fatal("old receipt was reusable")
	}
	form.Set("ai_receipt", renewed)
	form.Set("apply", "1")
	rec = uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, form, nil)
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Author title") ||
		!strings.Contains(rec.Body.String(), "Automatic apply is unavailable") {
		t.Fatal("assisted draft accepted apply-when-ready or lost input")
	}
	if err := ts.store.SetSetting(ctx, "review.four_eyes", "true", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	rec = uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, form, nil)
	if rec.Code == http.StatusSeeOther || !strings.Contains(rec.Body.String(), "Author title") {
		t.Fatal("a changed review policy discarded the assisted draft")
	}
	if err := ts.store.SetSetting(ctx, "review.four_eyes", "false", store.Actor{}); err != nil {
		t.Fatal(err)
	}
	form.Del("apply")
	rec = uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("save assisted draft = %d", rec.Code)
	}
	location := rec.Header().Get("Location")
	now = now.Add(31 * time.Minute)
	rec = uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, form, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != location {
		t.Fatal("retry after a lost response did not return the same change")
	}
	changedRetry := cloneValues(form)
	changedRetry.Set("field.body", "New unsaved text")
	rec = uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, changedRetry, nil)
	if rec.Code == http.StatusSeeOther || !strings.Contains(rec.Body.String(), "New unsaved text") {
		t.Fatal("a changed retry discarded its unsaved edits")
	}
	changes, err = ts.store.ListChanges(ctx, store.ChangeFilter{})
	if err != nil || len(changes) != 1 || changes[0].Assistance == nil || changes[0].Assistance.Source != "provider" ||
		changes[0].Assistance.Provider != "openai" || changes[0].Assistance.Model != "example-model" {
		t.Fatal("generated provenance missing from submitted change")
	}
	id := changes[0].ID
	if err := service.Process(ctx, id); err != nil {
		t.Fatal(err)
	}
	if c, _ := ts.store.Change(ctx, id); c.Status != domain.ChangeReady || len(c.Checks) == 0 ||
		c.Checks[0].Name != "required-tags" || c.Checks[0].Status != domain.CheckPassed {
		t.Fatal("configured policy check did not pass on the assisted change")
	}
	if rec := ts.call(t, "POST", "/api/v1/changes/"+id+"/force", ts.admin, map[string]any{"reason": "x"}); rec.Code == http.StatusOK {
		t.Fatal("forced generated change")
	}
	reviewForm := url.Values{"_csrf": {otherAccountCSRF.Value}, "_ui": {"1"}}
	rec = uiCall(t, ts, "POST", "/admin/changes/"+id+"/approve", otherAccount, otherAccountCSRF, reviewForm, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("review = %d", rec.Code)
	}
	if _, err := ts.store.Entry(ctx, form.Get("entry_id")); err != nil {
		t.Fatalf("review did not publish: %v", err)
	}
	rec = uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, form, nil)
	if again, err := url.Parse(rec.Header().Get("Location")); rec.Code != http.StatusSeeOther || err != nil ||
		again.Path != "/admin/changes/"+id || !strings.Contains(again.Query().Get("notice"), "already submitted") {
		t.Fatal("resubmitting an applied draft did not show its existing change")
	}
	audit, err := ts.store.AuditList(ctx, 100, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range audit {
		if strings.Contains(a.Detail, form.Get("ai_prompt")) || strings.Contains(a.Detail, form.Get("ai_context")) ||
			strings.Contains(a.Detail, "fake-assist-credential") || strings.Contains(a.Detail, "<script>") {
			t.Fatal("audit leaked provider input, output or credentials")
		}
	}
}

func cloneValues(values url.Values) url.Values {
	out := url.Values{}
	for key, value := range values {
		out[key] = append([]string(nil), value...)
	}
	return out
}

func TestAssistedDraftDisabledOutageQuotaAndCSRF(t *testing.T) {
	ts := newTestServer(t)
	var logs bytes.Buffer
	ts.server.log = slog.New(slog.NewTextHandler(&logs, nil))
	// A fixed clock keeps the bucket from refilling between calls on a slow
	// runner, so the third call is always the one refused.
	ts.server.assistLimiter = newLimiter(4, 2, func() time.Time { return testClock })
	author, csrf, _, _ := reviewerSession(t, ts, 4010)
	if page := uiCall(t, ts, "GET", "/admin/entries/new?type=note", author, csrf, nil, nil); page.Code != http.StatusOK ||
		strings.Contains(page.Body.String(), `id="w-ai"`) {
		t.Fatal("the drafting widget appears while drafting is disabled")
	}
	form := assistForm(csrf.Value)
	form.Set("ai_consent", "1")
	rec := uiCall(t, ts, "POST", "/admin/entries/assist/generate", author, csrf, form, nil)
	if !strings.Contains(rec.Body.String(), "disabled") || !strings.Contains(rec.Body.String(), "Author title") {
		t.Fatal("disabled drafting did not preserve input")
	}
	withReceipt := cloneValues(form)
	withReceipt.Set("ai_receipt", "receipt-from-before-drafting-was-disabled")
	if rec := uiCall(t, ts, "POST", "/admin/entries/assist/renew", author, csrf, withReceipt, nil); !strings.Contains(rec.Body.String(), `id="w-ai"`) ||
		!strings.Contains(rec.Body.String(), "Renew draft receipt") {
		t.Fatal("an existing draft lost its renewal control while drafting is disabled")
	}
	calls := 0
	installFakeAssistant(t, ts, &calls, http.StatusBadGateway, "")
	legacy, legacyCSRF := uiLogin(t, ts, ts.admin)
	legacyForm := cloneValues(form)
	legacyForm.Set("_csrf", legacyCSRF.Value)
	if got := uiCall(t, ts, "POST", "/admin/entries/assist/generate", legacy, legacyCSRF, legacyForm, nil); got.Code != http.StatusForbidden || calls != 0 {
		t.Fatal("service-token session could generate")
	}
	viewer, err := ts.store.RegisterGitHubAccount(context.Background(), 4011, "example-viewer")
	if err != nil {
		t.Fatal(err)
	}
	viewer, err = ts.store.SetAccountAccess(context.Background(), viewer.ID, store.AccountActive, store.RoleViewer, false, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	raw, viewerCSRF, _, err := ts.store.CreateAccountSession(context.Background(), viewer)
	if err != nil {
		t.Fatal(err)
	}
	viewerForm := cloneValues(form)
	viewerForm.Set("_csrf", viewerCSRF)
	rec = uiCall(t, ts, "POST", "/admin/entries/assist/generate",
		&http.Cookie{Name: sessionCookie, Value: raw}, &http.Cookie{Name: csrfCookie, Value: viewerCSRF}, viewerForm, nil)
	if rec.Code != http.StatusForbidden || calls != 0 {
		t.Fatal("viewer could generate")
	}
	invalidCSRF := cloneValues(form)
	invalidCSRF.Set("_csrf", "wrong")
	rec = uiCall(t, ts, "POST", "/admin/entries/assist/generate", author, csrf, invalidCSRF, nil)
	if rec.Code != http.StatusForbidden || calls != 0 {
		t.Fatal("generation did not require CSRF")
	}
	for i := 0; i < 2; i++ {
		rec = uiCall(t, ts, "POST", "/admin/entries/assist/generate", author, csrf, form, nil)
		if !strings.Contains(rec.Body.String(), "provider could not produce") ||
			strings.Contains(rec.Body.String(), "fake-provider-error-secret") || !strings.Contains(rec.Body.String(), "private-editor-only") {
			t.Fatal("provider outage did not safely preserve the form")
		}
	}
	rec = uiCall(t, ts, "POST", "/admin/entries/assist/generate", author, csrf, form, nil)
	if calls != 2 || !strings.Contains(rec.Body.String(), "rate limit") {
		t.Fatal("per-account quota did not bound provider calls")
	}
	for _, secret := range []string{"fake-assist-credential", "fake-provider-error-secret", form.Get("ai_prompt"), form.Get("ai_context")} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("request log contains provider input, output or credentials")
		}
	}
}

func TestAssistedDraftChecksDisabledIsExplicit(t *testing.T) {
	ts := newTestServer(t)
	service := testChangeService(t, ts)
	service.Runner().Disabled = true
	ts.server.cfg.Checks.Disabled = true
	author, csrf, _, _ := reviewerSession(t, ts, 4020)
	calls := 0
	installFakeAssistant(t, ts, &calls, http.StatusOK,
		`{"title":"Example","tags":[],"content":{"body":"Suggested"},"links":[]}`)
	form := assistForm(csrf.Value)
	form.Set("ai_consent", "1")
	page := uiCall(t, ts, "GET", "/admin/entries/new?type=note", author, csrf, nil, nil)
	if !strings.Contains(page.Body.String(), "Policy checks are disabled") {
		t.Fatal("checks-disabled state not shown to the author")
	}
	generated := uiCall(t, ts, "POST", "/admin/entries/assist/generate", author, csrf, form, nil)
	form.Set("ai_receipt", receiptFromPage(t, generated.Body.String()))
	form.Set("field.body", "Suggested")
	rec := uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("submit = %d", rec.Code)
	}
	changes, err := ts.store.ListChanges(context.Background(), store.ChangeFilter{})
	if err != nil || len(changes) != 1 {
		t.Fatal("assisted change missing")
	}
	if err := service.Process(context.Background(), changes[0].ID); err != nil {
		t.Fatal(err)
	}
	c, err := ts.store.Change(context.Background(), changes[0].ID)
	if err != nil || c.Status != domain.ChangeReady || len(c.Checks) != 1 || c.Checks[0].Status != domain.CheckSkipped {
		t.Fatal("checks-disabled change did not record its skipped policy check")
	}
}

func TestAssistedDraftReceiptSurvivesServerRestart(t *testing.T) {
	ts := newTestServer(t)
	author, csrf, _, _ := reviewerSession(t, ts, 4030)
	calls := 0
	installFakeAssistant(t, ts, &calls, http.StatusOK, `{"title":"Example","content":{"body":"Suggestion"}}`)
	form := assistForm(csrf.Value)
	form.Set("ai_consent", "1")
	generated := uiCall(t, ts, "POST", "/admin/entries/assist/generate", author, csrf, form, nil)
	form.Set("ai_receipt", receiptFromPage(t, generated.Body.String()))
	form.Set("field.body", "Suggestion")
	restarted, err := New(ts.server.cfg, ts.store, nil)
	if err != nil {
		t.Fatal(err)
	}
	ts.server = restarted.WithClock(func() time.Time { return testClock })
	rec := uiCall(t, ts, "POST", "/admin/entries/save", author, csrf, form, nil)
	if rec.Code != http.StatusSeeOther || calls != 1 {
		t.Fatal("restart lost the session-bound draft receipt")
	}
	changes, err := ts.store.ListChanges(context.Background(), store.ChangeFilter{})
	if err != nil || len(changes) != 1 || changes[0].Assistance == nil || changes[0].Assistance.Provider != "openai" {
		t.Fatal("restart lost draft provenance")
	}
}

func TestAssistedDraftGlobalConcurrency(t *testing.T) {
	ts := newTestServer(t)
	started := make(chan struct{}, 3)
	release := make(chan struct{})
	var once sync.Once
	var wg sync.WaitGroup
	defer func() {
		once.Do(func() { close(release) })
		wg.Wait()
	}()
	ts.server.assistant = &assist.OpenAI{
		Model: "example-model", APIKey: "fake-credential",
		Client: &http.Client{Transport: assistTransport(func(r *http.Request) (*http.Response, error) {
			started <- struct{}{}
			select {
			case <-release:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
			body, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{
				"finish_reason": "stop", "message": map[string]any{"content": `{"title":"Suggestion"}`},
			}}})
			return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}, nil
		})},
	}
	type browser struct{ session, csrf *http.Cookie }
	browsers := make([]browser, 3)
	for i := range browsers {
		session, csrf, _, _ := reviewerSession(t, ts, int64(4100+i))
		browsers[i] = browser{session, csrf}
	}
	results := make(chan string, 3)
	for i := range browsers {
		form := assistForm(browsers[i].csrf.Value)
		form.Set("entry_id", []string{
			"kb_01arz3ndektsv4rrffq69g5fav",
			"kb_01arz3ndektsv4rrffq69g5faw",
			"kb_01arz3ndektsv4rrffq69g5fax",
		}[i])
		form.Set("ai_consent", "1")
		wg.Add(1)
		go func(b browser, form url.Values) {
			defer wg.Done()
			rec := uiCall(t, ts, "POST", "/admin/entries/assist/generate", b.session, b.csrf, form, nil)
			results <- rec.Body.String()
		}(browsers[i], form)
		if i < 2 {
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("generation did not start")
			}
		}
	}
	select {
	case body := <-results:
		if !strings.Contains(body, "drafting service is busy") {
			t.Fatal("third concurrent request did not fail busy")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("third request exceeded the concurrency limit")
	}
	select {
	case <-started:
		t.Fatal("more than two provider calls ran at once")
	default:
	}
	once.Do(func() { close(release) })
	wg.Wait()
}
