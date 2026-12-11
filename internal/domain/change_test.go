package domain

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func author() Author { return Author{ID: "tok_laptop", Name: "laptop"} }

func baseChange(ops ...Op) *Change {
	return &Change{
		Kind: KindChange, SchemaVersion: SchemaVersion,
		ID: fixtureChangeID, Author: author(),
		Message: "Fix the remediation wording", Status: ChangeStaged,
		Ops: ops, CreatedAt: fixtureTime, UpdatedAt: fixtureTime,
	}
}

func addOp(e *Entry) Op {
	return Op{Op: OpAdd, EntryID: e.ID, After: e}
}

func setOp(before, after *Entry) Op {
	return Op{Op: OpSet, EntryID: before.ID, BaseRev: before.Rev, Before: before, After: after}
}

func removeOp(before *Entry) Op {
	return Op{Op: OpRemove, EntryID: before.ID, BaseRev: before.Rev, Before: before}
}

func newEntry() *Entry {
	e := cloneEntry(fixtureEntry())
	e.ID = fixtureNewID
	e.Slug = "new-finding"
	e.Title = "New finding"
	e.Rev = ""
	e.CreatedAt = ""
	e.UpdatedAt = ""
	e.Status = ""
	return e
}

func changedEntry() *Entry {
	e := cloneEntry(fixtureEntry())
	e.Title = "Reflected cross-site scripting, revised"
	return e
}

func TestValidChanges(t *testing.T) {
	w := fixtureWorld()
	tests := []struct {
		name  string
		build func() *Change
	}{
		{"add", func() *Change { return baseChange(addOp(newEntry())) }},
		{"set", func() *Change { return baseChange(setOp(fixtureEntry(), changedEntry())) }},
		{"remove", func() *Change { return baseChange(removeOp(fixtureEntry())) }},
		{"applied", func() *Change {
			c := baseChange(setOp(fixtureEntry(), changedEntry()))
			c.Status = ChangeApplied
			return c
		}},
		{"add then set", func() *Change {
			e := newEntry()
			final := cloneEntry(e)
			final.Title = "New finding, revised"
			return baseChange(addOp(e), Op{Op: OpSet, EntryID: e.ID, Before: e, After: final})
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			mustNoErrors(t, ValidateChange(test.build(), w))
		})
	}
}

