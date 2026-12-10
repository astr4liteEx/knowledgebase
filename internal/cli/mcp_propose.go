package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/astr4liteEx/knowledgebase/internal/api"
	"github.com/astr4liteEx/knowledgebase/internal/client"
	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// The proposal tools exist only with --enable-proposals. Each submits one
// op as an ordinary change through POST /api/v1/changes, marked
// agent_assisted, so the server runs structural validation and the
// deployment's checks, refuses force and apply-when-ready, and keeps it for
// an approved reviewer's decision in the web UI. No tool decides, forces or
// withdraws a change.

// The proposal tools' bounds, besides the server's own limits.
const (
	// mcpMaxSlugTargets link targets may be named by slug in one proposal;
	// each costs a read. Entry IDs cost nothing.
	mcpMaxSlugTargets = 50
	// mcpMaxCheckProblems problems are listed per check run.
	mcpMaxCheckProblems = 20
	// mcpMaxDiff bytes of a change's text diff are returned.
	mcpMaxDiff = 64 << 10
)

func (t *mcpTools) addProposalTools(s *mcp.Server) {
	review := " The server validates it against the entry's type and runs the checks the deployment configures; " +
		"then an approved reviewer approves or rejects it in knowledgebase's web UI. Nothing is published before that, and " +
		"no tool can approve it. It is marked agent-assisted. Follow it with get_change."
	baseRev := func(verb string) *jsonschema.Schema {
		return mcpName("The rev get_entries returned for the entry; if the entry has changed since, nothing is "+
			verb, "", 200)
	}
	message := func(def string) *jsonschema.Schema {
		return mcpText("What the change does and why, for the reviewer; "+def+" when left out", domain.MaxChangeMessageChar)
	}
	tags := func(description string) *jsonschema.Schema {
		return mcpArray(description, mcpName("A tag", "", 64), 0, domain.MaxTags)
	}
	keys := func(description string) *jsonschema.Schema {
		return mcpLists(description, mcpKeyNamePattern, 50, domain.MaxKeyValues, domain.MaxKeyValueChars)
	}
	links := func(description string) *jsonschema.Schema {
		return mcpLists(description, mcpSlugPattern, 50, domain.MaxLinks, 64)
	}
	content := func(description string) *jsonschema.Schema {
		return &jsonschema.Schema{Type: "object", Description: description, MaxProperties: jsonschema.Ptr(200)}
	}

	addMCPTool(s, t, &mcp.Tool{
		Name:        "propose_new_entry",
		Title:       "Propose a new entry",
		Description: "Propose a new entry of a type list_types names, with the content fields get_type defines." + review,
		InputSchema: mcpObject(map[string]*jsonschema.Schema{
			"type":    mcpTypeName("The entry's type"),
			"title":   mcpName("The title", "", domain.MaxTitleChars),
			"slug":    mcpName("The short name links and URLs use; made from the title when left out", mcpSlugPattern, 64),
			"summary": mcpText("One or two sentences", domain.MaxSummaryBytes),
			"content": content("The type's content fields by name, each a value of the field's type"),
			"tags":    tags("Tags"),
			"keys":    keys(`Key values by key name, such as {"cve": ["CVE-2024-0001"]}`),
			"links":   links("Entries this one links to, by relation: entry IDs or slugs"),
			"message": message("Add <slug>"),
		}, "type", "title"),
		OutputSchema: mcpOutput[mcpProposalOut](),
		Annotations:  mcpProposes("Propose a new entry", false),
	}, t.proposeNewEntry)

	addMCPTool(s, t, &mcp.Tool{
		Name:  "propose_entry_update",
		Title: "Propose changing an entry",
		Description: "Propose changing a published entry. Only the members given change: content fields, keys " +
			"and relations by name, and tags as a whole list. Read the entry with get_entries first and pass its rev " +
			"as base_rev; if it has changed since, the proposal is refused, so read it again." + review,
		InputSchema: mcpObject(map[string]*jsonschema.Schema{
			"entry":    mcpEntryRef("The entry to change: its ID or slug"),
			"base_rev": baseRev("proposed"),
			"title":    mcpName("A new title", "", domain.MaxTitleChars),
			"summary":  mcpText("A new summary; an empty string clears it", domain.MaxSummaryBytes),
			"content":  content("Content fields to change, by name; null removes an optional field"),
			"tags":     tags("The whole new tag list; an empty list removes every tag"),
			"keys":     keys("Key values to replace, by key name; an empty list removes the key"),
			"links":    links("Link targets to replace, by relation, as entry IDs or slugs; an empty list removes the relation's links"),
			"message":  message("Update <slug>"),
		}, "entry", "base_rev"),
		OutputSchema: mcpOutput[mcpProposalOut](),
		Annotations:  mcpProposes("Propose changing an entry", true),
	}, t.proposeEntryUpdate)

	addMCPTool(s, t, &mcp.Tool{
		Name:  "propose_entry_removal",
		Title: "Propose removing an entry",
		Description: "Propose removing a published entry. It is refused while other entries link to it: propose " +
			"removing those links first. Pass the entry's rev from get_entries as base_rev." + review,
		InputSchema: mcpObject(map[string]*jsonschema.Schema{
			"entry":    mcpEntryRef("The entry to remove: its ID or slug"),
			"base_rev": baseRev("proposed"),
			"message":  message("Remove <slug>"),
		}, "entry", "base_rev"),
		OutputSchema: mcpOutput[mcpProposalOut](),
		Annotations:  mcpProposes("Propose removing an entry", true),
	}, t.proposeEntryRemoval)

	addMCPTool(s, t, &mcp.Tool{
		Name:  "get_change",
		Title: "Read a proposal",
		Description: "Read a change's status, check results and diff: pending or checking while its checks run, " +
			"ready while it waits for a reviewer, blocked or failed with the checks' problems, applied once a " +
			"reviewer approved it, and rejected, withdrawn or stale when it closed unpublished.",
		InputSchema: mcpObject(map[string]*jsonschema.Schema{
			"id": mcpName("The change ID a proposal returned", mcpChangeIDPattern, 30),
		}, "id"),
		OutputSchema: mcpOutput[mcpChangeOut](),
		Annotations:  mcpReadOnly("Read a proposal"),
	}, t.getChange)
}

