package store

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/astr4liteEx/knowledgebase/internal/domain"
)

// ImportBundle is a parsed export to import: definitions and published
// entries, plus where each record came from for problem messages.
type ImportBundle struct {
	Types   []*domain.Type
	Keys    []*domain.KeyDef
	Entries []*domain.Entry
	// Path names the source in problems ("-" for stdin).
	Path string
	// Lines maps "type:<name>", "key:<name>" and entry IDs to source lines.
	Lines map[string]int
}

// ImportOptions controls one import.
type ImportOptions struct {
	// DryRun validates everything and writes nothing.
	DryRun bool
	// Actor is the admin importing; it is the author and the reviewer of the
	// import's changes and the actor of its audit records.
	Actor Actor
	// Message is the import's change message. Each change adds its part.
	Message string
	// Source describes the export (its header) for the audit record and the
	// changes' x-kb-import member.
	Source json.RawMessage
	// Now stamps the changes; zero uses the store clock.
	Now time.Time
	// Entropy feeds change and import IDs; nil uses crypto/rand.
	Entropy io.Reader
}

// ImportResult reports an import, or on a dry run what it would do. When
// Problems has errors nothing was written.
type ImportResult struct {
	DryRun         bool            `json:"dry_run"`
	Applied        bool            `json:"applied"`
	ImportID       string          `json:"import_id,omitempty"`
	TypesCreated   []string        `json:"types_created"`
	TypesUnchanged []string        `json:"types_unchanged"`
	KeysCreated    []string        `json:"keys_created"`
	KeysUnchanged  []string        `json:"keys_unchanged"`
	EntriesCreated int             `json:"entries_created"`
	ChangeCount    int             `json:"change_count"`
	Changes        []string        `json:"changes"`
	Problems       domain.Problems `json:"problems"`
}

// ImportMember is the change member that marks a change an import wrote. Its
// value names the import, the part and the source export.
const ImportMember = "x-kb-import"

// Import chunk limits: each change stays inside the domain's change limits
// with room to spare for the op wrappers. importChunkOps is a variable so a
// test can prove links across changes without thousands of entries.
var importChunkOps = domain.MaxChangeOps

const importChunkBytes = domain.MaxChangeBytes / 2

var errImportDryRun = errors.New("store: import dry run")

