package domain

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// EntryStatus is an entry's publication state. A missing status is treated as
// published for staged entries; the store always writes one. Pending is the
// client's own overlay view of an entry an open change touches; it is never
// stored by the server and never sent in a change (see .design/11).
type EntryStatus string

const (
	StatusPublished EntryStatus = "published"
	StatusPending   EntryStatus = "pending"
	StatusDeleted   EntryStatus = "deleted"
)

// Tag is one normalised entry label. Entry.Tags stays []string so records,
// templates and JSON remain simple; Tag names the concept for code that needs
// it.
type Tag = string

// Link is one outgoing reference from an entry, under a relation the source
// type declares.
type Link struct {
	Relation string `json:"relation"`
	Target   string `json:"target"`

	Extra map[string]json.RawMessage `json:"-"`
}

var linkKeys = []string{"relation", "target"}

func (l Link) MarshalJSON() ([]byte, error) {
	type alias Link
	return marshalRecord(alias(l), l.Extra)
}

func (l *Link) UnmarshalJSON(data []byte) error {
	type alias Link
	var a alias
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	extra, err := extraFrom(data, linkKeys)
	if err != nil {
		return err
	}
	a.Extra = extra
	*l = Link(a)
	return nil
}

// UsedFieldsMember is the top-level extension member that records which
// optional typed fields this entry explicitly uses. It is KB metadata, not a
// user extra, so the extras view and the generic emit projection leave it out.
const UsedFieldsMember = "x-kb-used"

// Entry is one published or staged unit of knowledge. Content holds the
// type's field values; x-* content fields and x-* top-level members are
// preserved without type validation.
type Entry struct {
	Kind          string              `json:"kind"`
	SchemaVersion int                 `json:"schema_version"`
	ID            string              `json:"id"`
	Type          string              `json:"type"`
	Slug          string              `json:"slug"`
	Title         string              `json:"title"`
	Summary       string              `json:"summary"`
	Content       map[string]any      `json:"content"`
	Tags          []string            `json:"tags"`
	Keys          map[string][]string `json:"keys"`
	Links         []Link              `json:"links"`
	Rev           string              `json:"rev,omitempty"`
	CreatedAt     string              `json:"created_at,omitempty"`
	UpdatedAt     string              `json:"updated_at,omitempty"`
	Status        EntryStatus         `json:"status,omitempty"`

	Extra map[string]json.RawMessage `json:"-"`
}

func (e Entry) MarshalJSON() ([]byte, error) { return e.encode(false) }

func (e *Entry) UnmarshalJSON(data []byte) error {
	type entryWire struct {
		Kind          string                    `json:"kind"`
		SchemaVersion int                       `json:"schema_version"`
		ID            string                    `json:"id"`
		Type          string                    `json:"type"`
		Slug          string                    `json:"slug"`
		Title         string                    `json:"title"`
		Summary       string                    `json:"summary"`
		Content       jsontext.Value            `json:"content"`
		Tags          []string                  `json:"tags"`
		Keys          map[string][]string       `json:"keys"`
		Links         []Link                    `json:"links"`
		Rev           string                    `json:"rev"`
		CreatedAt     string                    `json:"created_at"`
		UpdatedAt     string                    `json:"updated_at"`
		Status        EntryStatus               `json:"status"`
		Extra         map[string]jsontext.Value `json:",embed"`
	}
	var wire entryWire
	if err := jsonv2.Unmarshal(data, &wire); err != nil {
		return err
	}
	out := Entry{
		Kind: wire.Kind, SchemaVersion: wire.SchemaVersion,
		ID: wire.ID, Type: wire.Type, Slug: wire.Slug,
		Title: wire.Title, Summary: wire.Summary,
		Tags: wire.Tags, Keys: wire.Keys, Links: wire.Links,
		Rev: wire.Rev, CreatedAt: wire.CreatedAt, UpdatedAt: wire.UpdatedAt,
		Status: wire.Status,
	}
	if len(wire.Content) > 0 {
		content, err := decodeAnyMap(wire.Content)
		if err != nil {
			return fmt.Errorf("entry member %q: %w", "content", err)
		}
		out.Content = content
	}
	if len(wire.Extra) > 0 {
		out.Extra = make(map[string]json.RawMessage, len(wire.Extra))
		for name, value := range wire.Extra {
			out.Extra[name] = json.RawMessage(value)
		}
	}
	*e = out
	return nil
}

