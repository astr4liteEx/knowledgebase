package domain

import "sort"

// LinkRef is one incoming link: the source entry and the relation it used.
type LinkRef struct {
	FromID   string `json:"from"`
	Relation string `json:"relation"`
	Target   string `json:"target"`
}

// World is the published state structural validation needs. The store
// implements it over SQLite; tests use MapWorld. Entry and EntryBySlug return
// tombstones too, because IDs are never reused and slugs stay reserved.
type World interface {
	Type(name string) (*Type, bool)
	Key(name string) (*KeyDef, bool)
	Entry(id string) (*Entry, bool)
	EntryBySlug(slug string) (*Entry, bool)
	// IncomingLinks returns links from published entries only.
	IncomingLinks(targetID string) []LinkRef
}

// MapWorld is an in-memory World for tests, dry runs and change validation.
// Its maps are keyed by name or ID; Add methods copy the pointer, not the
// value. A nil MapWorld behaves as an empty world.
type MapWorld struct {
	Types   map[string]*Type
	Keys    map[string]*KeyDef
	Entries map[string]*Entry
	slugs   map[string]string
}

// NewMapWorld returns an empty world.
func NewMapWorld() *MapWorld {
	return &MapWorld{
		Types:   make(map[string]*Type),
		Keys:    make(map[string]*KeyDef),
		Entries: make(map[string]*Entry),
		slugs:   make(map[string]string),
	}
}

// AddType registers a type by name.
func (w *MapWorld) AddType(t *Type) {
	if t == nil {
		return
	}
	if w.Types == nil {
		w.Types = make(map[string]*Type)
	}
	w.Types[t.Name] = t
}

// AddKey registers a key definition by name.
func (w *MapWorld) AddKey(k *KeyDef) {
	if k == nil {
		return
	}
	if w.Keys == nil {
		w.Keys = make(map[string]*KeyDef)
	}
	w.Keys[k.Name] = k
}

// AddEntry registers an entry by ID. Deleted entries are kept so their IDs and
// slugs stay reserved. AddEntry maintains the slug index used by
// EntryBySlug; callers should not assign to Entries directly.
func (w *MapWorld) AddEntry(e *Entry) {
	if e == nil {
		return
	}
	if w.Entries == nil {
		w.Entries = make(map[string]*Entry)
	}
	if w.slugs == nil {
		w.slugs = make(map[string]string)
	}
	if old, ok := w.Entries[e.ID]; ok && old.Slug != e.Slug {
		if w.slugs[old.Slug] == e.ID {
			delete(w.slugs, old.Slug)
		}
	}
	w.Entries[e.ID] = e
	if e.Slug != "" {
		if current, ok := w.slugs[e.Slug]; !ok || e.ID < current {
			w.slugs[e.Slug] = e.ID
		}
	}
}

func (w *MapWorld) Type(name string) (*Type, bool) {
	if w == nil {
		return nil, false
	}
	t, ok := w.Types[name]
	return t, ok
}

func (w *MapWorld) Key(name string) (*KeyDef, bool) {
	if w == nil {
		return nil, false
	}
	k, ok := w.Keys[name]
	return k, ok
}

func (w *MapWorld) Entry(id string) (*Entry, bool) {
	if w == nil {
		return nil, false
	}
	e, ok := w.Entries[id]
	return e, ok
}

func (w *MapWorld) EntryBySlug(slug string) (*Entry, bool) {
	if w == nil {
		return nil, false
	}
	if w.slugs != nil {
		if id, ok := w.slugs[slug]; ok {
			entry, ok := w.Entries[id]
			return entry, ok
		}
		return nil, false
	}
	ids := make([]string, 0, len(w.Entries))
	for id, e := range w.Entries {
		if e.Slug == slug {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil, false
	}
	sort.Strings(ids)
	return w.Entries[ids[0]], true
}

func (w *MapWorld) IncomingLinks(targetID string) []LinkRef {
	if w == nil {
		return nil
	}
	var refs []LinkRef
	for id, e := range w.Entries {
		if e.Status == StatusDeleted {
			continue
		}
		for _, link := range e.Links {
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
