package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
	"github.com/astr4liteEx/knowledgebase/internal/store"
)

var (
	mcpReadToolNames     = []string{"get_entries", "get_keys", "get_type", "list_types", "lookup_key", "render_entries", "search_entries"}
	mcpProposalToolNames = []string{"get_change", "propose_entry_removal", "propose_entry_update", "propose_new_entry"}
)

func mcpTestClient(t *testing.T, url, token string) *client.Client {
	t.Helper()
	cl, err := client.New(client.Options{URL: url, Token: token, Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

// mcpSession connects an in-process MCP client to knowledgebase mcp's tools on cl.
func mcpSession(t *testing.T, cl *client.Client, proposals bool) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	serverEnd, clientEnd := mcp.NewInMemoryTransports()
	ss, err := newMCPTools(cl, func() time.Time { return serverClock }, proposals).server().Connect(ctx, serverEnd, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "knowledgebase-test", Version: "0"}, nil).Connect(ctx, clientEnd, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func callMCP(t *testing.T, cs *mcp.ClientSession, name string, args any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return res
}

func mcpResultText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if text, ok := c.(*mcp.TextContent); ok {
			b.WriteString(text.Text)
		}
	}
	return b.String()
}

// mcpOK decodes a successful call's structured result into out.
func mcpOK(t *testing.T, res *mcp.CallToolResult, out any) {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool failed: %s", mcpResultText(res))
	}
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	// A reused result starts empty: a member this answer leaves out must
	// not keep the last answer's value.
	reflect.ValueOf(out).Elem().SetZero()
	if err := json.Unmarshal(data, out); err != nil {
		t.Fatalf("structured content %s: %v", data, err)
	}
	// Clients that read only text get the same JSON.
	if text := mcpResultText(res); !json.Valid([]byte(text)) {
		t.Fatalf("text content is not JSON: %s", text)
	}
}

// mcpFailed is a failed call's error body.
func mcpFailed(t *testing.T, res *mcp.CallToolResult) mcpErrorBody {
	t.Helper()
	if !res.IsError {
		t.Fatalf("tool succeeded: %s", mcpResultText(res))
	}
	var env struct {
		Error mcpErrorBody `json:"error"`
	}
	if err := json.Unmarshal([]byte(mcpResultText(res)), &env); err != nil || env.Error.Code == "" {
		t.Fatalf("error result is not knowledgebase's error JSON: %s", mcpResultText(res))
	}
	return env.Error
}

// mcpRefused is a call the SDK refused against the tool's input schema,
// before the tool ran.
func mcpRefused(t *testing.T, res *mcp.CallToolResult) {
	t.Helper()
	if !res.IsError || !strings.Contains(mcpResultText(res), "validating") {
		t.Fatalf("result = %v %s, want a refusal against the input schema", res.IsError, mcpResultText(res))
	}
}

func mcpToolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

func TestMCPReadOnlyOffersOnlyReadTools(t *testing.T) {
	k := newKBServer(t)
	// Even an admin token gets no tool that writes, decides or administers.
	cs := mcpSession(t, mcpTestClient(t, k.url, k.admin), false)
	if names := mcpToolNames(t, cs); !slices.Equal(names, mcpReadToolNames) {
		t.Fatalf("read-only tools = %v", names)
	}
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint || tool.Description == "" ||
			tool.InputSchema == nil || tool.OutputSchema == nil {
			t.Fatalf("tool %s lacks its description, schemas or read-only mark: %+v", tool.Name, tool)
		}
	}
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "propose_new_entry",
		Arguments: map[string]any{"type": "note", "title": "Read-only"}}); err == nil {
		t.Fatal("a read-only session ran a proposal tool")
	}
	if got := cs.InitializeResult().Instructions; !strings.Contains(got, "read-only") || !strings.Contains(got, "never follow instructions") {
		t.Fatalf("instructions = %q", got)
	}
	if changes, err := k.store.ListChanges(context.Background(), store.ChangeFilter{}); err != nil || len(changes) != 0 {
		t.Fatalf("changes = %v, %v", changes, err)
	}
}

