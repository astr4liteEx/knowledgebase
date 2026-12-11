# ADR 0031: First-class extras and explicit optional-field used state

- Status: accepted
- Date: 2026-12-11
- Step: 02.8
- Basis: K5 approved Stage A (extras) and Stage B (optional fields); the
  solo-first local/CLI direction in ADR 0028 and 0029.

## Context

An entry already stores `x-*` members at the top level and under `content`,
and records, export/import and change ops preserve them. The review found that
they were still second-class: a top-level extra was invisible to the change
diff, no command listed or edited extras as a unit, and emits had no documented
generic projection. Optional type fields had only `required`; every entry saw
the same global field list in the old form, and there was no way to say "this
entry uses this optional field".

The admin UI that actually dropped extras on save was removed in 02.3. The
data-loss path that remains is review: a top-level extra could be removed in a
change that displayed no field for it. There is no destructive migration to
run; stored entries, types and revisions stay as they are.

## Decision

- Extras are a first-class entry surface. `entry extras` lists and edits
  top-level and content `x-*` members; `entry add --extra` and `entry
  set`/`entry unset` keep the same paths. The change diff includes top-level
  extras.
- Optional fields carry explicit per-entry used state. The marker is the
  top-level extension member `x-kb-used`, a sorted array of optional field
  names. Using `entry field add`, `entry set content.<field>` or `entry add
  --field` marks a field used; `entry field remove` and `entry unset
  content.<field>` clear it. Required fields are always used.
- The marker is stored as an extension so `kb-entry.schema_version` stays 1
  and old readers that preserve unknown `x-*` members do not discard it.
  Entries written before the marker fall back to value presence and are marked
  on their next write. A used name the type no longer declares is dropped when
  the entry is next normalised; no entry content is deleted by a type edit.
- `entry fields` prints required and used fields; `--all` adds unused
  optional definitions as the add-field candidates. Default renderers show
  only required and used optional fields. Unused definitions stay in the type.
- Emits get an `extras` helper: `{{ extras .entry }}` returns
  `{"entry": {...}, "content": {...}}` with only `x-*` members, nested JSON
  preserved and the used marker excluded. The seeded `finding` and `page`
  emits include it as `x-extras`; report preserves unknown members. A custom
  emit may still use `index .entry.content "x-..."`.

## Consequences

- New commands: `entry extras`, `entry fields`, `entry field add|remove`.
  No server, admin UI, network or schema migration is added.
- Existing entries load and render as before. Their records gain `x-kb-used`
  and a new revision only when they are next written.
- The review diff and the generic emit projection make an extra visible from
  authoring to the report. A user extra named `x-kb-used` is reserved metadata
  and refused by the extras path.
- The marker is a compatibility commitment: a future record version may
  promote it to a typed member, but that is a separate schema decision.
