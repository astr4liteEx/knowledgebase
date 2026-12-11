package domain

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

// OpKind is one operation in a change.
type OpKind string

const (
	OpAdd    OpKind = "add"
	OpSet    OpKind = "set"
	OpRemove OpKind = "remove"
)

// Valid reports whether k is add, set or remove.
func (k OpKind) Valid() bool {
	return k == OpAdd || k == OpSet || k == OpRemove
}

// ChangeStatus is one state of the review pipeline.
type ChangeStatus string

const (
	// ChangeStaged is a local change that has not been applied. Checks may
	// have passed, but nothing is published until change apply.
	ChangeStaged  ChangeStatus = "staged"
	ChangeFailed  ChangeStatus = "failed"
	ChangeStale   ChangeStatus = "stale"
	ChangeApplied ChangeStatus = "applied"
	// ChangeRejected and ChangeWithdrawn are history-only states from the
	// old peer-review workflow. The solo workflow never writes them.
	ChangeRejected  ChangeStatus = "rejected"
	ChangeWithdrawn ChangeStatus = "withdrawn"

	// Legacy statuses are read-only: old databases may still hold them.
	// Current maps them to the active vocabulary for display and filters.
	ChangePending  ChangeStatus = "pending"
	ChangeChecking ChangeStatus = "checking"
	ChangeReady    ChangeStatus = "ready"
	ChangeBlocked  ChangeStatus = "blocked"
	ChangeApproved ChangeStatus = "approved"
	// ChangeUnknown was a client-only cache mark; the solo core never writes
	// or accepts it as active.
	ChangeUnknown ChangeStatus = "unknown"
)

// Valid reports whether s is a documented change status, including the
// history-only and legacy states.
func (s ChangeStatus) Valid() bool {
	switch s {
	case ChangeStaged, ChangeFailed, ChangeStale, ChangeApplied,
		ChangeRejected, ChangeWithdrawn, ChangePending, ChangeChecking,
		ChangeReady, ChangeBlocked, ChangeApproved, ChangeUnknown:
		return true
	default:
		return false
	}
}

// Active reports whether s belongs to the solo workflow.
func (s ChangeStatus) Active() bool {
	switch s {
	case ChangeStaged, ChangeFailed, ChangeStale, ChangeApplied:
		return true
	default:
		return false
	}
}

// Current maps a legacy peer-review status to the solo vocabulary without
// rewriting the stored record. Old final decisions read as applied, rejected
// or withdrawn; an old queue entry that was never applied reads as withdrawn
// history rather than becoming an active staged change.
func (s ChangeStatus) Current() ChangeStatus {
	switch s {
	case ChangeApproved:
		return ChangeApplied
	case ChangePending, ChangeChecking, ChangeReady, ChangeBlocked, ChangeUnknown:
		return ChangeWithdrawn
	default:
		return s
	}
}

// Open reports whether a change is still open for a local check or apply.
func (s ChangeStatus) Open() bool {
	switch s.Current() {
	case ChangeStaged, ChangeFailed:
		return true
	default:
		return false
	}
}

// StatusOrStaged treats an omitted status as staged, which is what a local
// submission means before it is stored.
func (s ChangeStatus) StatusOrStaged() ChangeStatus {
	if s == "" {
		return ChangeStaged
	}
	return s
}

// CheckStatus is one check run's state.
type CheckStatus string

const (
	CheckPending           CheckStatus = "pending"
	CheckQueued            CheckStatus = "queued"
	CheckRunning           CheckStatus = "running"
	CheckPassed            CheckStatus = "passed"
	CheckWarned            CheckStatus = "warned"
	CheckFailed            CheckStatus = "failed"
	CheckSkipped           CheckStatus = "skipped"
	CheckInterrupted       CheckStatus = "interrupted"
	CheckQueuedAfterForce  CheckStatus = "queued-after-force"
	CheckPassedAfterForce  CheckStatus = "passed-after-force"
	CheckWarnedAfterForce  CheckStatus = "warned-after-force"
	CheckFailedAfterForce  CheckStatus = "failed-after-force"
	CheckSkippedAfterForce CheckStatus = "skipped-after-force"
)