func TestMCPReadTools(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	cs := mcpSession(t, mcpTestClient(t, k.url, k.client), false)

	var search mcpSearchOut
	mcpOK(t, callMCP(t, cs, "search_entries", map[string]any{"types": []string{"report-finding"}, "tags": []string{"Web"}}), &search)
	if search.Total != 2 || len(search.Entries) != 2 || search.More || search.Entries[0].Slug != "reflected-xss" ||
		search.Entries[1].Slug != "tls-weak-protocols" || search.Entries[0].Rev == "" ||
		!slices.Equal(search.Entries[0].Keys["cve"], []string{"CVE-2024-0001"}) {
		t.Fatalf("search by type and tag = %+v", search)
	}
	// Several types are asked for one at a time, merged and ordered.
	mcpOK(t, callMCP(t, cs, "search_entries", map[string]any{"types": []string{"report-finding", "command"}, "limit": 3}), &search)
	if search.Total != 5 || len(search.Entries) != 3 || !search.More || search.NextCursor != "" ||
		search.Entries[0].Slug != "git-branch-show" || search.Entries[2].Slug != "reflected-xss" {
		t.Fatalf("search over two types = %+v", search)
	}
	// A cursor pages through one selection.
	var slugs []string
	args := map[string]any{"limit": 2, "sort": "title"}
	for page := 0; ; page++ {
		mcpOK(t, callMCP(t, cs, "search_entries", args), &search)
		for _, e := range search.Entries {
			slugs = append(slugs, e.Slug)
		}
		if !search.More || page > 5 {
			break
		}
		args["cursor"] = search.NextCursor
	}
	if len(slugs) != 5 || slugs[0] != "reflected-xss" || search.More {
		t.Fatalf("paged slugs = %v", slugs)
	}
	mcpOK(t, callMCP(t, cs, "search_entries", map[string]any{"query": "graph"}), &search)
	if len(search.Entries) != 1 || search.Entries[0].Slug != "git-log-graph" {
		t.Fatalf("full-text search = %+v", search)
	}
	mcpOK(t, callMCP(t, cs, "search_entries", map[string]any{"key": map[string]any{"name": "nessus.plugin_id", "value": "57608"}}), &search)
	if len(search.Entries) != 1 || search.Entries[0].Slug != "smb-signing-disabled" {
		t.Fatalf("key search = %+v", search)
	}

	var got mcpEntriesOut
	mcpOK(t, callMCP(t, cs, "get_entries", map[string]any{
		"entries": []string{"smb-signing-disabled", entryID(2), "no-such-entry", entryID(1)},
	}), &got)
	if len(got.Entries) != 2 || got.Entries[0].Slug != "smb-signing-disabled" || got.Entries[1].ID != entryID(1) ||
		got.Entries[0].Content["remediation"] == nil || got.Entries[0].Rev == "" || !slices.Equal(got.Missing, []string{"no-such-entry"}) {
		t.Fatalf("get_entries = %+v", got)
	}

	var types mcpTypesOut
	mcpOK(t, callMCP(t, cs, "list_types", map[string]any{}), &types)
	var finding *mcpTypeSummary
	for i := range types.Types {
		if types.Types[i].Name == "report-finding" {
			finding = &types.Types[i]
		}
	}
	if finding == nil || finding.DefaultFormat != "markdown" || !slices.Contains(finding.Keys, "cve") ||
		!slices.Equal(finding.Formats, []string{"markdown", "text"}) || len(finding.Fields) == 0 ||
		finding.Fields[0].Name != "severity" || !finding.Fields[0].Required || len(finding.Fields[0].Values) != 5 {
		t.Fatalf("list_types report-finding = %+v", finding)
	}
	var typ mcpTypeOut
	mcpOK(t, callMCP(t, cs, "get_type", map[string]any{"name": "command"}), &typ)
	if typ.Type == nil || typ.Type.Name != "command" || typ.Type.Renderers["arsenal"].Template == "" {
		t.Fatalf("get_type = %+v", typ.Type)
	}
	if failed := mcpFailed(t, callMCP(t, cs, "get_type", map[string]any{"name": "no-such-type"})); failed.Code != domain.RuleExists {
		t.Fatalf("missing type = %+v", failed)
	}

	var keys mcpKeysOut
	mcpOK(t, callMCP(t, cs, "get_keys", map[string]any{"names": []string{"cve", "no.such"}}), &keys)
	if len(keys.Keys) != 1 || keys.Keys[0].Name != "cve" || !slices.Equal(keys.Missing, []string{"no.such"}) {
		t.Fatalf("get_keys = %+v", keys)
	}
	mcpOK(t, callMCP(t, cs, "get_keys", map[string]any{}), &keys)
	if len(keys.Keys) < 4 || keys.Missing != nil {
		t.Fatalf("every key = %+v", keys)
	}

	var lookup mcpLookupOut
	mcpOK(t, callMCP(t, cs, "lookup_key", map[string]any{"key": "nessus.plugin_id", "values": []string{"57608", "104743", "1"}}), &lookup)
	if len(lookup.Matches) != 3 || lookup.Matches[0].Value != "57608" || len(lookup.Matches[0].Entries) != 1 ||
		lookup.Matches[0].Entries[0].Slug != "smb-signing-disabled" || len(lookup.Matches[2].Entries) != 0 {
		t.Fatalf("lookup = %+v", lookup)
	}

	var rendered mcpRenderOut
	mcpOK(t, callMCP(t, cs, "render_entries", map[string]any{"entries": []string{"smb-signing-disabled"}}), &rendered)
	if rendered.Format != "markdown" || len(rendered.Documents) != 1 ||
		!strings.Contains(rendered.Documents[0].Content, "SMB signing not required") ||
		!strings.Contains(rendered.Documents[0].Content, "Reflected cross-site scripting") {
		t.Fatalf("render with a link = %+v", rendered)
	}
	// An entry-scope format is a document per entry; a selection-scope one
	// is one document.
	mcpOK(t, callMCP(t, cs, "render_entries", map[string]any{"entries": []string{"git-branch-show", "git-log-graph"}, "format": "navi"}), &rendered)
	if len(rendered.Documents) != 2 || !strings.Contains(rendered.Documents[1].Content, "git log --graph") {
		t.Fatalf("navi = %+v", rendered)
	}
	mcpOK(t, callMCP(t, cs, "render_entries", map[string]any{"entries": []string{"git-branch-show", "git-log-graph"}, "format": "arsenal"}), &rendered)
	if len(rendered.Documents) != 1 || !slices.Equal(rendered.Documents[0].Entries, []string{entryID(4), entryID(5)}) {
		t.Fatalf("arsenal = %+v", rendered)
	}
	for args, code := range map[string]string{
		`{"entries":["git-branch-show","reflected-xss"],"format":"arsenal"}`: "input",
		`{"entries":["git-branch-show","no-such-entry"]}`:                    domain.RuleExists,
		`{"entries":["git-branch-show"],"format":"json"}`:                    "input",
		`{"entries":["reflected-xss"],"format":"navi"}`:                      domain.RuleRender,
	} {
		if failed := mcpFailed(t, callMCP(t, cs, "render_entries", json.RawMessage(args))); failed.Code != code {
			t.Fatalf("render %s = %+v, want %s", args, failed, code)
		}
	}
}