// UsedFields returns the optional typed fields this entry explicitly uses.
// A missing marker is an empty set, which keeps entries written before the
// used-state rule readable.
func (e *Entry) UsedFields() ([]string, error) {
	if e == nil || e.Extra == nil {
		return nil, nil
	}
	raw, ok := e.Extra[UsedFieldsMember]
	if !ok || len(raw) == 0 {
		return nil, nil
	}
	var names []string
	if err := json.Unmarshal(raw, &names); err != nil {
		return nil, fmt.Errorf("%s must be an array of field names: %w", UsedFieldsMember, err)
	}
	return names, nil
}

// SetUsedFields writes the used set, sorted and de-duplicated. An empty set
// removes the marker, so an entry that uses no optional field keeps its
// original record shape.
func (e *Entry) SetUsedFields(names []string) {
	if e == nil {
		return
	}
	clean := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		clean = append(clean, name)
	}
	if len(clean) == 0 {
		if e.Extra != nil {
			delete(e.Extra, UsedFieldsMember)
			if len(e.Extra) == 0 {
				e.Extra = nil
			}
		}
		return
	}
	sort.Strings(clean)
	data, err := json.Marshal(clean)
	if err != nil {
		return
	}
	if e.Extra == nil {
		e.Extra = make(map[string]json.RawMessage, 1)
	}
	e.Extra[UsedFieldsMember] = data
}

// FieldUsed reports whether name is in the entry's used set.
func (e *Entry) FieldUsed(name string) bool {
	names, err := e.UsedFields()
	if err != nil {
		return false
	}
	for _, used := range names {
		if used == name {
			return true
		}
	}
	return false
}

// MarkFieldUsed adds or removes one field in the used set. An invalid stored
// marker is replaced rather than extended.
func (e *Entry) MarkFieldUsed(name string, used bool) {
	names, err := e.UsedFields()
	if err != nil {
		names = nil
	}
	set := make(map[string]bool, len(names)+1)
	for _, existing := range names {
		set[existing] = true
	}
	if used {
		set[name] = true
	} else {
		delete(set, name)
	}
	out := make([]string, 0, len(set))
	for existing := range set {
		out = append(out, existing)
	}
	e.SetUsedFields(out)
}

// TopLevelExtras returns the entry's own x-* extension members as decoded
// JSON. The used-field marker is control metadata and is not a user extra.
func (e *Entry) TopLevelExtras() (map[string]any, error) {
	out := map[string]any{}
	if e == nil {
		return out, nil
	}
	for name, raw := range e.Extra {
		if !strings.HasPrefix(name, "x-") || name == UsedFieldsMember {
			continue
		}
		value, err := decodeAny(raw)
		if err != nil {
			return nil, fmt.Errorf("extension member %q: %w", name, err)
		}
		out[name] = value
	}
	return out, nil
}

// ContentExtras returns the x-* members inside content as decoded JSON.
func (e *Entry) ContentExtras() (map[string]any, error) {
	out := map[string]any{}
	if e == nil {
		return out, nil
	}
	for name, value := range e.Content {
		if strings.HasPrefix(name, "x-") {
			out[name] = value
		}
	}
	return out, nil
}

func decodeAnyMap(data []byte) (map[string]any, error) {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return nil, nil
	}
	v, err := decodeAny(data)
	if err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("content must be an object")
	}
	return m, nil
}