// Valid reports whether s is a documented check status.
func (s CheckStatus) Valid() bool {
	switch s {
	case CheckPending, CheckQueued, CheckRunning, CheckPassed, CheckWarned,
		CheckFailed, CheckSkipped, CheckInterrupted, CheckQueuedAfterForce,
		CheckPassedAfterForce, CheckWarnedAfterForce, CheckFailedAfterForce,
		CheckSkippedAfterForce:
		return true
	default:
		return false
	}
}

// Author is the principal that authored or reviewed a change. CredentialID
// identifies a personal token when one acted for an account.
type Author struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	CredentialID string `json:"credential_id,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var authorKeys = []string{"id", "name", "credential_id"}

func (a Author) MarshalJSON() ([]byte, error) {
	type alias Author
	return marshalRecord(alias(a), a.Extra)
}

func (a *Author) UnmarshalJSON(data []byte) error {
	type alias Author
	var out alias
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	extra, err := extraFrom(data, authorKeys)
	if err != nil {
		return err
	}
	out.Extra = extra
	*a = Author(out)
	return nil
}

// CheckRun is one execution of one configured check against one change.
type CheckRun struct {
	Name       string      `json:"name"`
	Stage      int         `json:"stage"`
	Status     CheckStatus `json:"status"`
	ExitCode   *int        `json:"exit_code,omitempty"`
	Problems   []Problem   `json:"problems,omitempty"`
	Stdout     string      `json:"stdout,omitempty"`
	Stderr     string      `json:"stderr,omitempty"`
	StartedAt  string      `json:"started_at,omitempty"`
	FinishedAt string      `json:"finished_at,omitempty"`
	Error      string      `json:"error,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var checkRunKeys = []string{
	"name", "stage", "status", "exit_code", "problems", "stdout", "stderr",
	"started_at", "finished_at", "error",
}

func (c CheckRun) MarshalJSON() ([]byte, error) {
	type alias CheckRun
	return marshalRecord(alias(c), c.Extra)
}

func (c *CheckRun) UnmarshalJSON(data []byte) error {
	type alias CheckRun
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, checkRunKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*c = CheckRun(a)
	return nil
}