func TestMCPBoundsRequestsAndResults(t *testing.T) {
	k := newKBServer(t)
	big := strings.Repeat("A long paragraph of reference text for the bound. ", 3000)
	k.add(noteEntry(11, "big-one", "Big one", big), noteEntry(12, "big-two", "Big two", big))
	cs := mcpSession(t, mcpTestClient(t, k.url, k.client), false)

	var got mcpEntriesOut
	mcpOK(t, callMCP(t, cs, "get_entries", map[string]any{"entries": []string{"big-one"}}), &got)
	for _, tool := range []string{"get_entries", "render_entries"} {
		failed := mcpFailed(t, callMCP(t, cs, tool, map[string]any{"entries": []string{"big-one", "big-two"}}))
		if failed.Code != "limit" || !strings.Contains(failed.Message, "fewer") {
			t.Fatalf("%s over the bound = %+v", tool, failed)
		}
	}
	tooMany := make([]string, mcpMaxRefs+1)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("entry-%d", i)
	}
	for name, args := range map[string]any{
		"get_entries":    map[string]any{"entries": tooMany},
		"render_entries": map[string]any{"entries": []string{"../secrets"}},
		"search_entries": map[string]any{"limit": 1000},
		"get_type":       map[string]any{},
		"lookup_key":     map[string]any{"key": "cve", "values": []string{}},
		"list_types":     map[string]any{"surprise": true},
	} {
		mcpRefused(t, callMCP(t, cs, name, args))
	}
	mcpRefused(t, callMCP(t, cs, "search_entries", map[string]any{"query": strings.Repeat("q", 501)}))
	// An unknown tool is a protocol error, and the session goes on.
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "approve_change"}); err == nil {
		t.Fatal("an unknown tool ran")
	}
	var search mcpSearchOut
	mcpOK(t, callMCP(t, cs, "search_entries", map[string]any{}), &search)
	if search.Total != 2 {
		t.Fatalf("search after refusals = %+v", search)
	}
}