type mcpNewEntryIn struct {
	Type    string                     `json:"type"`
	Title   string                     `json:"title"`
	Slug    string                     `json:"slug,omitempty"`
	Summary string                     `json:"summary,omitempty"`
	Content map[string]json.RawMessage `json:"content,omitempty"`
	Tags    []string                   `json:"tags,omitempty"`
	Keys    map[string][]string        `json:"keys,omitempty"`
	Links   map[string][]string        `json:"links,omitempty"`
	Message string                     `json:"message,omitempty"`
}

type mcpUpdateIn struct {
	Entry   string                     `json:"entry"`
	BaseRev string                     `json:"base_rev"`
	Title   *string                    `json:"title,omitempty"`
	Summary *string                    `json:"summary,omitempty"`
	Content map[string]json.RawMessage `json:"content,omitempty"`
	Tags    []string                   `json:"tags,omitempty"`
	Keys    map[string][]string        `json:"keys,omitempty"`
	Links   map[string][]string        `json:"links,omitempty"`
	Message string                     `json:"message,omitempty"`
}

type mcpRemovalIn struct {
	Entry   string `json:"entry"`
	BaseRev string `json:"base_rev"`
	Message string `json:"message,omitempty"`
}

type mcpProposalOut struct {
	ChangeID   string             `json:"change_id" jsonschema:"The change's ID, for get_change"`
	Status     string             `json:"status"`
	Op         string             `json:"op" jsonschema:"add, set or remove"`
	EntryID    string             `json:"entry_id"`
	Slug       string             `json:"slug"`
	Message    string             `json:"message"`
	Assistance *domain.Assistance `json:"assistance" jsonschema:"The agent-assisted mark the server recorded"`
	Next       string             `json:"next" jsonschema:"What happens to it next"`
}

