package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/astr4liteEx/knowledgebase/internal/change"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

func reviewerSession(t *testing.T, ts *testServer, githubID int64) (*http.Cookie, *http.Cookie, *store.Account, *store.AccountSession) {
	t.Helper()
	ctx := context.Background()
	account, err := ts.store.RegisterGitHubAccount(ctx, githubID, "example-reviewer")
	if err != nil {
		t.Fatal(err)
	}
	account, err = ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleReviewer, false, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	raw, csrf, session, err := ts.store.CreateAccountSession(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Cookie{Name: sessionCookie, Value: raw}, &http.Cookie{Name: csrfCookie, Value: csrf}, account, session
}

func TestAgentAssistedReviewRequiresAccountSession(t *testing.T) {
	ts := newTestServer(t)
	info := ts.call(t, "GET", "/api/v1/info", "", nil)
	if !strings.Contains(info.Body.String(), `"agent-assistance-v1"`) {
		t.Fatal("server did not advertise agent-assistance enforcement")
	}
	service := testChangeService(t, ts)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5fav", "assisted-note", "Assisted note", []string{"web"})
	id := "chg_01arz3ndektsv4rrffq69g5fav"
	body := map[string]any{
		"id": id, "message": "add", "agent_assisted": true,
		"ops": []any{map[string]any{"op": "add", "entry_id": entry.ID, "entry": entry}},
	}
	rec := ts.call(t, "POST", "/api/v1/changes", ts.client, body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", rec.Code, rec.Body.String())
	}
	created := decode[domain.Change](t, rec)
	if created.Assistance == nil || created.Assistance.Source != "agent" || created.Assistance.PrincipalID != created.Author.ID {
		t.Fatalf("assistance = %#v", created.Assistance)
	}
	delete(body, "agent_assisted")
	retry := decode[domain.Change](t, ts.call(t, "POST", "/api/v1/changes", ts.client, body))
	if retry.Assistance == nil {
		t.Fatal("retry removed assistance")
	}
	if err := service.Process(ctx, id); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"approve", "reject", "force"} {
		rec := ts.call(t, "POST", "/api/v1/changes/"+id+"/"+action, ts.admin, map[string]string{"reason": "reason"})
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), `"code":"permission"`) {
			t.Fatalf("%s via service token = %d: %s", action, rec.Code, rec.Body.String())
		}
	}
	if c, err := ts.store.Change(ctx, id); err != nil || c.Status != domain.ChangeReady || c.Reviewer != nil {
		t.Fatalf("a refused token decision changed the assisted change: %#v, %v", c, err)
	}
	current, err := ts.store.Change(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	unmarked := *current
	unmarked.Assistance = nil
	if err := ts.store.SaveChange(ctx, &unmarked); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("removing assistance via update = %v", err)
	}
	unmarked.Status = domain.ChangeApproved
	unmarked.Reviewer = &domain.Author{ID: "tok_test", Name: "test"}
	if _, err := ts.store.Apply(ctx, &unmarked, store.ApplyOptions{}); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("removing assistance via apply = %v", err)
	}
	admin, adminCSRF := uiLogin(t, ts, ts.admin)
	form := url.Values{"_csrf": {adminCSRF.Value}, "_ui": {"1"}}
	if rec := uiCall(t, ts, "POST", "/admin/changes/"+id+"/approve", admin, adminCSRF, form, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("token UI session approving an assisted change = %d", rec.Code)
	}
	page := uiCall(t, ts, "GET", "/admin/changes/"+id, admin, adminCSRF, nil, nil)
	if !strings.Contains(page.Body.String(), "Assisted proposal") || strings.Contains(page.Body.String(), "Force this change") {
		t.Fatal("assisted review page did not show restrictions")
	}
	reviewer, csrf, _, _ := reviewerSession(t, ts, 3001)
	form = url.Values{"_csrf": {csrf.Value}, "_ui": {"1"}, "note": {"reviewed"}}
	rec = uiCall(t, ts, "POST", "/admin/changes/"+id+"/approve", reviewer, csrf, form, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("account review = %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := ts.store.Entry(ctx, entry.ID); err != nil {
		t.Fatalf("reviewed change did not publish: %v", err)
	}
	applied, err := ts.store.Change(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ts.store.Apply(ctx, applied, store.ApplyOptions{}); !errors.Is(err, store.ErrPermission) {
		t.Fatalf("token-style retry of an applied assisted change = %v", err)
	}
	// The author can always withdraw an assisted change with a token, so one
	// no reviewer can decide does not stay open forever.
	other := noteEntry("kb_01arz3ndektsv4rrffq69g5fax", "assisted-withdrawn", "Assisted withdrawn", []string{"web"})
	withdrawn := map[string]any{
		"id": "chg_01arz3ndektsv4rrffq69g5fax", "message": "add", "agent_assisted": true,
		"ops": []any{map[string]any{"op": "add", "entry_id": other.ID, "entry": other}},
	}
	if rec := ts.call(t, "POST", "/api/v1/changes", ts.client, withdrawn); rec.Code != http.StatusCreated {
		t.Fatalf("create second assisted change = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := ts.call(t, "POST", "/api/v1/changes/chg_01arz3ndektsv4rrffq69g5fax/withdraw", ts.client, nil); rec.Code != http.StatusOK {
		t.Fatalf("author withdrawing an assisted change = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAssistedStoreRejectsRevokedOrUnprivilegedReviewer(t *testing.T) {
	ts := newTestServer(t)
	service := testChangeService(t, ts)
	ctx := context.Background()
	entry := noteEntry("kb_01arz3ndektsv4rrffq69g5faw", "assisted-two", "Assisted", []string{"web"})
	author := domain.Author{ID: "author", Name: "author"}
	id := "chg_01arz3ndektsv4rrffq69g5faw"
	req := change.CreateRequest{
		ID: id, Message: "add", Assistance: &domain.Assistance{Source: "agent", PrincipalID: author.ID},
		Ops:            []change.InputOp{{Op: domain.OpAdd, EntryID: entry.ID, Entry: entry}},
		ApplyWhenReady: &author,
	}
	if _, err := service.Create(ctx, req, author); !errors.Is(err, store.ErrInvalid) {
		t.Fatalf("apply when ready = %v", err)
	}
	req.ApplyWhenReady = nil
	if _, err := service.Create(ctx, req, author); err != nil {
		t.Fatal(err)
	}
	if err := service.Process(ctx, id); err != nil {
		t.Fatal(err)
	}
	_, _, account, session := reviewerSession(t, ts, 3002)
	reviewer := domain.Author{ID: account.ID, Name: account.Name}
	if _, err := ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleViewer, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ApproveFromAccountSession(ctx, id, reviewer, "", session.ID); !errors.Is(err, store.ErrPermission) {
		t.Fatalf("downgraded review = %v", err)
	}
	if _, err := ts.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleReviewer, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if err := ts.store.DeleteAccountSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := service.ApproveFromAccountSession(ctx, id, reviewer, "", session.ID); !errors.Is(err, store.ErrPermission) {
		t.Fatalf("revoked session review = %v", err)
	}
	account, err := ts.store.Account(ctx, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, _, replacement, err := ts.store.CreateAccountSession(ctx, account)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.RejectFromAccountSession(ctx, id, reviewer, "Needs revision", replacement.ID); err != nil {
		t.Fatalf("account rejection = %v", err)
	}
	if c, err := ts.store.Change(ctx, id); err != nil || c.Status != domain.ChangeRejected {
		t.Fatalf("rejection was not recorded: %#v %v", c, err)
	}
}