// Import adds an export's types, keys and published entries in one write
// transaction, or nothing. Entries go in as changes of at most 500 add ops,
// each structurally validated against the final state, so links may point
// at entries in any part of the import. A type or key that exists with the
// same definition is left alone; one that differs is a conflict. An entry
// whose ID or slug exists on this server (published or deleted) is a
// conflict. Conflicts and invalid records refuse the whole import. Entries
// and types keep their timestamps, so their revisions survive the round
// trip. Policy checks do not run: an import is an admin operation, like a
// type import (ADR 0003).
func (s *Store) Import(ctx context.Context, bundle *ImportBundle, opts ImportOptions) (*ImportResult, error) {
	if bundle == nil {
		return nil, fmt.Errorf("%w: empty import", ErrInvalid)
	}
	if opts.Actor.ID == "" || opts.Actor.Name == "" {
		return nil, fmt.Errorf("%w: an import needs an actor", ErrInvalid)
	}
	now := opts.Now
	if now.IsZero() {
		now = s.now()
	}
	now = now.UTC().Truncate(time.Second)
	nowStr := now.Format(time.RFC3339)
	entropy := opts.Entropy
	if entropy == nil {
		entropy = rand.Reader
	}
	result := &ImportResult{
		DryRun: opts.DryRun, TypesCreated: []string{}, TypesUnchanged: []string{},
		KeysCreated: []string{}, KeysUnchanged: []string{}, Changes: []string{},
		Problems: domain.Problems{},
	}
	at := func(prob domain.Problem, key string) domain.Problem {
		if bundle.Path != "" {
			prob.Path = bundle.Path
		}
		if line := bundle.Lines[key]; line > 0 {
			prob.Line = line
		}
		return prob
	}

	err := s.withWrite(ctx, func(conn *sql.Conn) error {
		world, err := snapshot(ctx, conn)
		if err != nil {
			return err
		}
		var p domain.Problems

		// Key definitions first: types bind them.
		var newKeys []*domain.KeyDef
		seenKeys := make(map[string]bool)
		for _, key := range bundle.Keys {
			ref := "key:" + key.Name
			if seenKeys[key.Name] {
				p = append(p, at(domain.NewProblem(domain.RuleInput, "key %q appears more than once in the import", key.Name), ref))
				continue
			}
			seenKeys[key.Name] = true
			for _, prob := range domain.ValidateKeyDef(key) {
				p = append(p, at(prob, ref))
			}
			if existing, ok := world.Key(key.Name); ok {
				if sameKeyDef(existing, key) {
					result.KeysUnchanged = append(result.KeysUnchanged, key.Name)
				} else {
					p = append(p, at(domain.NewProblem(domain.RuleExists, "key %q exists on this server with a different definition", key.Name), ref))
				}
				continue
			}
			newKeys = append(newKeys, key)
		}
		for _, key := range newKeys {
			world.AddKey(key)
		}

		var newTypes []*domain.Type
		seenTypes := make(map[string]bool)
		for _, typ := range bundle.Types {
			ref := "type:" + typ.Name
			if seenTypes[typ.Name] {
				p = append(p, at(domain.NewProblem(domain.RuleInput, "type %q appears more than once in the import", typ.Name), ref))
				continue
			}
			seenTypes[typ.Name] = true
			if existing, ok := world.Type(typ.Name); ok {
				if sameType(existing, typ) {
					result.TypesUnchanged = append(result.TypesUnchanged, typ.Name)
				} else {
					p = append(p, at(domain.NewProblem(domain.RuleExists, "type %q exists on this server with a different definition", typ.Name), ref))
				}
				continue
			}
			if typ.UpdatedAt == "" || domain.ValidateTimestamp(typ.UpdatedAt) != nil {
				typ.UpdatedAt = nowStr
			}
			typ.Rev = ""
			newTypes = append(newTypes, typ)
		}
		for _, typ := range newTypes {
			world.AddType(typ)
		}
		for _, typ := range newTypes {
			for _, prob := range domain.ValidateType(typ, world) {
				p = append(p, at(prob, "type:"+typ.Name))
			}
		}

		seenIDs := make(map[string]bool)
		seenSlugs := make(map[string]string)
		for _, entry := range bundle.Entries {
			ref := entry.ID
			if entry.Status != "" && entry.Status != domain.StatusPublished {
				p = append(p, at(domain.NewProblem(domain.RuleInput, "entry %s has status %q; an import carries published entries only", entry.ID, entry.Status), ref))
				continue
			}
			if seenIDs[entry.ID] {
				p = append(p, at(domain.NewProblem(domain.RuleInput, "entry %s appears more than once in the import", entry.ID), ref))
				continue
			}
			seenIDs[entry.ID] = true
			if other, ok := seenSlugs[entry.Slug]; ok {
				p = append(p, at(domain.NewProblem(domain.RuleSlug, "slug %q is used by %s and %s in the import", entry.Slug, other, entry.ID), ref))
				continue
			}
			seenSlugs[entry.Slug] = entry.ID
			if existing, ok := world.Entry(entry.ID); ok {
				state := "published"
				if existing.Status == domain.StatusDeleted {
					state = "deleted"
				}
				prob := domain.NewProblem(domain.RuleExists, "entry %s already exists on this server (%s, slug %q)", entry.ID, state, existing.Slug)
				prob.XKBEntry = entry.ID
				p = append(p, at(prob, ref))
				continue
			}
			if other, ok := world.EntryBySlug(entry.Slug); ok {
				prob := domain.NewProblem(domain.RuleSlug, "slug %q is taken on this server by %s", entry.Slug, other.ID)
				prob.XKBEntry = entry.ID
				p = append(p, at(prob, ref))
			}
		}
		if p.HasErrors() {
			result.Problems = p
			return errImportRefused
		}

		// Structural validation: every entry as an add op, in changes of at
		// most 500 ops, each validated against the final state with its own
		// entries hidden from the base.
		entries := make([]*domain.Entry, 0, len(bundle.Entries))
		for _, entry := range bundle.Entries {
			normal := domain.NormalizeEntry(entry, world)
			normal.Status = ""
			if normal.CreatedAt == "" || normal.UpdatedAt == "" {
				// Timestamps are kept only as a pair; a record with one of
				// them gets both from the import.
				normal.CreatedAt, normal.UpdatedAt = "", ""
			}
			if normal.Rev != "" {
				check := *normal
				check.Status = domain.StatusPublished
				if want, err := domain.ComputeRev(&check); err == nil && want != normal.Rev {
					prob := domain.NewProblem(domain.RuleRev, "entry %s has rev %s but its content hashes to %s; the import stores the new rev", entry.ID, normal.Rev, want)
					prob.Level = domain.LevelWarning
					prob.XKBEntry = entry.ID
					p = append(p, at(prob, entry.ID))
				}
			}
			normal.Rev = ""
			entries = append(entries, normal)
		}
		final := world
		for _, entry := range entries {
			published := *entry
			published.Status = domain.StatusPublished
			final.AddEntry(&published)
		}
		chunks := chunkEntries(entries)
		importID, err := domain.NewULIDAt(now, entropy)
		if err != nil {
			return err
		}
		result.ImportID = "imp_" + importID
		author := domain.Author{ID: opts.Actor.ID, Name: opts.Actor.Name, CredentialID: opts.Actor.CredentialID}
		message := opts.Message
		if message == "" {
			message = fmt.Sprintf("Import %d entries", len(entries))
		}
		changes := make([]*domain.Change, 0, len(chunks))
		for i, chunk := range chunks {
			id, err := domain.NewChangeIDAt(now, entropy)
			if err != nil {
				return err
			}
			member, err := json.Marshal(importMarker{Import: result.ImportID, Part: i + 1, Parts: len(chunks), Source: opts.Source})
			if err != nil {
				return err
			}
			partMessage := message
			if len(chunks) > 1 {
				partMessage = fmt.Sprintf("%s (part %d of %d)", message, i+1, len(chunks))
			}
			reviewer := author
			change := &domain.Change{
				Kind: domain.KindChange, SchemaVersion: domain.SchemaVersion,
				ID: id, Author: author, Message: partMessage,
				Status: domain.ChangeApproved, Reviewer: &reviewer,
				ReviewNote: "applied by an admin import; structural validation only",
				CreatedAt:  nowStr, UpdatedAt: nowStr,
				Extra: map[string]json.RawMessage{ImportMember: member},
			}
			hide := make(map[string]bool, len(chunk))
			for _, entry := range chunk {
				change.Ops = append(change.Ops, domain.Op{Op: domain.OpAdd, EntryID: entry.ID, After: entry})
				hide[entry.ID] = true
			}
			for _, prob := range domain.ValidateChange(change, excludeWorld{base: final, hide: hide}) {
				p = append(p, at(prob, prob.XKBEntry))
			}
			changes = append(changes, change)
		}
		result.Problems = p
		if p.HasErrors() {
			return errImportRefused
		}
		for _, key := range newKeys {
			result.KeysCreated = append(result.KeysCreated, key.Name)
		}
		for _, typ := range newTypes {
			result.TypesCreated = append(result.TypesCreated, typ.Name)
		}
		result.EntriesCreated = len(entries)
		result.ChangeCount = len(changes)
		if opts.DryRun {
			return errImportDryRun
		}

		for _, key := range newKeys {
			if err := storeKeyTx(ctx, conn, key, false, opts.Actor, nowStr); err != nil {
				return err
			}
		}
		for _, typ := range newTypes {
			if err := storeTypeTx(ctx, conn, typ, false, "", opts.Actor, nowStr); err != nil {
				return err
			}
		}
		touched := make(map[string]*domain.Entry, len(entries))
		for _, change := range changes {
			applied, written, _, err := s.writeChangeTx(ctx, conn, change, final, now, true)
			if err != nil {
				return err
			}
			for id, entry := range written {
				touched[id] = entry
			}
			result.Changes = append(result.Changes, applied.ID)
		}
		if err := insertLinks(ctx, conn, touched); err != nil {
			return err
		}
		detail, err := json.Marshal(map[string]any{
			"source": opts.Source, "types_created": result.TypesCreated, "keys_created": result.KeysCreated,
			"entries_created": result.EntriesCreated, "changes": result.Changes,
		})
		if err != nil {
			return err
		}
		return appendAudit(ctx, conn, AuditEntry{
			Time: nowStr, ActorID: opts.Actor.ID, ActorName: opts.Actor.Name, CredentialID: opts.Actor.CredentialID,
			Action: "import.apply", Target: result.ImportID, Detail: string(detail),
		}, nowStr)
	})
	switch {
	case errors.Is(err, errImportDryRun):
		return result, nil
	case errors.Is(err, errImportRefused):
		return result, nil
	case err != nil:
		return nil, err
	}
	result.Applied = true
	return result, nil
}