func (t *mcpTools) proposeNewEntry(ctx context.Context, in mcpNewEntryIn) (mcpProposalOut, error) {
	id, err := domain.NewEntryIDAt(t.now().UTC(), rand.Reader)
	if err != nil {
		return mcpProposalOut{}, err
	}
	entry := &domain.Entry{
		Kind: domain.KindEntry, SchemaVersion: domain.SchemaVersion, ID: id, Type: in.Type,
		Slug: in.Slug, Title: strings.TrimSpace(in.Title), Summary: strings.TrimSpace(in.Summary),
		Content: map[string]any{}, Tags: mcpTags(in.Tags), Keys: map[string][]string{}, Links: []domain.Link{},
		Status: domain.StatusPublished,
	}
	if entry.Slug == "" {
		if entry.Slug = domain.Slugify(entry.Title); entry.Slug == "" {
			return mcpProposalOut{}, mcpErrorf(domain.RuleSlug, "the title makes no slug: give a slug")
		}
	}
	for field, raw := range in.Content {
		value, err := mcpValue(field, raw)
		if err != nil {
			return mcpProposalOut{}, err
		}
		if value != nil {
			entry.Content[field] = value
		}
	}
	for name, values := range in.Keys {
		if len(values) > 0 {
			entry.Keys[name] = values
		}
	}
	if entry.Links, err = t.linkTargets(ctx, in.Links); err != nil {
		return mcpProposalOut{}, err
	}
	op := api.ChangeOpInput{Op: string(domain.OpAdd), EntryID: entry.ID, Entry: entry}
	change, err := t.propose(ctx, mcpMessage(in.Message, "Add "+entry.Slug), op)
	if err != nil {
		return mcpProposalOut{}, err
	}
	return mcpProposal(change, op, entry.Slug), nil
}

func (t *mcpTools) proposeEntryUpdate(ctx context.Context, in mcpUpdateIn) (mcpProposalOut, error) {
	published, err := t.publishedAt(ctx, in.Entry, in.BaseRev, false)
	if err != nil {
		return mcpProposalOut{}, err
	}
	before := stripOverlay(published)
	after := entryCopy(before)
	if after.Content == nil {
		after.Content = map[string]any{}
	}
	if after.Keys == nil {
		after.Keys = map[string][]string{}
	}
	if in.Title != nil {
		after.Title = strings.TrimSpace(*in.Title)
	}
	if in.Summary != nil {
		after.Summary = strings.TrimSpace(*in.Summary)
	}
	if in.Tags != nil {
		after.Tags = mcpTags(in.Tags)
	}
	for field, raw := range in.Content {
		value, err := mcpValue(field, raw)
		if err != nil {
			return mcpProposalOut{}, err
		}
		if value == nil {
			delete(after.Content, field)
		} else {
			after.Content[field] = value
		}
	}
	for name, values := range in.Keys {
		if len(values) == 0 {
			delete(after.Keys, name)
		} else {
			after.Keys[name] = values
		}
	}
	if len(in.Links) > 0 {
		replaced, err := t.linkTargets(ctx, in.Links)
		if err != nil {
			return mcpProposalOut{}, err
		}
		kept := make([]domain.Link, 0, len(after.Links)+len(replaced))
		for _, link := range after.Links {
			if _, ok := in.Links[link.Relation]; !ok {
				kept = append(kept, link)
			}
		}
		after.Links = append(kept, replaced...)
	}
	if mcpSameEntry(before, after) {
		return mcpProposalOut{}, mcpErrorf("input", "entry %s already has these values: there is nothing to propose", published.Slug)
	}
	op := api.ChangeOpInput{Op: string(domain.OpSet), EntryID: published.ID, BaseRev: published.Rev, Entry: after}
	change, err := t.propose(ctx, mcpMessage(in.Message, "Update "+published.Slug), op)
	if err != nil {
		return mcpProposalOut{}, err
	}
	return mcpProposal(change, op, published.Slug), nil
}