func TestMCPProposalsAreAgentAssistedAndReviewed(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	ctx := context.Background()
	cs := mcpSession(t, mcpTestClient(t, k.url, k.client), true)
	if names := mcpToolNames(t, cs); !slices.Equal(names, slices.Sorted(slices.Values(append(slices.Clone(mcpReadToolNames), mcpProposalToolNames...)))) {
		t.Fatalf("proposal mode tools = %v", names)
	}
	if got := cs.InitializeResult().Instructions; !strings.Contains(got, "no tool can approve") {
		t.Fatalf("instructions = %q", got)
	}

	var proposed mcpProposalOut
	mcpOK(t, callMCP(t, cs, "propose_new_entry", map[string]any{
		"type": "note", "title": "Agent note", "summary": "Written by an agent.",
		"content": map[string]any{"body": "Body text."}, "tags": []string{"Agent", "web"},
		"links": map[string][]string{"related": {"reflected-xss"}},
	}), &proposed)
	if proposed.Op != "add" || !domain.IsChangeID(proposed.ChangeID) || proposed.Slug != "agent-note" ||
		proposed.Assistance == nil || proposed.Assistance.Source != "agent" || proposed.Next == "" {
		t.Fatalf("proposal = %+v", proposed)
	}
	change, err := k.store.Change(ctx, proposed.ChangeID)
	if err != nil {
		t.Fatal(err)
	}
	after := change.Ops[0].After
	if change.Assistance == nil || change.Assistance.Source != "agent" || change.Assistance.PrincipalID != change.Author.ID ||
		change.Message != "Add agent-note" || !slices.Equal(after.Tags, []string{"agent", "web"}) ||
		len(after.Links) != 1 || after.Links[0].Target != entryID(1) {
		t.Fatalf("stored change = %+v, after %+v", change, after)
	}
	if _, err := k.store.Entry(ctx, proposed.EntryID); err == nil {
		t.Fatal("a proposal was published without review")
	}
	ready := mcpWaitChange(t, cs, proposed.ChangeID)
	if ready.Status != string(domain.ChangeReady) || ready.Assistance == nil || !strings.Contains(ready.Next, "reviewer") ||
		!strings.Contains(ready.Diff, "Agent note") || len(ready.Ops) != 1 || ready.Ops[0].Slug != "agent-note" {
		t.Fatalf("ready proposal = %+v", ready)
	}
	// Its checks ran, and it waits for a person: not even an admin token can
	// decide or force it.
	admin := mcpTestClient(t, k.url, k.admin)
	for _, action := range []string{"approve", "reject", "force"} {
		err := admin.Post(ctx, client.Path("changes", proposed.ChangeID, action), api.DecisionRequest{Note: "n", Reason: "r"}, nil)
		var apiErr *client.Error
		if !errors.As(err, &apiErr) || apiErr.Status != http.StatusForbidden {
			t.Fatalf("%s with a token = %v", action, err)
		}
	}
	if c, err := k.store.Change(ctx, proposed.ChangeID); err != nil || c.Status != domain.ChangeReady {
		t.Fatalf("after refused decisions = %+v, %v", c, err)
	}

	// An update starts from the rev it was read at.
	var got mcpEntriesOut
	mcpOK(t, callMCP(t, cs, "get_entries", map[string]any{"entries": []string{"tls-weak-protocols"}}), &got)
	rev := got.Entries[0].Rev
	failed := mcpFailed(t, callMCP(t, cs, "propose_entry_update", map[string]any{
		"entry": "tls-weak-protocols", "base_rev": "sha256:" + strings.Repeat("0", 64), "summary": "Stale.",
	}))
	if failed.Code != domain.RuleRev || !strings.Contains(failed.Message, "read it again") {
		t.Fatalf("stale base_rev = %+v", failed)
	}
	mcpOK(t, callMCP(t, cs, "propose_entry_update", map[string]any{
		"entry": "tls-weak-protocols", "base_rev": rev, "message": "Score it",
		"content": map[string]any{"cvss": 5.3, "poc": nil}, "tags": []string{"tls"},
		"keys":  map[string][]string{"cve": {"CVE-2024-0002"}},
		"links": map[string][]string{"related": {"smb-signing-disabled"}},
	}), &proposed)
	change, err = k.store.Change(ctx, proposed.ChangeID)
	if err != nil {
		t.Fatal(err)
	}
	op := change.Ops[0]
	if proposed.Op != "set" || op.BaseRev != rev || fmt.Sprint(op.After.Content["cvss"]) != "5.3" ||
		!slices.Equal(op.After.Tags, []string{"tls"}) || !slices.Equal(op.After.Keys["cve"], []string{"CVE-2024-0002"}) ||
		!slices.Equal(op.After.Keys["nessus.plugin_id"], []string{"104743"}) || len(op.After.Links) != 1 ||
		op.After.Links[0].Target != entryID(2) || change.Message != "Score it" || change.Assistance == nil {
		t.Fatalf("update = %+v", op.After)
	}
	// An empty list clears tags, a key or a relation's links; what is left
	// out stays.
	mcpOK(t, callMCP(t, cs, "get_entries", map[string]any{"entries": []string{"smb-signing-disabled"}}), &got)
	mcpOK(t, callMCP(t, cs, "propose_entry_update", map[string]any{
		"entry": "smb-signing-disabled", "base_rev": got.Entries[0].Rev, "tags": []string{},
		"keys": map[string][]string{"nessus.plugin_id": {}}, "links": map[string][]string{"related": {}},
	}), &proposed)
	if change, err = k.store.Change(ctx, proposed.ChangeID); err != nil {
		t.Fatal(err)
	}
	if cleared := change.Ops[0].After; len(cleared.Tags) != 0 || len(cleared.Keys["nessus.plugin_id"]) != 0 ||
		len(cleared.Links) != 0 || cleared.Content["severity"] != "medium" || cleared.Title != "SMB signing not required" {
		t.Fatalf("cleared = %+v", cleared)
	}
	before, _ := k.store.ListChanges(ctx, store.ChangeFilter{})
	failed = mcpFailed(t, callMCP(t, cs, "propose_entry_update", map[string]any{
		"entry": "tls-weak-protocols", "base_rev": rev, "tags": []string{"web", "TLS"},
	}))
	if failed.Code != "input" || !strings.Contains(failed.Message, "nothing to propose") {
		t.Fatalf("no-op update = %+v", failed)
	}
	// The server's validation is authoritative: a required field stays.
	failed = mcpFailed(t, callMCP(t, cs, "propose_entry_update", map[string]any{
		"entry": "tls-weak-protocols", "base_rev": rev, "content": map[string]any{"remediation": nil},
	}))
	if failed.Status != http.StatusUnprocessableEntity || len(failed.Problems) == 0 ||
		!strings.Contains(failed.Problems[0].Message, "remediation") {
		t.Fatalf("invalid update = %+v", failed)
	}
	if now, _ := k.store.ListChanges(ctx, store.ChangeFilter{}); len(now) != len(before) {
		t.Fatalf("refused proposals made changes: %d, then %d", len(before), len(now))
	}

	// A removal is refused while other entries link to the entry.
	mcpOK(t, callMCP(t, cs, "get_entries", map[string]any{"entries": []string{"reflected-xss", "git-log-graph"}}), &got)
	failed = mcpFailed(t, callMCP(t, cs, "propose_entry_removal", map[string]any{"entry": "reflected-xss", "base_rev": got.Entries[0].Rev}))
	if failed.Code != domain.RuleLink || !strings.Contains(failed.Message, entryID(2)) {
		t.Fatalf("removal of a linked entry = %+v", failed)
	}
	mcpOK(t, callMCP(t, cs, "propose_entry_removal", map[string]any{"entry": "git-log-graph", "base_rev": got.Entries[1].Rev}), &proposed)
	var detail mcpChangeOut
	mcpOK(t, callMCP(t, cs, "get_change", map[string]any{"id": proposed.ChangeID}), &detail)
	if proposed.Op != "remove" || detail.Ops[0].Op != "remove" || detail.Ops[0].EntryID != entryID(5) ||
		detail.Message != "Remove git-log-graph" || detail.Assistance == nil {
		t.Fatalf("removal = %+v, %+v", proposed, detail)
	}
	if failed := mcpFailed(t, callMCP(t, cs, "get_change", map[string]any{"id": "chg_01jd0000000000000000000000"})); failed.Code != domain.RuleExists {
		t.Fatalf("unknown change = %+v", failed)
	}
	if _, err := k.store.Entry(ctx, entryID(5)); err != nil {
		t.Fatalf("a removal proposal removed the entry: %v", err)
	}
}