func TestChangeValidationRules(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*Change, *MapWorld)
		rule   string
	}{
		{
			name: "stale base revision",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops[0].BaseRev = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
			},
			rule: RuleRev,
		},
		{
			name: "missing base revision",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops[0].BaseRev = ""
			},
			rule: RuleRev,
		},
		{
			name: "before snapshot does not match base",
			mutate: func(c *Change, _ *MapWorld) {
				before := cloneEntry(c.Ops[0].Before)
				before.Title = "tampered"
				c.Ops[0].Before = before
			},
			rule: RuleRev,
		},
		{
			name: "set changes the slug",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops[0].After.Slug = "another-slug"
			},
			rule: RuleSlug,
		},
		{
			name: "set changes the type",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops[0].After.Type = "note"
			},
			rule: RuleSchema,
		},
		{
			name: "add with a before snapshot",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops[0].Before = newEntry()
			},
			rule: RuleInput,
		},
		{
			name: "add with a published slug",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops[0].After.Slug = fixtureEntry().Slug
			},
			rule: RuleSlug,
		},
		{
			name: "add of an existing entry",
			mutate: func(c *Change, _ *MapWorld) {
				e := cloneEntry(fixtureEntry())
				c.Ops[0].EntryID = e.ID
				c.Ops[0].After = e
			},
			rule: RuleExists,
		},
		{
			name: "remove of a missing entry",
			mutate: func(c *Change, _ *MapWorld) {
				e := newEntry()
				e.Rev = "sha256:0000000000000000000000000000000000000000000000000000000000000000"
				c.Ops[0] = removeOp(e)
			},
			rule: RuleExists,
		},
		{
			name: "remove with an after snapshot",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops[0].After = fixtureEntry()
			},
			rule: RuleInput,
		},
		{
			name: "duplicate set",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops = append(c.Ops, c.Ops[0])
			},
			rule: RuleInput,
		},
		{
			name: "add then remove",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops = append(c.Ops, Op{Op: OpRemove, EntryID: fixtureNewID, BaseRev: "x", Before: newEntry()})
			},
			rule: RuleInput,
		},
		{
			name: "unknown op kind",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops[0].Op = "patch"
			},
			rule: RuleInput,
		},
		{
			name: "no ops",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops = nil
			},
			rule: RuleInput,
		},
		{
			name: "message over the limit",
			mutate: func(c *Change, _ *MapWorld) {
				c.Message = strings.Repeat("m", MaxChangeMessageChar+1)
			},
			rule: RuleLimit,
		},
		{
			name: "too many ops",
			mutate: func(c *Change, _ *MapWorld) {
				c.Ops = make([]Op, MaxChangeOps+1)
			},
			rule: RuleLimit,
		},
		{
			name: "missing author",
			mutate: func(c *Change, _ *MapWorld) {
				c.Author = Author{}
			},
			rule: RuleInput,
		},
		{
			name: "bad check status",
			mutate: func(c *Change, _ *MapWorld) {
				c.Checks = []CheckRun{{Name: "spell", Stage: 1, Status: "maybe"}}
			},
			rule: RuleInput,
		},
		{
			name: "bad change id",
			mutate: func(c *Change, _ *MapWorld) {
				c.ID = "chg_nope"
			},
			rule: RuleInput,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			c := baseChange(setOp(fixtureEntry(), changedEntry()))
			if test.name == "add with a before snapshot" || test.name == "add of an existing entry" || test.name == "add with a published slug" {
				c = baseChange(addOp(newEntry()))
			}
			if test.name == "remove with an after snapshot" || test.name == "remove of a missing entry" {
				c = baseChange(removeOp(fixtureEntry()))
			}
			if test.name == "add then remove" {
				c = baseChange(addOp(newEntry()))
			}
			if test.name == "too many ops" {
				c = baseChange()
			}
			w := fixtureWorld()
			test.mutate(c, w)
			p := ValidateChange(c, w)
			if !hasRule(p, test.rule) {
				t.Fatalf("problems = %#v, want rule %q", p, test.rule)
			}
		})
	}
}

func TestRemoveReferencedEntryRefused(t *testing.T) {
	w := fixtureWorld()
	other := cloneEntry(fixtureOtherEntry())
	other.Links = []Link{{Relation: "related", Target: fixtureEntryID}}
	other.Rev, _ = ComputeRev(other)
	w.AddEntry(other)
	p := ValidateChange(baseChange(removeOp(fixtureEntry())), w)
	if !hasRule(p, RuleLink) {
		t.Fatalf("referenced removal accepted: %#v", p)
	}
}

func TestRemovalWithLinkClearedInChange(t *testing.T) {
	w := fixtureWorld()
	other := cloneEntry(fixtureOtherEntry())
	other.Links = []Link{{Relation: "related", Target: fixtureEntryID}}
	other.Rev, _ = ComputeRev(other)
	w.AddEntry(other)
	otherAfter := cloneEntry(other)
	otherAfter.Links = nil
	c := baseChange(setOp(other, otherAfter), removeOp(fixtureEntry()))
	mustNoErrors(t, ValidateChange(c, w))
}

func TestAddCannotMarkDeleted(t *testing.T) {
	e := newEntry()
	e.Status = StatusDeleted
	p := ValidateChange(baseChange(addOp(e)), fixtureWorld())
	if !hasRule(p, RuleInput) {
		t.Fatalf("deleted add accepted: %#v", p)
	}
}

func TestValidateProblemShape(t *testing.T) {
	if p := ValidateProblem(NewProblem(RuleSchema, "bad field")); p.HasErrors() {
		t.Fatalf("valid problem rejected: %#v", p)
	}
	bad := Problem{Kind: "issue", Path: "", Rule: "", Level: "fatal", Message: ""}
	p := ValidateProblem(bad)
	if !hasRule(p, RuleInput) {
		t.Fatalf("bad problem = %#v, want rule %q", p, RuleInput)
	}
}