var errImportRefused = errors.New("store: import refused")

type importMarker struct {
	Import string          `json:"import"`
	Part   int             `json:"part"`
	Parts  int             `json:"parts"`
	Source json.RawMessage `json:"source,omitempty"`
}

// chunkEntries splits entries into groups that fit one change: at most 500
// ops and half the change byte cap.
func chunkEntries(entries []*domain.Entry) [][]*domain.Entry {
	var chunks [][]*domain.Entry
	var current []*domain.Entry
	size := 0
	for _, entry := range entries {
		data, err := json.Marshal(entry)
		n := len(data) + 128
		if err != nil {
			n = importChunkBytes
		}
		if len(current) > 0 && (len(current) >= importChunkOps || size+n > importChunkBytes) {
			chunks = append(chunks, current)
			current, size = nil, 0
		}
		current = append(current, entry)
		size += n
	}
	if len(current) > 0 {
		chunks = append(chunks, current)
	}
	return chunks
}

// excludeWorld is the final state of an import with one change's own entries
// hidden, which is the base that change validates against.
type excludeWorld struct {
	base *domain.MapWorld
	hide map[string]bool
}

func (w excludeWorld) Type(name string) (*domain.Type, bool)  { return w.base.Type(name) }
func (w excludeWorld) Key(name string) (*domain.KeyDef, bool) { return w.base.Key(name) }