func (t *mcpTools) proposeEntryRemoval(ctx context.Context, in mcpRemovalIn) (mcpProposalOut, error) {
	published, err := t.publishedAt(ctx, in.Entry, in.BaseRev, true)
	if err != nil {
		return mcpProposalOut{}, err
	}
	op := api.ChangeOpInput{Op: string(domain.OpRemove), EntryID: published.ID, BaseRev: published.Rev}
	change, err := t.propose(ctx, mcpMessage(in.Message, "Remove "+published.Slug), op)
	if err != nil {
		return mcpProposalOut{}, err
	}
	return mcpProposal(change, op, published.Slug), nil
}

// publishedAt reads the entry a proposal changes and refuses it unless it
// is still at baseRev: the proposal was made from what the client read.
// For a removal it also refuses an entry other entries link to.
func (t *mcpTools) publishedAt(ctx context.Context, ref, baseRev string, removal bool) (*domain.Entry, error) {
	var query url.Values
	if removal {
		query = url.Values{"incoming": {"1"}}
	}
	var resp api.EntryResponse
	err := t.cl.Get(ctx, client.Path("entries", ref), query, &resp)
	if client.NotFound(err) {
		return nil, mcpErrorf(domain.RuleExists, "no published entry %s", ref)
	}
	if err != nil {
		return nil, err
	}
	e := &resp.Entry
	if e.Rev != baseRev {
		return nil, mcpErrorf(domain.RuleRev, "entry %s is at rev %s, not base_rev %s: it changed since it was "+
			"read, so nothing was proposed; read it again with get_entries", e.Slug, e.Rev, baseRev)
	}
	if removal && len(resp.Incoming) > 0 {
		var from []string
		for _, ref := range resp.Incoming {
			if !slices.Contains(from, ref.FromID) {
				from = append(from, ref.FromID)
			}
		}
		return nil, mcpErrorf(domain.RuleLink, "entries link to %s, so nothing was proposed: %s; propose removing "+
			"those links first", e.Slug, strings.Join(from, ", "))
	}
	return e, nil
}

// linkTargets turns relation -> targets into links, reading the ID of each
// target named by slug.
func (t *mcpTools) linkTargets(ctx context.Context, byRelation map[string][]string) ([]domain.Link, error) {
	relations := make([]string, 0, len(byRelation))
	for relation := range byRelation {
		relations = append(relations, relation)
	}
	slices.Sort(relations)
	links := []domain.Link{}
	reads := 0
	for _, relation := range relations {
		for _, target := range byRelation[relation] {
			id := strings.TrimSpace(target)
			if !domain.IsEntryID(id) {
				if !domain.IsSlug(id) {
					return nil, mcpErrorf(domain.RuleLink, "link target %q under %s is neither an entry ID nor a slug", target, relation)
				}
				if reads++; reads > mcpMaxSlugTargets {
					return nil, mcpErrorf(domain.RuleLimit, "name at most %d link targets by slug in one proposal; use entry IDs", mcpMaxSlugTargets)
				}
				e, err := t.entry(ctx, id)
				if client.NotFound(err) {
					return nil, mcpErrorf(domain.RuleLink, "no published entry %s to link to under %s", id, relation)
				}
				if err != nil {
					return nil, err
				}
				id = e.ID
			}
			links = append(links, domain.Link{Relation: relation, Target: id})
		}
	}
	return links, nil
}