func TestJSONDefaultFormat(t *testing.T) {
	typ := fixtureType()
	typ.DefaultFormat = "json"
	mustNoErrors(t, ValidateType(typ, fixtureWorld()))
}

func TestNormalizeOps(t *testing.T) {
	e := newEntry()
	final := cloneEntry(e)
	final.Title = "Final"
	ops := NormalizeOps([]Op{addOp(e), {Op: OpSet, EntryID: e.ID, Before: e, After: final}})
	if len(ops) != 1 || ops[0].Op != OpAdd || ops[0].After != final {
		t.Fatalf("NormalizeOps = %#v", ops)
	}
	// A set on a different entry is not collapsed, and an unrelated op
	// between an add and its set does not lose the set.
	ops = NormalizeOps([]Op{addOp(e), setOp(fixtureEntry(), changedEntry()), {Op: OpSet, EntryID: e.ID, Before: e, After: final}})
	if len(ops) != 2 || ops[0].After != final {
		t.Fatalf("NormalizeOps = %#v", ops)
	}
}

func TestEmptyArraysEncodeAsArrays(t *testing.T) {
	c := baseChange()
	c.Ops = nil
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"ops":[]`)) {
		t.Fatalf("change ops encoded as null: %s", data)
	}
	typ := fixtureType()
	typ.Fields = nil
	data, err = json.Marshal(typ)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"fields":[]`)) {
		t.Fatalf("type fields encoded as null: %s", data)
	}
	ci := CheckInput{
		Kind: KindCheckInput, SchemaVersion: SchemaVersion,
		Change: CheckInputChange{ID: fixtureChangeID, Message: "m", Author: "a"},
	}
	data, err = json.Marshal(ci)
	if err != nil {
		t.Fatal(err)
	}
	for _, member := range []string{`"types":[]`, `"entries":[]`, `"removed":[]`} {
		if !bytes.Contains(data, []byte(member)) {
			t.Fatalf("check input %s encoded wrong: %s", member, data)
		}
	}
	e := fixtureEntry()
	e.Keys["nessus.plugin_id"] = []string{}
	data, err = json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"nessus.plugin_id":[]`)) {
		t.Fatalf("empty key value encoded as null: %s", data)
	}
}

func TestChangeRoundTrip(t *testing.T) {
	c := baseChange(setOp(fixtureEntry(), changedEntry()))
	c.Checks = []CheckRun{{
		Name: "spell", Stage: 1, Status: CheckWarned,
		Problems: []Problem{NewWarning("spell/SpellCheck", "spelling: xss").WithEntry(fixtureEntryID)},
		Stdout:   "one warning\n",
	}}
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var round Change
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatal(err)
	}
	if round.ID != c.ID || len(round.Ops) != 1 || round.Ops[0].After.Title != c.Ops[0].After.Title {
		t.Fatalf("round trip lost data: %#v", round)
	}
	if round.Checks[0].Problems[0].Message != "spelling: xss" {
		t.Fatalf("round trip lost problem: %#v", round.Checks[0].Problems)
	}
}

func TestLegacyChangeStatusMapping(t *testing.T) {
	for legacy, want := range map[ChangeStatus]ChangeStatus{
		ChangePending: ChangeWithdrawn, ChangeChecking: ChangeWithdrawn, ChangeReady: ChangeWithdrawn,
		ChangeUnknown: ChangeWithdrawn, ChangeApproved: ChangeApplied, ChangeBlocked: ChangeWithdrawn,
		ChangeStaged: ChangeStaged, ChangeFailed: ChangeFailed, ChangeStale: ChangeStale,
		ChangeApplied: ChangeApplied, ChangeRejected: ChangeRejected, ChangeWithdrawn: ChangeWithdrawn,
	} {
		if got := legacy.Current(); got != want {
			t.Errorf("%s.Current() = %s, want %s", legacy, got, want)
		}
	}
}