// Op is one add, set or remove inside a change. before and after are complete
// entry snapshots.
type Op struct {
	Op      OpKind `json:"op"`
	EntryID string `json:"entry_id"`
	BaseRev string `json:"base_rev,omitempty"`
	Before  *Entry `json:"before,omitempty"`
	After   *Entry `json:"after,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var opKeys = []string{"op", "entry_id", "base_rev", "before", "after"}

func (o Op) MarshalJSON() ([]byte, error) {
	type alias Op
	return marshalRecord(alias(o), o.Extra)
}

func (o *Op) UnmarshalJSON(data []byte) error {
	type alias Op
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, opKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*o = Op(a)
	return nil
}

// Assistance records provenance without storing prompts or model output.
// A declared agent proposal has only Source and PrincipalID. Provider
// provenance is retained for reading changes written before the drafting
// action was removed; nothing creates it now.
type Assistance struct {
	Source      string `json:"source"`
	PrincipalID string `json:"principal_id"`
	Provider    string `json:"provider,omitempty"`
	Model       string `json:"model,omitempty"`
	GeneratedAt string `json:"generated_at,omitempty"`
}

// Change is one atomic staged or applied change. The forced and reviewer
// members are kept so old peer-review records stay readable; the solo
// workflow never sets them.
type Change struct {
	Kind          string       `json:"kind"`
	SchemaVersion int          `json:"schema_version"`
	ID            string       `json:"id"`
	Author        Author       `json:"author"`
	Message       string       `json:"message"`
	Status        ChangeStatus `json:"status"`
	Ops           []Op         `json:"ops"`
	Checks        []CheckRun   `json:"checks,omitempty"`
	Assistance    *Assistance  `json:"assistance,omitempty"`

	// Legacy peer-review members; read-only in the solo core.
	Forced      bool    `json:"forced,omitempty"`
	ForceReason string  `json:"force_reason,omitempty"`
	Reviewer    *Author `json:"reviewer,omitempty"`
	ReviewNote  string  `json:"review_note,omitempty"`

	CreatedAt string `json:"created_at,omitempty"`
	UpdatedAt string `json:"updated_at,omitempty"`
	AppliedAt string `json:"applied_at,omitempty"`
	Sequence  int64  `json:"sequence,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

var changeKeys = []string{
	"kind", "schema_version", "id", "author", "message", "status", "ops",
	"checks", "assistance", "forced", "force_reason", "reviewer", "review_note",
	"created_at", "updated_at", "applied_at", "sequence",
}

func (c Change) MarshalJSON() ([]byte, error) {
	if c.Ops == nil {
		c.Ops = []Op{}
	}
	type alias Change
	return marshalRecord(alias(c), c.Extra)
}

func (c *Change) UnmarshalJSON(data []byte) error {
	type alias Change
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, changeKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*c = Change(a)
	return nil
}

// ValidateChange checks a change's shape, op ordering, base revisions and the
// entries it would publish. It does not run policy checks; that is step 06.
func ValidateChange(c *Change, w World) Problems {
	var p Problems
	if c == nil {
		p.Add(RuleInput, "change is null")
		return p
	}
	if c.Kind != KindChange {
		p.AddAt(RuleSchema, "", "", "change kind must be %q, got %q", KindChange, c.Kind)
	}
	if c.SchemaVersion != SchemaVersion {
		p.AddAt(RuleSchema, "", "", "change schema_version must be %d, got %d", SchemaVersion, c.SchemaVersion)
	}
	if !IsChangeID(c.ID) {
		p.AddAt(RuleInput, "", "", "change id %q does not match chg_<ulid>", c.ID)
	}
	validateAuthor(c.Author, "author", &p)
	if c.Message == "" {
		p.AddAt(RuleInput, "", "message", "change message is required")
	} else if utf8.RuneCountInString(c.Message) > MaxChangeMessageChar {
		p.AddAt(RuleLimit, "", "message", "change message is longer than %d characters", MaxChangeMessageChar)
	}
	status := c.Status.StatusOrStaged()
	if !status.Valid() {
		p.AddAt(RuleInput, "", "status", "change status %q is not a review state", c.Status)
	}
	if c.Assistance != nil {
		a := c.Assistance
		if a.PrincipalID != c.Author.ID || (a.Source != "agent" && a.Source != "provider") {
			p.AddAt(RuleInput, "", "assistance", "assistance must identify its author and source")
		}
		if a.Source == "provider" && (a.Provider == "" || a.Model == "" || ValidateTimestamp(a.GeneratedAt) != nil) {
			p.AddAt(RuleInput, "", "assistance", "generated assistance needs provider, model and generation time")
		}
		if a.Source == "agent" && (a.Provider != "" || a.Model != "" || a.GeneratedAt != "") {
			p.AddAt(RuleInput, "", "assistance", "agent-declared assistance cannot claim provider provenance")
		}
	}
	if c.Reviewer != nil {
		validateAuthor(*c.Reviewer, "reviewer", &p)
	}
	for _, field := range []struct{ name, value string }{
		{"created_at", c.CreatedAt}, {"updated_at", c.UpdatedAt}, {"applied_at", c.AppliedAt},
	} {
		if field.value != "" {
			if err := ValidateTimestamp(field.value); err != nil {
				p.AddAt(RuleSchema, "", field.name, "%v", err)
			}
		}
	}
	if len(c.Ops) == 0 {
		p.AddAt(RuleInput, "", "ops", "change has no ops")
	}
	if len(c.Ops) > MaxChangeOps {
		p.AddAt(RuleLimit, "", "ops", "change has %d ops; the limit is %d", len(c.Ops), MaxChangeOps)
	}
	if size, err := ChangeBodySize(c); err == nil && size > MaxChangeBytes {
		p.AddAt(RuleLimit, "", "ops", "change body is larger than %d bytes", MaxChangeBytes)
	}

	for i := range c.Checks {
		validateCheckRun(&c.Checks[i], &p)
	}

	base := w
	if base == nil {
		base = NewMapWorld()
	}
	final := make(map[string]*Entry)
	removed := make(map[string]bool)
	seen := make(map[string]OpKind)

	for i := range c.Ops {
		op := &c.Ops[i]
		if !op.Op.Valid() {
			p.AddAt(RuleInput, "", "", "op %d has unknown kind %q", i+1, op.Op)
			continue
		}
		if !IsEntryID(op.EntryID) {
			p.AddAt(RuleInput, "", "", "op %d entry_id %q is not an entry id", i+1, op.EntryID)
		}
		if op.Before != nil && op.Before.ID != op.EntryID {
			p.AddAt(RuleInput, "", "", "op %d before snapshot has id %q, want %q", i+1, op.Before.ID, op.EntryID)
		}
		if op.After != nil && op.After.ID != op.EntryID {
			p.AddAt(RuleInput, "", "", "op %d after snapshot has id %q, want %q", i+1, op.After.ID, op.EntryID)
		}
		if op.After != nil && op.After.Status == StatusDeleted && op.Op != OpRemove {
			p.AddAt(RuleInput, "", "", "op %d uses status deleted; a remove op is the only way to delete an entry", i+1)
		}
		for _, snapshot := range []*Entry{op.Before, op.After} {
			if snapshot != nil && snapshot.Status == StatusPending {
				p.AddAt(RuleSchema, "", "status", "op %d submits status pending; a change carries published entries only", i+1)
			}
		}

		previous := seen[op.EntryID]
		switch op.Op {
		case OpAdd:
			if previous != "" {
				p.AddAt(RuleInput, "", "", "op %d adds %s again", i+1, op.EntryID)
				continue
			}
			if op.BaseRev != "" {
				p.AddAt(RuleInput, "", "", "op %d add has a base_rev", i+1)
			}
			if op.Before != nil {
				p.AddAt(RuleInput, "", "", "op %d add has a before snapshot", i+1)
			}
			if op.After == nil {
				p.AddAt(RuleInput, "", "", "op %d add has no after snapshot", i+1)
				continue
			}
			if existing, ok := base.Entry(op.EntryID); ok && existing.Status != StatusDeleted {
				p.AddAt(RuleExists, "", "", "op %d adds %s, which already exists", i+1, op.EntryID)
			}
			seen[op.EntryID] = OpAdd
			final[op.EntryID] = op.After

		case OpSet:
			if op.Before == nil || op.After == nil {
				p.AddAt(RuleInput, "", "", "op %d set needs before and after snapshots", i+1)
				continue
			}
			if op.Before.Type != op.After.Type {
				p.AddAt(RuleSchema, "", "type", "op %d changes entry type from %q to %q", i+1, op.Before.Type, op.After.Type)
			}
			if op.Before.Slug != op.After.Slug {
				p.AddAt(RuleSlug, "", "slug", "op %d changes slug from %q to %q", i+1, op.Before.Slug, op.After.Slug)
			}
			if op.Before.CreatedAt != "" && op.After.CreatedAt != "" && op.Before.CreatedAt != op.After.CreatedAt {
				p.AddAt(RuleSchema, "", "created_at", "op %d changes created_at", i+1)
			}
			switch previous {
			case "":
				if op.BaseRev == "" {
					p.AddAt(RuleRev, "", "base_rev", "op %d set has no base_rev", i+1)
				}
				cur, ok := base.Entry(op.EntryID)
				if !ok || cur.Status == StatusDeleted {
					p.AddAt(RuleExists, "", "", "op %d sets %s, which does not exist", i+1, op.EntryID)
					break
				}
				if op.BaseRev != "" && cur.Rev != op.BaseRev {
					p.AddAt(RuleRev, "", "base_rev", "op %d base_rev %q does not match the published entry %q", i+1, op.BaseRev, cur.Rev)
				}
				if op.BaseRev != "" {
					want, err := ComputeRev(op.Before)
					if err != nil || want != op.BaseRev {
						p.AddAt(RuleRev, "", "before", "op %d before snapshot does not match base_rev", i+1)
					}
				}
				seen[op.EntryID] = OpSet
				final[op.EntryID] = op.After
			case OpAdd:
				prev := final[op.EntryID]
				if !sameEntry(prev, op.Before) {
					p.AddAt(RuleInput, "", "", "op %d set after add does not continue the added entry", i+1)
				}
				if op.BaseRev != "" {
					want, err := ComputeRev(prev)
					if err != nil || want != op.BaseRev {
						p.AddAt(RuleRev, "", "base_rev", "op %d base_rev does not match the added entry", i+1)
					}
				}
				seen[op.EntryID] = OpSet
				final[op.EntryID] = op.After
			case OpSet:
				p.AddAt(RuleInput, "", "", "op %d sets %s more than once", i+1, op.EntryID)
			case OpRemove:
				p.AddAt(RuleInput, "", "", "op %d sets %s after removing it", i+1, op.EntryID)
			}

		case OpRemove:
			if previous != "" {
				p.AddAt(RuleInput, "", "", "op %d removes %s after another op", i+1, op.EntryID)
				continue
			}
			if op.After != nil {
				p.AddAt(RuleInput, "", "", "op %d remove has an after snapshot", i+1)
			}
			if op.Before == nil {
				p.AddAt(RuleInput, "", "", "op %d remove has no before snapshot", i+1)
				continue
			}
			if op.BaseRev == "" {
				p.AddAt(RuleRev, "", "base_rev", "op %d remove has no base_rev", i+1)
			}
			cur, ok := base.Entry(op.EntryID)
			if !ok || cur.Status == StatusDeleted {
				p.AddAt(RuleExists, "", "", "op %d removes %s, which does not exist", i+1, op.EntryID)
			} else {
				if op.BaseRev != "" && cur.Rev != op.BaseRev {
					p.AddAt(RuleRev, "", "base_rev", "op %d base_rev %q does not match the published entry %q", i+1, op.BaseRev, cur.Rev)
				}
				if op.BaseRev != "" {
					want, err := ComputeRev(op.Before)
					if err != nil || want != op.BaseRev {
						p.AddAt(RuleRev, "", "before", "op %d before snapshot does not match base_rev", i+1)
					}
				}
			}
			seen[op.EntryID] = OpRemove
			removed[op.EntryID] = true
			delete(final, op.EntryID)
		}
	}

	overlay := &overlayWorld{base: base, entries: final, removed: removed}
	finalIDs := make([]string, 0, len(final))
	for id := range final {
		finalIDs = append(finalIDs, id)
	}
	sort.Strings(finalIDs)
	for _, id := range finalIDs {
		p.AddProblem(ValidateEntry(final[id], overlay)...)
	}
	for _, name := range sortedKeys(removed) {
		refs := overlay.IncomingLinks(name)
		if len(refs) == 0 {
			continue
		}
		from := make([]string, 0, len(refs))
		for _, ref := range refs {
			from = append(from, ref.FromID+"/"+ref.Relation)
		}
		sort.Strings(from)
		p.AddAt(RuleLink, name, "", "cannot remove %s while links point at it: %s", name, strings.Join(from, ", "))
	}
	return p
}

func validateAuthor(a Author, what string, p *Problems) {
	if strings.TrimSpace(a.ID) == "" {
		p.AddAt(RuleInput, "", what, "%s id is required", what)
	}
	if strings.TrimSpace(a.Name) == "" {
		p.AddAt(RuleInput, "", what, "%s name is required", what)
	}
	if utf8.RuneCountInString(a.Name) > MaxTitleChars {
		p.AddAt(RuleLimit, "", what, "%s name is longer than %d characters", what, MaxTitleChars)
	}
}

func validateCheckRun(run *CheckRun, p *Problems) {
	if run.Name == "" {
		p.AddAt(RuleInput, "", "checks", "check run has no name")
	} else if !IsSlug(run.Name) {
		p.AddAt(RuleInput, "", "checks", "check name %q must be a lower-case slug", run.Name)
	}
	if run.Stage < 0 {
		p.AddAt(RuleInput, "", "checks", "check %q has negative stage", run.Name)
	}
	if !run.Status.Valid() {
		p.AddAt(RuleInput, "", "checks", "check %q has unknown status %q", run.Name, run.Status)
	}
	if len(run.Stdout) > MaxCheckOutputBytes {
		p.AddAt(RuleLimit, "", "checks", "check %q stdout is larger than %d bytes", run.Name, MaxCheckOutputBytes)
	}
	if len(run.Stderr) > MaxCheckOutputBytes {
		p.AddAt(RuleLimit, "", "checks", "check %q stderr is larger than %d bytes", run.Name, MaxCheckOutputBytes)
	}
	if len(run.Problems) > MaxCheckProblems {
		p.AddAt(RuleLimit, "", "checks", "check %q has more than %d problems", run.Name, MaxCheckProblems)
	}
	for _, prob := range run.Problems {
		p.AddProblem(ValidateProblem(prob)...)
	}
	for _, field := range []struct{ name, value string }{
		{"started_at", run.StartedAt}, {"finished_at", run.FinishedAt},
	} {
		if field.value != "" {
			if err := ValidateTimestamp(field.value); err != nil {
				p.AddAt(RuleSchema, "", "checks", "check %q %s: %v", run.Name, field.name, err)
			}
		}
	}
}

func sameEntry(a, b *Entry) bool {
	if a == nil || b == nil {
		return a == b
	}
	ab, err1 := a.CanonicalBytes()
	bb, err2 := b.CanonicalBytes()
	return err1 == nil && err2 == nil && bytes.Equal(ab, bb)
}

// ChangeBodySize sums the encoded ops and message. Check logs are appended
// after submission and are not part of the 16 MiB request cap.
func ChangeBodySize(c *Change) (int, error) {
	if c == nil {
		return 0, nil
	}
	total := len(c.Message)
	for i := range c.Ops {
		data, err := c.Ops[i].MarshalJSON()
		if err != nil {
			return 0, err
		}
		total += len(data)
	}
	return total, nil
}

// NormalizeOps collapses an add followed by one or more sets into one add
// whose after snapshot is the final entry, as .design/07-review-pipeline.md
// specifies. It preserves the order of all other ops.
func NormalizeOps(ops []Op) []Op {
	out := make([]Op, 0, len(ops))
	added := make(map[string]int)
	for _, op := range ops {
		if op.Op == OpAdd {
			out = append(out, op)
			added[op.EntryID] = len(out) - 1
			continue
		}
		if op.Op == OpSet {
			if index, ok := added[op.EntryID]; ok {
				out[index].After = op.After
				continue
			}
		}
		out = append(out, op)
	}
	return out
}

// overlayWorld is the published state after a change's ops are applied on top
// of the base world. It is used only while validating that change.
type overlayWorld struct {
	base    World
	entries map[string]*Entry
	removed map[string]bool
}

func (o *overlayWorld) Type(name string) (*Type, bool) {
	if o == nil || o.base == nil {
		return nil, false
	}
	return o.base.Type(name)
}

func (o *overlayWorld) Key(name string) (*KeyDef, bool) {
	if o == nil || o.base == nil {
		return nil, false
	}
	return o.base.Key(name)
}

func (o *overlayWorld) Entry(id string) (*Entry, bool) {
	if o == nil {
		return nil, false
	}
	if entry, ok := o.entries[id]; ok {
		return entry, entry != nil
	}
	if o.removed[id] {
		return nil, false
	}
	if o.base == nil {
		return nil, false
	}
	return o.base.Entry(id)
}

func (o *overlayWorld) EntryBySlug(slug string) (*Entry, bool) {
	if o == nil {
		return nil, false
	}
	var match *Entry
	ids := make([]string, 0, len(o.entries))
	for id, entry := range o.entries {
		if entry != nil && entry.Slug == slug {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		sort.Strings(ids)
		match = o.entries[ids[0]]
	}
	// A changed entry must not hide the published owner of its slug: without
	// this, a change that adds a duplicate slug validates against itself and
	// reaches the unique constraint at apply time.
	if o.base != nil {
		if base, ok := o.base.EntryBySlug(slug); ok {
			if match == nil || match.ID != base.ID {
				return base, true
			}
		}
	}
	return match, match != nil
}

func (o *overlayWorld) IncomingLinks(targetID string) []LinkRef {
	if o == nil {
		return nil
	}
	var refs []LinkRef
	if o.base != nil {
		for _, ref := range o.base.IncomingLinks(targetID) {
			if _, touched := o.entries[ref.FromID]; touched {
				continue
			}
			if o.removed[ref.FromID] {
				continue
			}
			refs = append(refs, ref)
		}
	}
	for id, entry := range o.entries {
		if entry == nil {
			continue
		}
		for _, link := range entry.Links {
			if link.Target == targetID {
				refs = append(refs, LinkRef{FromID: id, Relation: link.Relation, Target: targetID})
			}
		}
	}
	sort.Slice(refs, func(i, j int) bool {
		if refs[i].FromID != refs[j].FromID {
			return refs[i].FromID < refs[j].FromID
		}
		if refs[i].Relation != refs[j].Relation {
			return refs[i].Relation < refs[j].Relation
		}
		return refs[i].Target < refs[j].Target
	})
	return refs
}

// String helps test failures and logs while keeping the full record in JSON.
func (c Change) String() string {
	return fmt.Sprintf("%s %s %s (%d ops)", c.Kind, c.ID, c.Status, len(c.Ops))
}