func (w excludeWorld) Entry(id string) (*domain.Entry, bool) {
	if w.hide[id] {
		return nil, false
	}
	return w.base.Entry(id)
}

func (w excludeWorld) EntryBySlug(slug string) (*domain.Entry, bool) {
	entry, ok := w.base.EntryBySlug(slug)
	if ok && w.hide[entry.ID] {
		return nil, false
	}
	return entry, ok
}

func (w excludeWorld) IncomingLinks(target string) []domain.LinkRef {
	var out []domain.LinkRef
	for _, ref := range w.base.IncomingLinks(target) {
		if !w.hide[ref.FromID] {
			out = append(out, ref)
		}
	}
	return out
}

// sameType compares two type definitions without their revision and
// timestamp, which differ between servers for the same definition.
func sameType(a, b *domain.Type) bool {
	ca, cb := *a, *b
	ca.Rev, cb.Rev = "", ""
	ca.UpdatedAt, cb.UpdatedAt = "", ""
	ba, err1 := ca.CanonicalBytes()
	bb, err2 := cb.CanonicalBytes()
	return err1 == nil && err2 == nil && bytes.Equal(ba, bb)
}

// sameKeyDef compares two key definitions without their revision.
func sameKeyDef(a, b *domain.KeyDef) bool {
	ca, cb := *a, *b
	ca.Rev, cb.Rev = "", ""
	ba, err1 := json.Marshal(ca)
	bb, err2 := json.Marshal(cb)
	if err1 != nil || err2 != nil {
		return false
	}
	return bytes.Equal(ba, bb)
}