// propose submits one op as an agent-assisted change. It asks the server
// first whether it still offers agent-assisted proposals, and checks that
// the change it made carries the mark: a server that dropped it would let
// a token decide the change, so knowledgebase mcp withdraws it.
func (t *mcpTools) propose(ctx context.Context, message string, op api.ChangeOpInput) (*domain.Change, error) {
	info, err := t.cl.Info(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(info.Capabilities, agentAssistance) {
		return nil, mcpErrorf("unavailable", "the server no longer offers %s, so it could not keep a proposal for "+
			"human review; nothing was proposed", agentAssistance)
	}
	id, err := domain.NewChangeIDAt(t.now().UTC(), rand.Reader)
	if err != nil {
		return nil, err
	}
	body := api.ChangeCreateRequest{ID: id, Message: message, Ops: []api.ChangeOpInput{op}, AgentAssisted: true}
	var created domain.Change
	err = t.cl.Post(ctx, "/changes", body, &created)
	if err != nil && isNetError(err) {
		// The answer was lost. The ID is knowledgebase mcp's, so sending it again
		// returns the change if the server made it.
		select {
		case <-time.After(submitRetryDelay):
			created = domain.Change{}
			err = t.cl.Post(ctx, "/changes", body, &created)
		case <-ctx.Done():
		}
	}
	if err != nil && (isNetError(err) || ctx.Err() != nil) {
		return nil, mcpErrorf("unavailable", "the server did not answer, so change %s may or may not exist: read "+
			"it with get_change before proposing again", id)
	}
	if err != nil {
		return nil, err
	}
	if created.ID == "" {
		created.ID = id
	}
	if created.Assistance == nil || created.Assistance.Source != "agent" {
		if werr := t.cl.Post(ctx, client.Path("changes", created.ID, "withdraw"), nil, nil); werr != nil {
			return nil, mcpErrorf("server", "the server made change %s without marking it agent-assisted, and "+
				"withdrawing it failed: the user should withdraw it with knowledgebase change withdraw %s", created.ID, created.ID)
		}
		return nil, mcpErrorf("server", "the server made change %s without marking it agent-assisted, so knowledgebase mcp "+
			"withdrew it; nothing was proposed", created.ID)
	}
	return &created, nil
}

func mcpProposal(c *domain.Change, op api.ChangeOpInput, slug string) mcpProposalOut {
	return mcpProposalOut{
		ChangeID: c.ID, Status: string(c.Status), Op: op.Op, EntryID: op.EntryID, Slug: slug,
		Message: c.Message, Assistance: c.Assistance, Next: mcpNext(c.Status),
	}
}

// mcpNext says what a proposal's status means for it.
func mcpNext(status domain.ChangeStatus) string {
	switch status {
	case domain.ChangePending, domain.ChangeChecking:
		return "Its checks are running: read it again with get_change. Once they pass, it waits for an approved " +
			"reviewer to approve or reject it in knowledgebase's web UI."
	case domain.ChangeReady:
		return "Its checks passed. It waits for an approved reviewer to approve or reject it in knowledgebase's web UI; " +
			"nothing is published until then."
	case domain.ChangeBlocked:
		return "A required check found problems, listed under checks, so it cannot be approved as it is: " +
			"propose a corrected change, and the user can withdraw this one."
	case domain.ChangeFailed:
		return "Its checks could not run; a person can run them again with knowledgebase change recheck."
	case domain.ChangeApproved, domain.ChangeApplied:
		return "A reviewer approved it, and it is published."
	case domain.ChangeRejected:
		return "A reviewer rejected it, and nothing was published; review_note may say why."
	case domain.ChangeWithdrawn:
		return "It was withdrawn, and nothing was published."
	case domain.ChangeStale:
		return "The entry changed before it was approved, so it cannot apply: read the entry again and propose again."
	}
	return "Read it again with get_change."
}

// mcpValue decodes one content value as an entry's content is decoded:
// numbers keep their digits. null is nil.
func mcpValue(field string, raw json.RawMessage) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, mcpErrorf("input", "content.%s is not a JSON value", field)
	}
	return v, nil
}

// mcpTags normalises tags as the server stores them, never null.
func mcpTags(tags []string) []string {
	out := domain.NormalizeTags(tags)
	if out == nil {
		out = []string{}
	}
	return out
}

func mcpMessage(message, def string) string {
	if message = strings.TrimSpace(message); message != "" {
		return message
	}
	return def
}