// encode writes the canonical entry bytes. forRev excludes rev and status,
// as .design/03-domain-model.md requires for the revision hash; the same
// ordering is used for records so output is deterministic.
func (e Entry) encode(forRev bool) ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	add := func(name string, value any) error {
		if !first {
			b.WriteByte(',')
		}
		first = false
		key, err := marshalJSON(name)
		if err != nil {
			return err
		}
		data, err := marshalJSON(value)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(data)
		return nil
	}
	addRaw := func(name string, data []byte) {
		if !first {
			b.WriteByte(',')
		}
		first = false
		key, _ := marshalJSON(name)
		b.Write(key)
		b.WriteByte(':')
		b.Write(data)
	}
	addObject := func(name string, m map[string]any) error {
		if !first {
			b.WriteByte(',')
		}
		first = false
		key, _ := marshalJSON(name)
		b.Write(key)
		b.WriteByte(':')
		return writeCanonicalObject(&b, m)
	}

	if err := add("kind", e.Kind); err != nil {
		return nil, err
	}
	if err := add("schema_version", e.SchemaVersion); err != nil {
		return nil, err
	}
	if err := add("id", e.ID); err != nil {
		return nil, err
	}
	if err := add("type", e.Type); err != nil {
		return nil, err
	}
	if err := add("slug", e.Slug); err != nil {
		return nil, err
	}
	if err := add("title", e.Title); err != nil {
		return nil, err
	}
	if err := add("summary", e.Summary); err != nil {
		return nil, err
	}
	if err := addObject("content", e.Content); err != nil {
		return nil, err
	}
	tags := make([]string, len(e.Tags))
	copy(tags, e.Tags)
	sort.Strings(tags)
	if err := add("tags", tags); err != nil {
		return nil, err
	}
	keys := make(map[string][]string, len(e.Keys))
	for name, values := range e.Keys {
		normal := make([]string, len(values))
		copy(normal, values)
		sort.Strings(normal)
		keys[name] = normal
	}
	if err := add("keys", keys); err != nil {
		return nil, err
	}
	links := make([]Link, len(e.Links))
	copy(links, e.Links)
	sort.Slice(links, func(i, j int) bool {
		if links[i].Relation != links[j].Relation {
			return links[i].Relation < links[j].Relation
		}
		return links[i].Target < links[j].Target
	})
	if err := add("links", links); err != nil {
		return nil, err
	}
	if !forRev {
		if e.Rev != "" {
			if err := add("rev", e.Rev); err != nil {
				return nil, err
			}
		}
	}
	if forRev || e.CreatedAt != "" {
		if err := add("created_at", e.CreatedAt); err != nil {
			return nil, err
		}
	}
	if forRev || e.UpdatedAt != "" {
		if err := add("updated_at", e.UpdatedAt); err != nil {
			return nil, err
		}
	}
	if !forRev && e.Status != "" {
		if err := add("status", e.Status); err != nil {
			return nil, err
		}
	}
	for _, name := range sortedKeys(e.Extra) {
		data, err := canonicalizeJSON(e.Extra[name])
		if err != nil {
			return nil, fmt.Errorf("extension member %q: %w", name, err)
		}
		addRaw(name, data)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func writeCanonicalObject(b *bytes.Buffer, m map[string]any) error {
	b.WriteByte('{')
	for i, name := range sortedKeys(m) {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := marshalJSON(name)
		if err != nil {
			return err
		}
		value, err := canonicalValue(m[name])
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(value)
	}
	b.WriteByte('}')
	return nil
}

func canonicalValue(v any) ([]byte, error) {
	data, err := marshalJSON(v)
	if err != nil {
		return nil, err
	}
	return canonicalizeJSON(data)
}

// CanonicalEntry returns the bytes hashed into rev: fixed top-level order,
// sorted objects, tags sorted, key values sorted and links ordered by relation
// then target. rev and status are excluded.
func (e *Entry) CanonicalBytes() ([]byte, error) {
	if e == nil {
		return nil, fmt.Errorf("entry is null")
	}
	return e.encode(true)
}

// ComputeRev returns the SHA-256 revision over the canonical entry bytes.
func ComputeRev(e *Entry) (string, error) {
	data, err := e.CanonicalBytes()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// KeyValues returns the entry's key values ordered by key name then value.
func (e Entry) KeyValues() []KeyValue {
	var out []KeyValue
	for name, values := range e.Keys {
		for _, value := range values {
			out = append(out, KeyValue{Name: name, Value: value})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Value < out[j].Value
	})
	return out
}

// NormalizeEntry returns a copy with tags and key values normalised,
// de-duplicated and sorted. Callers persist the returned entry; ValidateEntry
// asserts the invariants rather than repairing them.
func NormalizeEntry(e *Entry, w World) *Entry {
	if e == nil {
		return nil
	}
	out := *e
	out.Tags = NormalizeTags(e.Tags)
	out.Keys = make(map[string][]string, len(e.Keys))
	for name, values := range e.Keys {
		var kd *KeyDef
		if w != nil {
			kd, _ = w.Key(name)
		}
		seen := make(map[string]bool, len(values))
		normal := make([]string, 0, len(values))
		for _, value := range values {
			value = NormalizeKeyValue(kd, value)
			if value == "" || seen[value] {
				continue
			}
			seen[value] = true
			normal = append(normal, value)
		}
		sort.Strings(normal)
		out.Keys[name] = normal
	}
	out.Links = append([]Link(nil), e.Links...)
	sort.Slice(out.Links, func(i, j int) bool {
		if out.Links[i].Relation != out.Links[j].Relation {
			return out.Links[i].Relation < out.Links[j].Relation
		}
		return out.Links[i].Target < out.Links[j].Target
	})
	out.normalizeUsedFields(w)
	return &out
}

// normalizeUsedFields keeps the used set to fields the type still declares and
// adds every optional field whose value is present. This makes the explicit
// state durable without rewriting entries that are not edited: a read falls
// back to value presence for an entry written before the marker existed.
func (e *Entry) normalizeUsedFields(w World) {
	if e == nil || w == nil {
		return
	}
	typ, ok := w.Type(e.Type)
	if !ok || typ == nil {
		return
	}
	declared := make(map[string]bool, len(typ.Fields))
	required := make(map[string]bool, len(typ.Fields))
	for i := range typ.Fields {
		field := &typ.Fields[i]
		declared[field.Name] = true
		if field.Required {
			required[field.Name] = true
		}
	}
	names, err := e.UsedFields()
	if err != nil {
		names = nil
	}
	set := make(map[string]bool, len(names)+len(e.Content))
	for _, name := range names {
		if declared[name] && !required[name] {
			set[name] = true
		}
	}
	for name, value := range e.Content {
		if declared[name] && !required[name] && valuePresent(value) {
			set[name] = true
		}
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	e.SetUsedFields(out)
}

func valuePresent(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case []string:
		return len(v) > 0
	case []any:
		return len(v) > 0
	default:
		return true
	}
}

// ValidateEntry checks an entry against its type and the published world it
// would join. It reports every problem it finds, not only the first.
func ValidateEntry(e *Entry, w World) Problems {
	var p Problems
	if e == nil {
		p.Add(RuleSchema, "entry is null")
		return p
	}
	if e.Kind != KindEntry {
		p.AddAt(RuleSchema, e.ID, "", "entry kind must be %q, got %q", KindEntry, e.Kind)
	}
	if e.SchemaVersion != SchemaVersion {
		p.AddAt(RuleSchema, e.ID, "", "entry schema_version must be %d, got %d", SchemaVersion, e.SchemaVersion)
	}
	if !IsEntryID(e.ID) {
		p.AddAt(RuleSchema, e.ID, "", "entry id %q does not match kb_<ulid>", e.ID)
	}
	if !IsSlug(e.Slug) {
		p.AddAt(RuleSlug, e.ID, "", "entry slug %q must match %s", e.Slug, slugPattern)
	}
	switch e.Status {
	case "", StatusPublished, StatusPending, StatusDeleted:
	default:
		p.AddAt(RuleSchema, e.ID, "status", "entry status %q must be published, pending or deleted", e.Status)
	}
	live := e.Status != StatusDeleted
	if strings.TrimSpace(e.Title) == "" {
		p.AddAt(RuleSchema, e.ID, "title", "entry title is required")
	} else if utf8.RuneCountInString(e.Title) > MaxTitleChars {
		p.AddAt(RuleLimit, e.ID, "title", "entry title is longer than %d characters", MaxTitleChars)
	}
	if len(e.Summary) > MaxSummaryBytes {
		p.AddAt(RuleLimit, e.ID, "summary", "entry summary is larger than %d bytes", MaxSummaryBytes)
	}
	if err := validateTimestamps(e); err != nil {
		p.AddAt(RuleSchema, e.ID, "", "%v", err)
	}
	for _, name := range sortedKeys(e.Extra) {
		if !strings.HasPrefix(name, "x-") {
			p.AddAt(RuleSchema, e.ID, "", "unknown entry member %q", name)
			continue
		}
		if name == UsedFieldsMember {
			names, err := e.UsedFields()
			if err != nil {
				p.AddAt(RuleSchema, e.ID, name, "%v", err)
				continue
			}
			for _, used := range names {
				if used == "" || !fieldNamePattern.MatchString(used) {
					p.AddAt(RuleSchema, e.ID, name, "used field %q is not a field name", used)
				}
			}
		}
	}

	var typ *Type
	if e.Type == "" {
		p.AddAt(RuleSchema, e.ID, "type", "entry type is required")
	} else if w == nil {
		p.AddAt(RuleSchema, e.ID, "type", "no world is available to resolve type %q", e.Type)
	} else if typ, _ = w.Type(e.Type); typ == nil {
		p.AddAt(RuleSchema, e.ID, "type", "entry type %q is not registered", e.Type)
	}

	if e.Slug != "" && w != nil {
		if other, ok := w.EntryBySlug(e.Slug); ok && other.ID != e.ID {
			p.AddAt(RuleSlug, e.ID, "slug", "slug %q is already used by %s", e.Slug, other.ID)
		}
	}
	if live {
		validateEntryContent(e, typ, &p)
		validateEntryLinks(e, typ, w, &p)
	}
	validateEntryTags(e, &p)
	validateEntryKeys(e, typ, w, &p)
	if size, err := canonicalValue(e.Content); err == nil && len(size) > MaxContentBytes {
		p.AddAt(RuleLimit, e.ID, "content", "entry content is larger than %d bytes", MaxContentBytes)
	}
	return p
}

// ValidatePublishedEntry checks a stored entry and its revision. The store
// computes rev on every write; this catches a corrupt or hand-edited row.
func ValidatePublishedEntry(e *Entry, w World) Problems {
	p := ValidateEntry(e, w)
	if e == nil {
		return p
	}
	if e.Rev == "" {
		p.AddAt(RuleRev, e.ID, "", "published entry has no rev")
		return p
	}
	want, err := ComputeRev(e)
	if err != nil {
		p.AddAt(RuleRev, e.ID, "", "compute entry rev: %v", err)
		return p
	}
	if e.Rev != want {
		p.AddAt(RuleRev, e.ID, "", "entry rev is %q, want %q", e.Rev, want)
	}
	return p
}

func validateTimestamps(e *Entry) error {
	if e.CreatedAt != "" {
		if err := ValidateTimestamp(e.CreatedAt); err != nil {
			return fmt.Errorf("created_at: %w", err)
		}
	}
	if e.UpdatedAt != "" {
		if err := ValidateTimestamp(e.UpdatedAt); err != nil {
			return fmt.Errorf("updated_at: %w", err)
		}
	}
	if e.Rev != "" && (e.CreatedAt == "" || e.UpdatedAt == "") {
		return fmt.Errorf("a stored entry needs created_at and updated_at")
	}
	if e.CreatedAt != "" && e.UpdatedAt != "" {
		created, err1 := time.Parse(time.RFC3339, e.CreatedAt)
		updated, err2 := time.Parse(time.RFC3339, e.UpdatedAt)
		if err1 == nil && err2 == nil && updated.Before(created) {
			return fmt.Errorf("updated_at is before created_at")
		}
	}
	return nil
}

// ValidateTimestamp accepts UTC RFC 3339 with a Z suffix, as the API and
// records require.
func ValidateTimestamp(s string) error {
	if !strings.HasSuffix(s, "Z") {
		return fmt.Errorf("timestamp %q must end in Z", s)
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return fmt.Errorf("timestamp %q is not RFC 3339: %w", s, err)
	}
	if t.Location() != time.UTC {
		return fmt.Errorf("timestamp %q is not UTC", s)
	}
	return nil
}

func validateEntryTags(e *Entry, p *Problems) {
	if len(e.Tags) > MaxTags {
		p.AddAt(RuleLimit, e.ID, "tags", "entry has %d tags; the limit is %d", len(e.Tags), MaxTags)
	}
	seen := make(map[string]bool, len(e.Tags))
	for _, tag := range e.Tags {
		if tag == "" {
			p.AddAt(RuleSchema, e.ID, "tags", "entry has an empty tag")
			continue
		}
		if utf8.RuneCountInString(tag) > MaxTagChars {
			p.AddAt(RuleLimit, e.ID, "tags", "tag %q is longer than %d characters", tag, MaxTagChars)
		}
		if !IsTag(tag) {
			p.AddAt(RuleSchema, e.ID, "tags", "tag %q is not a lower-case label", tag)
		}
		if seen[tag] {
			p.AddAt(RuleSchema, e.ID, "tags", "tag %q is duplicated", tag)
		}
		seen[tag] = true
	}
}

func validateEntryKeys(e *Entry, typ *Type, w World, p *Problems) {
	allowed := make(map[string]KeyBinding)
	if typ != nil {
		for _, binding := range typ.Keys {
			allowed[binding.Name] = binding
		}
	}
	for _, name := range sortedKeys(e.Keys) {
		values := e.Keys[name]
		field := "keys." + name
		if !keyNamePattern.MatchString(name) {
			p.AddAt(RuleKey, e.ID, field, "key name %q is not a dotted lower-case namespace", name)
		}
		if typ != nil {
			if _, ok := allowed[name]; !ok {
				p.AddAt(RuleKey, e.ID, field, "type %q does not allow key %q", typ.Name, name)
			}
		}
		var kd *KeyDef
		if w != nil {
			kd, _ = w.Key(name)
		}
		if kd == nil {
			p.AddAt(RuleKey, e.ID, field, "key definition %q is not registered", name)
		}
		if len(values) > MaxKeyValues {
			p.AddAt(RuleLimit, e.ID, field, "key %q has %d values; the limit is %d", name, len(values), MaxKeyValues)
		}
		var pattern *regexp.Regexp
		if kd != nil && kd.Pattern != "" {
			pattern, _ = regexp.Compile(kd.Pattern)
		}
		seen := make(map[string]bool, len(values))
		for _, value := range values {
			if value == "" {
				p.AddAt(RuleKey, e.ID, field, "key %q has an empty value", name)
				continue
			}
			if utf8.RuneCountInString(value) > MaxKeyValueChars {
				p.AddAt(RuleLimit, e.ID, field, "key %q value is longer than %d characters", name, MaxKeyValueChars)
			}
			if kd != nil {
				normal := NormalizeKeyValue(kd, value)
				if normal != value {
					p.AddAt(RuleKey, e.ID, field, "key %q value %q is not normalised; use %q", name, value, normal)
				}
				if pattern != nil && !fullMatch(pattern, normal) {
					p.AddAt(RuleKey, e.ID, field, "key %q value %q does not match %s", name, normal, kd.Pattern)
				}
			}
			if seen[value] {
				p.AddAt(RuleKey, e.ID, field, "key %q value %q is duplicated", name, value)
			}
			seen[value] = true
		}
	}
	for _, name := range sortedKeys(allowed) {
		binding := allowed[name]
		if binding.Required && len(e.Keys[name]) == 0 {
			p.AddAt(RuleKey, e.ID, "keys."+name, "type %q requires key %q", typ.Name, name)
		}
	}
}

func validateEntryContent(e *Entry, typ *Type, p *Problems) {
	if typ == nil {
		return
	}
	fields := make(map[string]*Field, len(typ.Fields))
	for i := range typ.Fields {
		field := &typ.Fields[i]
		fields[field.Name] = field
		value, ok := e.Content[field.Name]
		if !ok || value == nil {
			if field.Required {
				p.AddAt(RuleSchema, e.ID, "content."+field.Name, "required field %q is missing", field.Name)
			}
			continue
		}
		validateFieldValue(field, value, e.ID, p)
	}
	for _, name := range sortedKeys(e.Content) {
		value := e.Content[name]
		if _, ok := fields[name]; ok {
			continue
		}
		if strings.HasPrefix(name, "x-") {
			if size, err := canonicalValue(value); err == nil && len(size) > MaxFieldValueBytes {
				p.AddAt(RuleLimit, e.ID, "content."+name, "extension field %q is larger than %d bytes", name, MaxFieldValueBytes)
			}
			continue
		}
		p.AddAt(RuleSchema, e.ID, "content."+name, "unknown field %q", name)
	}
}

// ValidateSuggestedContent checks only fields a suggestion actually supplies.
// Missing required fields are left for the author and submission validator.
func ValidateSuggestedContent(typ *Type, content map[string]any) Problems {
	var p Problems
	if typ == nil {
		p.Add(RuleSchema, "type is required")
		return p
	}
	fields := make(map[string]*Field, len(typ.Fields))
	for i := range typ.Fields {
		fields[typ.Fields[i].Name] = &typ.Fields[i]
	}
	for name, value := range content {
		field, ok := fields[name]
		if !ok {
			p.AddAt(RuleSchema, "", "content."+name, "suggestion contains an unknown field")
			continue
		}
		validateFieldValue(field, value, "", &p)
	}
	return p
}

func validateFieldValue(field *Field, value any, entryID string, p *Problems) {
	path := "content." + field.Name
	tooLarge := func(size int) bool {
		if size > MaxFieldValueBytes {
			p.AddAt(RuleLimit, entryID, path, "field %q is larger than %d bytes", field.Name, MaxFieldValueBytes)
			return true
		}
		return false
	}
	switch field.Type {
	case FieldString, FieldText, FieldMarkdown:
		s, ok := value.(string)
		if !ok {
			p.AddAt(RuleSchema, entryID, path, "field %q must be a string", field.Name)
			return
		}
		if field.Required && s == "" {
			p.AddAt(RuleSchema, entryID, path, "required field %q is empty", field.Name)
		}
		if tooLarge(len(s)) {
			return
		}
		length := utf8.RuneCountInString(s)
		if field.MinLength != nil && length < *field.MinLength {
			p.AddAt(RuleSchema, entryID, path, "field %q is shorter than %d characters", field.Name, *field.MinLength)
		}
		if field.MaxLength != nil && length > *field.MaxLength {
			p.AddAt(RuleSchema, entryID, path, "field %q is longer than %d characters", field.Name, *field.MaxLength)
		}
		if field.Pattern != "" {
			if re, err := regexp.Compile(field.Pattern); err == nil && !fullMatch(re, s) {
				p.AddAt(RuleSchema, entryID, path, "field %q does not match %s", field.Name, field.Pattern)
			}
		}
	case FieldNumber:
		n, ok := numberValue(value)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			p.AddAt(RuleSchema, entryID, path, "field %q must be a number", field.Name)
			return
		}
		if field.Min != nil && n < *field.Min {
			p.AddAt(RuleSchema, entryID, path, "field %q is less than %v", field.Name, *field.Min)
		}
		if field.Max != nil && n > *field.Max {
			p.AddAt(RuleSchema, entryID, path, "field %q is greater than %v", field.Name, *field.Max)
		}
		if size, err := canonicalValue(value); err == nil {
			tooLarge(len(size))
		}
	case FieldBool:
		if _, ok := value.(bool); !ok {
			p.AddAt(RuleSchema, entryID, path, "field %q must be a boolean", field.Name)
		}
	case FieldEnum:
		s, ok := value.(string)
		if !ok {
			p.AddAt(RuleSchema, entryID, path, "field %q must be a string", field.Name)
			return
		}
		found := false
		for _, allowed := range field.Values {
			if s == allowed {
				found = true
				break
			}
		}
		if !found {
			p.AddAt(RuleSchema, entryID, path, "field %q value %q is not one of %s", field.Name, s, strings.Join(field.Values, ", "))
		}
	case FieldList:
		values, ok := stringSlice(value)
		if !ok {
			p.AddAt(RuleSchema, entryID, path, "field %q must be an array of strings", field.Name)
			return
		}
		if field.Required && len(values) == 0 {
			p.AddAt(RuleSchema, entryID, path, "required field %q is empty", field.Name)
		}
		if field.Max != nil && float64(len(values)) > *field.Max {
			p.AddAt(RuleSchema, entryID, path, "field %q has more than %v items", field.Name, *field.Max)
		}
		if size, err := canonicalValue(value); err == nil {
			tooLarge(len(size))
		}
	default:
		p.AddAt(RuleSchema, entryID, path, "field %q has unknown kind %q", field.Name, field.Type)
	}
}

func numberValue(value any) (float64, bool) {
	switch n := value.(type) {
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int8:
		return float64(n), true
	case int16:
		return float64(n), true
	case int32:
		return float64(n), true
	case int64:
		return float64(n), true
	case uint:
		return float64(n), true
	case uint8:
		return float64(n), true
	case uint16:
		return float64(n), true
	case uint32:
		return float64(n), true
	case uint64:
		return float64(n), true
	default:
		return 0, false
	}
}

func stringSlice(value any) ([]string, bool) {
	switch values := value.(type) {
	case []string:
		return values, true
	case []any:
		out := make([]string, 0, len(values))
		for _, item := range values {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	default:
		return nil, false
	}
}

func validateEntryLinks(e *Entry, typ *Type, w World, p *Problems) {
	if len(e.Links) > MaxLinks {
		p.AddAt(RuleLimit, e.ID, "links", "entry has %d links; the limit is %d", len(e.Links), MaxLinks)
	}
	relations := make(map[string]Relation)
	if typ != nil {
		for _, relation := range typ.Relations {
			relations[relation.Name] = relation
		}
	}
	counts := make(map[string]int)
	seen := make(map[string]bool, len(e.Links))
	for _, link := range e.Links {
		field := "links." + link.Relation
		if link.Relation == "" {
			p.AddAt(RuleLink, e.ID, "links", "link has no relation")
			continue
		}
		relation, declared := relations[link.Relation]
		if typ != nil && !declared {
			p.AddAt(RuleLink, e.ID, field, "type %q does not declare relation %q", typ.Name, link.Relation)
		}
		if !IsEntryID(link.Target) {
			p.AddAt(RuleLink, e.ID, field, "link target %q is not an entry id", link.Target)
			continue
		}
		if link.Target == e.ID {
			p.AddAt(RuleLink, e.ID, field, "entry links to itself under %q", link.Relation)
		}
		if w != nil {
			target, ok := w.Entry(link.Target)
			switch {
			case !ok:
				p.AddAt(RuleLink, e.ID, field, "link target %q does not exist", link.Target)
			case target.Status == StatusDeleted:
				p.AddAt(RuleLink, e.ID, field, "link target %q is deleted", link.Target)
			default:
				if len(relation.TargetTypes) > 0 && !containsString(relation.TargetTypes, target.Type) {
					p.AddAt(RuleLink, e.ID, field, "relation %q does not allow type %q", link.Relation, target.Type)
				}
				if target.Type != "" {
					if _, ok := w.Type(target.Type); !ok {
						p.AddAt(RuleLink, e.ID, field, "link target %q has unregistered type %q", link.Target, target.Type)
					}
				}
			}
		}
		key := link.Relation + "\x00" + link.Target
		if seen[key] {
			p.AddAt(RuleLink, e.ID, field, "duplicate link to %q under %q", link.Target, link.Relation)
		}
		seen[key] = true
		counts[link.Relation]++
	}
	for _, name := range sortedKeys(relations) {
		relation := relations[name]
		if relation.Required && counts[name] == 0 {
			p.AddAt(RuleLink, e.ID, "links."+name, "relation %q requires at least one link", name)
		}
		if !relation.AllowsMultiple() && counts[name] > 1 {
			p.AddAt(RuleLink, e.ID, "links."+name, "relation %q allows one link, found %d", name, counts[name])
		}
	}
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}