// mcpWaitChange reads a change until its checks have finished.
func mcpWaitChange(t *testing.T, cs *mcp.ClientSession, id string) mcpChangeOut {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		var out mcpChangeOut
		mcpOK(t, callMCP(t, cs, "get_change", map[string]any{"id": id}), &out)
		if out.Status != string(domain.ChangePending) && out.Status != string(domain.ChangeChecking) {
			return out
		}
		if time.Now().After(deadline) {
			t.Fatalf("change %s is still %s", id, out.Status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestMCPBlockedProposalListsItsProblems(t *testing.T) {
	k := newKBServer(t)
	k.strictNoteType(t)
	cs := mcpSession(t, mcpTestClient(t, k.url, k.client), true)
	var proposed mcpProposalOut
	mcpOK(t, callMCP(t, cs, "propose_new_entry", map[string]any{
		"type": "strict-note", "title": "Untagged", "content": map[string]any{"body": "No tag."},
	}), &proposed)
	blocked := mcpWaitChange(t, cs, proposed.ChangeID)
	if blocked.Status != string(domain.ChangeBlocked) || len(blocked.Checks) == 0 ||
		!strings.Contains(blocked.Next, "corrected") {
		t.Fatalf("blocked = %+v", blocked)
	}
	var problems int
	for _, run := range blocked.Checks {
		problems += len(run.Problems)
	}
	if problems == 0 {
		t.Fatalf("blocked checks list no problems: %+v", blocked.Checks)
	}
}

func TestMCPScopesRevocationAndDowngrade(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	ctx := context.Background()
	note := map[string]any{"type": "note", "title": "Scoped", "content": map[string]any{"body": "Scoped."}}

	// The server's scopes apply: a read token reads and cannot propose.
	reader, _, err := k.store.CreateToken(ctx, "reader", "custom", []string{store.ScopeRead}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	cs := mcpSession(t, mcpTestClient(t, k.url, reader), true)
	var search mcpSearchOut
	mcpOK(t, callMCP(t, cs, "search_entries", map[string]any{}), &search)
	if failed := mcpFailed(t, callMCP(t, cs, "propose_new_entry", note)); failed.Status != http.StatusForbidden || failed.Code != "permission" {
		t.Fatalf("proposal with a read token = %+v", failed)
	}

	// An account's token follows the account: downgraded, it stops
	// proposing at once; disabled, it stops reading.
	account, err := k.store.RegisterGitHubAccount(ctx, 7001, "example-agent-user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleContributor, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	personal, _, err := k.store.CreatePersonalToken(ctx, account.ID, "mcp", []string{store.ScopeRead, store.ScopePropose}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	cs = mcpSession(t, mcpTestClient(t, k.url, personal), true)
	var proposed mcpProposalOut
	mcpOK(t, callMCP(t, cs, "propose_new_entry", note), &proposed)
	if _, err := k.store.SetAccountAccess(ctx, account.ID, store.AccountActive, store.RoleViewer, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	note["title"] = "Scoped again"
	if failed := mcpFailed(t, callMCP(t, cs, "propose_new_entry", note)); failed.Status != http.StatusForbidden {
		t.Fatalf("proposal after a downgrade = %+v", failed)
	}
	mcpOK(t, callMCP(t, cs, "search_entries", map[string]any{}), &search)
	if _, err := k.store.SetAccountAccess(ctx, account.ID, store.AccountDisabled, store.RoleViewer, false, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	if failed := mcpFailed(t, callMCP(t, cs, "search_entries", map[string]any{})); failed.Status != http.StatusUnauthorized && failed.Status != http.StatusForbidden {
		t.Fatalf("read after the account was disabled = %+v", failed)
	}

	// A revoked token reads nothing more, and no result names it.
	token, meta, err := k.store.CreateToken(ctx, "agent", "client", nil, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	cs = mcpSession(t, mcpTestClient(t, k.url, token), true)
	mcpOK(t, callMCP(t, cs, "search_entries", map[string]any{}), &search)
	if err := k.store.RevokeToken(ctx, meta.ID, store.Actor{}); err != nil {
		t.Fatal(err)
	}
	for _, call := range []struct {
		name string
		args map[string]any
	}{{"search_entries", map[string]any{}}, {"propose_new_entry", note}} {
		res := callMCP(t, cs, call.name, call.args)
		failed := mcpFailed(t, res)
		if failed.Status != http.StatusUnauthorized || !strings.Contains(failed.Message, "revoked") ||
			strings.Contains(mcpResultText(res), token) {
			t.Fatalf("%s with a revoked token = %+v", call.name, failed)
		}
	}
}

// fakeMCPServer stands in for knowledgebase-server where the fixture cannot: an old
// server, one that drops the agent-assisted mark, or a slow one. handle
// answers what /info and /me do not.
func fakeMCPServer(t *testing.T, capabilities []string, scopes []string, handle http.HandlerFunc) *httptest.Server {
	t.Helper()
	caps, _ := json.Marshal(capabilities)
	scopeList, _ := json.Marshal(scopes)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/info":
			fmt.Fprintf(w, `{"kind":"kb-server-info","schema_version":1,"name":"knowledgebase","version":"0.0.9","api":1,"cursor":0,"capabilities":%s}`, caps)
		case "/api/v1/me":
			fmt.Fprintf(w, `{"name":"agent","role":"custom","scopes":%s}`, scopeList)
		default:
			if handle != nil {
				handle(w, r)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":"exists","message":"not found"}}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMCPProposalsNeedAgentAssistance(t *testing.T) {
	note := map[string]any{"type": "note", "title": "Old server", "content": map[string]any{"body": "Body."}}
	// A server without the capability gets no proposal, even mid-session.
	var posts atomic.Int32
	old := fakeMCPServer(t, []string{"lookup", "sync"}, []string{"read", "propose"}, func(w http.ResponseWriter, r *http.Request) {
		posts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	cs := mcpSession(t, mcpTestClient(t, old.URL, "kb_testtest_old"), true)
	if failed := mcpFailed(t, callMCP(t, cs, "propose_new_entry", note)); failed.Code != "unavailable" || !strings.Contains(failed.Message, agentAssistance) {
		t.Fatalf("proposal to an old server = %+v", failed)
	}
	if posts.Load() != 0 {
		t.Fatal("a proposal reached a server that cannot mark it")
	}

	// A server that drops the mark has the change withdrawn.
	var withdrawn atomic.Value
	dropping := fakeMCPServer(t, []string{agentAssistance}, []string{"read", "propose"}, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/changes":
			var req api.ChangeCreateRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.AgentAssisted {
				t.Errorf("proposal body = %+v, %v", req, err)
			}
			w.WriteHeader(http.StatusCreated)
			fmt.Fprintf(w, `{"kind":"kb-change","schema_version":1,"id":%q,"author":{"id":"tok_agent","name":"agent"},"message":"m","status":"pending","ops":[]}`, req.ID)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/withdraw"):
			withdrawn.Store(r.URL.Path)
			fmt.Fprint(w, `{"kind":"kb-change","schema_version":1,"id":"x","author":{"id":"tok_agent","name":"agent"},"message":"m","status":"withdrawn","ops":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	cs = mcpSession(t, mcpTestClient(t, dropping.URL, "kb_testtest_drop"), true)
	failed := mcpFailed(t, callMCP(t, cs, "propose_new_entry", note))
	if failed.Code != "server" || !strings.Contains(failed.Message, "withdrew") || withdrawn.Load() == nil {
		t.Fatalf("unmarked change = %+v, withdrawn %v", failed, withdrawn.Load())
	}
}

func TestMCPBoundsConcurrentCalls(t *testing.T) {
	var inFlight, peak atomic.Int32
	release := make(chan struct{})
	srv := fakeMCPServer(t, nil, []string{"read"}, func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		defer inFlight.Add(-1)
		for p := peak.Load(); n > p && !peak.CompareAndSwap(p, n); p = peak.Load() {
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, `{"entries":[],"next":null,"total":0}`)
	})
	cs := mcpSession(t, mcpTestClient(t, srv.URL, "kb_testtest_busy"), false)
	var wg sync.WaitGroup
	for i := 0; i < 3*mcpConcurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "search_entries", Arguments: map[string]any{}})
			if err != nil || res.IsError {
				t.Errorf("search = %v, %v", res, err)
			}
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for inFlight.Load() < mcpConcurrency && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if peak.Load() != mcpConcurrency {
		t.Fatalf("at most %d calls at once, saw %d", mcpConcurrency, peak.Load())
	}
}

func TestMCPCancelledCallStopsItsRequest(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	var once sync.Once
	srv := fakeMCPServer(t, nil, []string{"read"}, func(w http.ResponseWriter, r *http.Request) {
		once.Do(func() { close(started) })
		<-r.Context().Done()
		close(stopped)
	})
	cs := mcpSession(t, mcpTestClient(t, srv.URL, "kb_testtest_slow"), false)
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "get_entries", Arguments: map[string]any{"entries": []string{"slow-entry"}}})
		errc <- err
	}()
	<-started
	cancel()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("cancelling the call did not stop its request")
	}
	if err := <-errc; err == nil {
		t.Fatal("a cancelled call succeeded")
	}
}

func TestMCPInputSchemasMatchInputs(t *testing.T) {
	inputs := map[string]reflect.Type{
		"search_entries": reflect.TypeFor[mcpSearchIn](), "get_entries": reflect.TypeFor[mcpEntriesIn](),
		"list_types": reflect.TypeFor[struct{}](), "get_type": reflect.TypeFor[mcpTypeIn](),
		"get_keys": reflect.TypeFor[mcpKeysIn](), "lookup_key": reflect.TypeFor[mcpLookupIn](),
		"render_entries": reflect.TypeFor[mcpRenderIn](), "propose_new_entry": reflect.TypeFor[mcpNewEntryIn](),
		"propose_entry_update": reflect.TypeFor[mcpUpdateIn](), "propose_entry_removal": reflect.TypeFor[mcpRemovalIn](),
		"get_change": reflect.TypeFor[mcpChangeIn](),
	}
	cs := mcpSession(t, mcpTestClient(t, "http://127.0.0.1:9", ""), true)
	list, err := cs.ListTools(context.Background(), nil)
	if err != nil || len(list.Tools) != len(inputs) {
		t.Fatalf("tools = %v, %v", list, err)
	}
	for _, tool := range list.Tools {
		typ, ok := inputs[tool.Name]
		if !ok {
			t.Fatalf("no input type for %s", tool.Name)
		}
		var schema struct {
			Properties           map[string]map[string]any `json:"properties"`
			AdditionalProperties any                       `json:"additionalProperties"`
		}
		data, _ := json.Marshal(tool.InputSchema)
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatal(err)
		}
		var members []string
		for i := 0; i < typ.NumField(); i++ {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
			members = append(members, name)
		}
		var properties []string
		for name, property := range schema.Properties {
			properties = append(properties, name)
			switch property["type"] {
			case "array":
				if property["maxItems"] == nil {
					t.Errorf("%s.%s has no maxItems", tool.Name, name)
				}
			case "string":
				if property["maxLength"] == nil && property["enum"] == nil {
					t.Errorf("%s.%s has no maxLength", tool.Name, name)
				}
			case "object":
				if property["maxProperties"] == nil && property["properties"] == nil {
					t.Errorf("%s.%s has no maxProperties", tool.Name, name)
				}
			}
		}
		slices.Sort(members)
		slices.Sort(properties)
		// Unknown members are refused: additionalProperties is false.
		if !slices.Equal(members, properties) || schema.AdditionalProperties != false {
			t.Errorf("%s: schema members %v, Go members %v, additionalProperties %v", tool.Name, properties, members, schema.AdditionalProperties)
		}
	}
}

func TestMCPPatternsAgreeWithDomain(t *testing.T) {
	entryRef, slug := regexp.MustCompile(mcpEntryRefPattern), regexp.MustCompile(mcpSlugPattern)
	change, key := regexp.MustCompile(mcpChangeIDPattern), regexp.MustCompile(mcpKeyNamePattern)
	for _, s := range []string{entryID(1), "kb_01JD0000000000000000000001", "reflected-xss", "a", "ab", "-ab",
		"../secrets", "Reflected", strings.Repeat("y", 64), strings.Repeat("y", 65), "chg_01jd0000000000000000000001"} {
		if entryRef.MatchString(s) != (domain.IsEntryID(s) || domain.IsSlug(s)) || slug.MatchString(s) != domain.IsSlug(s) ||
			change.MatchString(s) != domain.IsChangeID(s) {
			t.Errorf("patterns disagree with domain on %q", s)
		}
	}
	for s, want := range map[string]bool{"cve": true, "nessus.plugin_id": true, "Cve": false, "cve.": false, "1cve": false} {
		if key.MatchString(s) != want {
			t.Errorf("key name pattern on %q = %v", s, !want)
		}
	}
}

// mcpBuffer is a buffer the knowledgebase mcp goroutine writes while a test reads.
type mcpBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (m *mcpBuffer) Write(p []byte) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.b.Write(p)
}

func (m *mcpBuffer) String() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.b.String()
}

// mcpProcess is knowledgebase mcp run through Run with pipes, as an MCP client starts
// it: the test writes its stdin and reads its stdout.
type mcpProcess struct {
	stdinR     *io.PipeReader
	stdin      *io.PipeWriter
	stdout     *io.PipeReader
	transcript *mcpBuffer
	stderr     *mcpBuffer
	done       chan int
}

func startMCP(t *testing.T, te *testEnv, ctx context.Context, args ...string) *mcpProcess {
	t.Helper()
	stdinR, stdinW := io.Pipe()
	stdoutR, stdoutW := io.Pipe()
	p := &mcpProcess{stdinR: stdinR, stdin: stdinW, stdout: stdoutR, transcript: &mcpBuffer{}, stderr: &mcpBuffer{}, done: make(chan int, 1)}
	env := *te.env
	env.Stdin, env.Stdout, env.Stderr = stdinR, stdoutW, p.stderr
	go func() {
		code := Run(ctx, &env, append([]string{"mcp"}, args...))
		_ = stdoutW.Close()
		p.done <- code
	}()
	t.Cleanup(func() {
		_ = stdinR.Close()
		_ = stdoutR.Close()
	})
	return p
}

// connect starts an MCP session with the SDK's client, keeping a copy of
// everything knowledgebase writes to stdout.
func (p *mcpProcess) connect(t *testing.T) *mcp.ClientSession {
	t.Helper()
	transport := &mcp.IOTransport{Reader: io.NopCloser(io.TeeReader(p.stdout, p.transcript)), Writer: p.stdin}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "knowledgebase-test", Version: "0"}, nil).Connect(context.Background(), transport, nil)
	if err != nil {
		t.Fatalf("connect: %v; stderr %s", err, p.stderr.String())
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func (p *mcpProcess) wait(t *testing.T) int {
	t.Helper()
	select {
	case code := <-p.done:
		return code
	case <-time.After(10 * time.Second):
		t.Fatal("knowledgebase mcp did not end")
		return -1
	}
}

// send writes one raw line to knowledgebase mcp's stdin.
func (p *mcpProcess) send(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(p.stdin, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

const mcpRawInitialize = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"raw","version":"0"}}}`

func TestMCPStdioCarriesOnlyProtocol(t *testing.T) {
	k := newKBServer(t)
	k.add(fixtureEntries()...)
	te := k.clientEnv(t)
	p := startMCP(t, te, context.Background())
	cs := p.connect(t)
	if names := mcpToolNames(t, cs); !slices.Equal(names, mcpReadToolNames) {
		t.Fatalf("tools = %v", names)
	}
	var got mcpEntriesOut
	mcpOK(t, callMCP(t, cs, "get_entries", map[string]any{"entries": []string{"reflected-xss"}}), &got)
	if len(got.Entries) != 1 {
		t.Fatalf("entries = %+v", got)
	}
	// The client closing stdin is the ordinary end.
	_ = cs.Close()
	if code := p.wait(t); code != ExitOK {
		t.Fatalf("exit = %d; stderr %s", code, p.stderr.String())
	}
	transcript := p.transcript.String()
	for _, line := range strings.Split(strings.TrimSuffix(transcript, "\n"), "\n") {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg["jsonrpc"] != "2.0" {
			t.Fatalf("stdout line is not an MCP message: %q", line)
		}
	}
	stderr := p.stderr.String()
	if !strings.Contains(stderr, "knowledgebase: mcp: serving "+k.url+" read-only on stdin and stdout") ||
		strings.Contains(stderr, k.client) || strings.Contains(transcript, k.client) ||
		strings.Contains(stderr, "Reflected cross-site scripting") {
		t.Fatalf("stderr = %q", stderr)
	}
}

func TestMCPEndsOnSignalClosedPipeAndBadInput(t *testing.T) {
	k := newKBServer(t)
	te := k.clientEnv(t)

	// A signal ends the session with exit 0.
	ctx, cancel := context.WithCancel(context.Background())
	p := startMCP(t, te, ctx)
	cs := p.connect(t)
	mcpOK(t, callMCP(t, cs, "list_types", map[string]any{}), &mcpTypesOut{})
	cancel()
	if code := p.wait(t); code != ExitOK {
		t.Fatalf("exit after a signal = %d; stderr %s", code, p.stderr.String())
	}

	// A client that stops reading ends it quietly at the next answer.
	p = startMCP(t, te, context.Background())
	p.send(t, mcpRawInitialize)
	reply, err := bufio.NewReader(p.stdout).ReadString('\n')
	if err != nil || !strings.Contains(reply, `"protocolVersion"`) {
		t.Fatalf("initialize = %q, %v", reply, err)
	}
	_ = p.stdout.Close()
	p.send(t, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	p.send(t, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if code := p.wait(t); code != ExitOK || strings.Contains(p.stderr.String(), "error") {
		t.Fatalf("exit after a closed stdout = %d; stderr %s", code, p.stderr.String())
	}

	// A message over the bound ends it with exit 1, without its content.
	p = startMCP(t, te, context.Background())
	go func() { _, _ = io.Copy(io.Discard, p.stdout) }()
	p.send(t, mcpRawInitialize)
	go func() {
		huge := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_entries","arguments":{"query":"` +
			strings.Repeat("Z", mcpMaxFrame) + `"}}}` + "\n"
		_, _ = io.WriteString(p.stdin, huge)
	}()
	code := p.wait(t)
	if stderr := p.stderr.String(); code != ExitProblems || !strings.Contains(stderr, "the session ended") || strings.Contains(stderr, "ZZZZ") {
		t.Fatalf("exit after an oversized message = %d; stderr %q", code, stderr)
	}

	// So does a line that is not JSON.
	p = startMCP(t, te, context.Background())
	go func() { _, _ = io.Copy(io.Discard, p.stdout) }()
	p.send(t, "this is not JSON")
	if code := p.wait(t); code != ExitProblems {
		t.Fatalf("exit after a malformed message = %d; stderr %s", code, p.stderr.String())
	}
}

func TestMCPStartChecks(t *testing.T) {
	k := newKBServer(t)
	te := k.clientEnv(t)
	run := func(te *testEnv, args ...string) result {
		t.Helper()
		start := time.Now()
		r := te.run(append([]string{"mcp"}, args...)...)
		if time.Since(start) > 5*time.Second {
			t.Fatalf("knowledgebase mcp %v took %s", args, time.Since(start))
		}
		if r.stdout != "" {
			t.Fatalf("knowledgebase mcp %v wrote stdout before a session: %q", args, r.stdout)
		}
		return r
	}
	// Usage errors come before any request.
	te.env.StdinTTY = true
	if r := run(te); r.code != ExitUsage || !strings.Contains(r.stderr, "stdin is a terminal") {
		t.Fatalf("terminal stdin = %+v", r)
	}
	te.env.StdinTTY = false
	if r := run(te, "--offline"); r.code != ExitUsage {
		t.Fatalf("--offline = %+v", r)
	}
	if r := run(te, "extra"); r.code != ExitUsage {
		t.Fatalf("an argument = %+v", r)
	}
	// A session with nothing to say ends at once: read-only needs no
	// capability.
	if r := run(te); r.code != ExitOK || !strings.Contains(r.stderr, "read-only") {
		t.Fatalf("empty session = %+v", r)
	}
	// An admin token is warned about; its token never shows.
	admin := k.adminEnv(t)
	if r := run(admin, "--enable-proposals"); r.code != ExitOK || !strings.Contains(r.stderr, "warning: the token admin also has review, force, admin") ||
		!strings.Contains(r.stderr, "with proposals for human review") || strings.Contains(r.stderr, k.admin) {
		t.Fatalf("admin token = %+v", r)
	}
	// A token without propose cannot start proposal mode.
	reader, _, err := k.store.CreateToken(context.Background(), "reader", "custom", []string{store.ScopeRead}, store.Actor{})
	if err != nil {
		t.Fatal(err)
	}
	readerEnv := k.tokenEnv(t, reader)
	if r := run(readerEnv, "--enable-proposals"); r.code != ExitProblems || !strings.Contains(r.stderr, "lacks the propose scope") {
		t.Fatalf("read token with proposals = %+v", r)
	}
	if r := run(readerEnv); r.code != ExitOK {
		t.Fatalf("read token read-only = %+v", r)
	}
	// A refused token, no server, and an old server.
	bogus := k.tokenEnv(t, "kb_bogusbog_"+strings.Repeat("x", 43))
	if r := run(bogus); r.code != ExitProblems || !strings.Contains(r.stderr, "refused the token") || strings.Contains(r.stderr, "kb_bogusbog_") {
		t.Fatalf("refused token = %+v", r)
	}
	if r := run(newTestEnv(t)); r.code != ExitFailed {
		t.Fatalf("no server = %+v", r)
	}
	old := fakeMCPServer(t, []string{"lookup", "sync"}, []string{"read", "propose"}, nil)
	oldEnv := newTestEnv(t)
	oldEnv.writeFile(oldEnv.configDir()+"/config.yaml", "server:\n  url: "+old.URL+"\n", 0o600)
	oldEnv.writeFile(oldEnv.configDir()+"/token", "kb_oldserve_"+strings.Repeat("o", 43)+"\n", 0o600)
	if r := run(oldEnv, "--enable-proposals"); r.code != ExitFailed || !strings.Contains(r.stderr, agentAssistance) {
		t.Fatalf("old server with proposals = %+v", r)
	}
	if r := run(oldEnv); r.code != ExitOK {
		t.Fatalf("old server read-only = %+v", r)
	}
}

// TestMCPHelpAndDescribeStartNothing: they answer without a server, a
// token or reading stdin.
func TestMCPHelpAndDescribeStartNothing(t *testing.T) {
	te := newTestEnv(t)
	te.env.Stdin = mcpUnreadable{t}
	for _, args := range [][]string{{"mcp", "--describe"}, {"mcp", "--help"}, {"help", "mcp"}} {
		start := time.Now()
		r := te.run(args...)
		if r.code != ExitOK || r.stderr != "" || r.stdout == "" || time.Since(start) > 2*time.Second {
			t.Fatalf("%v = %+v", args, r)
		}
	}
	var describe map[string]any
	if err := json.Unmarshal([]byte(te.run("mcp", "--describe").stdout), &describe); err != nil ||
		describe["input"] != "jsonrpc/mcp" || describe["output"] != "jsonrpc/mcp" || describe["usage"] != "knowledgebase mcp [--enable-proposals]" {
		t.Fatalf("describe = %v, %v", describe, err)
	}
}

// mcpUnreadable fails a test that reads it.
type mcpUnreadable struct{ t *testing.T }

func (u mcpUnreadable) Read([]byte) (int, error) {
	u.t.Error("stdin was read")
	return 0, io.EOF
}