// mcpSameEntry reports whether an update would change nothing.
func mcpSameEntry(a, b *domain.Entry) bool {
	x, errX := json.Marshal(domain.NormalizeEntry(a, nil))
	y, errY := json.Marshal(domain.NormalizeEntry(b, nil))
	return errX == nil && errY == nil && bytes.Equal(x, y)
}

type mcpChangeIn struct {
	ID string `json:"id"`
}

type mcpChangeOp struct {
	Op      string `json:"op"`
	EntryID string `json:"entry_id"`
	Slug    string `json:"slug,omitempty"`
	BaseRev string `json:"base_rev,omitempty"`
}

type mcpCheckRun struct {
	Name         string           `json:"name"`
	Status       string           `json:"status"`
	Problems     []domain.Problem `json:"problems,omitempty"`
	MoreProblems int              `json:"more_problems,omitempty" jsonschema:"How many more problems the check found than are listed"`
	Error        string           `json:"error,omitempty"`
}

type mcpChangeOut struct {
	ID            string             `json:"id"`
	Status        string             `json:"status"`
	Message       string             `json:"message"`
	Author        string             `json:"author"`
	CreatedAt     string             `json:"created_at,omitempty"`
	UpdatedAt     string             `json:"updated_at,omitempty"`
	AppliedAt     string             `json:"applied_at,omitempty"`
	Assistance    *domain.Assistance `json:"assistance,omitempty"`
	Reviewer      string             `json:"reviewer,omitempty"`
	ReviewNote    string             `json:"review_note,omitempty"`
	Ops           []mcpChangeOp      `json:"ops"`
	Checks        []mcpCheckRun      `json:"checks,omitempty"`
	Diff          string             `json:"diff,omitempty" jsonschema:"The change as a text diff"`
	DiffTruncated bool               `json:"diff_truncated,omitempty" jsonschema:"Whether the diff was cut short"`
	Next          string             `json:"next" jsonschema:"What the status means"`
}

func (t *mcpTools) getChange(ctx context.Context, in mcpChangeIn) (mcpChangeOut, error) {
	var detail api.ChangeDetailResponse
	err := t.cl.Get(ctx, client.Path("changes", in.ID), nil, &detail)
	if client.NotFound(err) {
		return mcpChangeOut{}, mcpErrorf(domain.RuleExists, "no change %s that this token can read", in.ID)
	}
	if err != nil {
		return mcpChangeOut{}, err
	}
	c := &detail.Change
	out := mcpChangeOut{
		ID: c.ID, Status: string(c.Status), Message: c.Message, Author: c.Author.Name,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt, AppliedAt: c.AppliedAt, Assistance: c.Assistance,
		ReviewNote: c.ReviewNote, Ops: make([]mcpChangeOp, 0, len(c.Ops)), Next: mcpNext(c.Status),
	}
	if c.Reviewer != nil {
		out.Reviewer = c.Reviewer.Name
	}
	for _, op := range c.Ops {
		row := mcpChangeOp{Op: string(op.Op), EntryID: op.EntryID, BaseRev: op.BaseRev}
		if op.After != nil {
			row.Slug = op.After.Slug
		} else if op.Before != nil {
			row.Slug = op.Before.Slug
		}
		out.Ops = append(out.Ops, row)
	}
	for _, run := range c.Checks {
		// A check's raw output stays out: only its masked problems.
		row := mcpCheckRun{Name: run.Name, Status: string(run.Status), Error: run.Error, Problems: run.Problems}
		if len(row.Problems) > mcpMaxCheckProblems {
			row.MoreProblems = len(row.Problems) - mcpMaxCheckProblems
			row.Problems = row.Problems[:mcpMaxCheckProblems]
		}
		out.Checks = append(out.Checks, row)
	}
	out.Diff, out.DiffTruncated = mcpCut(detail.TextDiff, mcpMaxDiff)
	return out, nil
}

// mcpCut shortens s to at most n bytes on a character boundary.
func mcpCut(s string, n int) (string, bool) {
	if len(s) <= n {
		return s, false
	}
	cut := n
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}
