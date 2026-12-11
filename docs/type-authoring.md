# Authoring types

A type tells `knowledgebase` what a kind of entry means: its fields, lookup keys,
relations, renderers, record projections and checks. Adding a type adds a
kind of knowledge; it does not add code.

The historical full model is in
[`.design/04-type-system.md`](../.design/04-type-system.md). This guide is the
working recipe.

## Where types live

Create and edit a type with the CLI. The YAML form covers fields, keys,
relations, renderers, emits and the check binding; the CLI validates the whole
definition before writing it:

```text
knowledgebase type get <name> --format yaml > type.yaml
# edit type.yaml
knowledgebase type set type.yaml --if-rev <current rev>
knowledgebase type set --dry-run type.yaml
knowledgebase type remove --yes <name>
```

`type set` also takes one `kb-type` JSON record. It is an audited local
configuration write, not an entry change; it revalidates every live entry and
parses every renderer and emit template before writing. The data directory is
`data.dir` (default `$XDG_DATA_HOME/knowledgebase`); the write takes the
data-directory lock, so stop any other local writer on the same directory first. A
`kb-type` record has the revision the edit started from; YAML does not, so
pass `--if-rev` (from `type get <name>`).

Start from a seeded type and edit it, or write a new one. The name is a
lower-case slug (`2`–`64` characters) and cannot be renamed in v1.

## A complete example

```yaml
name: http-header
title: HTTP security header
group: Web
description: A header worth setting, the value to use and why.
schema_version: 1

fields:
  - name: header
    label: Header
    type: enum
    values:
      - content-security-policy
      - strict-transport-security
      - x-content-type-options
      - x-frame-options
    required: true
  - name: value
    label: Value
    type: string
    required: true
  - name: why
    label: Why
    type: markdown
    required: true
  - name: references
    label: References
    type: list
    of: string
    max: 20

keys:
  - name: cve
    required: false

relations:
  - name: related
    label: Related entries
    target_types: []
    multiple: true

render:
  markdown:
    scope: entry
    template: |
      # {{ .entry.title }}

      `{{ .entry.content.header }}: {{ .entry.content.value }}`

      {{ .entry.content.why }}
  text:
    scope: entry
    template: |
      {{ .entry.title }}
      {{ .entry.content.header }}: {{ .entry.content.value }}

      {{ .entry.content.why }}

checks:
  inherit: true
  set: full
```

## Fields

Fields are ordered; that order drives the default renderer, the type editor form
and the search body.

| Kind | Holds | Notes |
| --- | --- | --- |
| `string` | one line | `pattern` is an RE2 expression matched against the whole value |
| `text` | several lines of plain text | commands and code keep their line breaks |
| `markdown` | several lines of Markdown | rendered for readers and checked as Markdown |
| `number` | a JSON number | `min` and `max` are inclusive |
| `bool` | `true` or `false` | |
| `enum` | one value from `values` | `values` is required and non-empty |
| `list` | an array of strings | v1 has `of: string` and `max` only |

Options:

| Option | Meaning |
| --- | --- |
| `name` | Lower-case `[a-z][a-z0-9_]*`, unique within the type |
| `label` | Display name; defaults to a title-cased name |
| `description` | Help text in the form |
| `required` | The value must be present and non-empty |
| `default` | Pre-filled in the CLI/type editor; it does not backfill old entries |
| `min`, `max` | Bounds for `number` |
| `min_length`, `max_length` | Character counts for `string`, `text` and `markdown` |
| `values` | Allowed values for `enum` |
| `pattern` | RE2 expression for `string` |
| `max` | Maximum length for `list` |
| `format` | UI hint: `url`, `cwe`, `cve`, `command`, `code`, `host` |

Unknown options are errors. Unknown content members are errors too, except
names beginning `x-`, which are preserved as arbitrary JSON. The YAML
authoring form keeps `x-*` extras at the type, field, key binding, relation,
renderer, emit and checks level; the CLI round-trips them. A field may not
reuse an entry's top-level name such as `title`, `slug`, `content`, `keys`,
`links` or `rev`.

## Optional fields on one entry

The type declares every field, required or optional. An optional field is a
definition first and a value on some entries second; adding an optional field
to a type does not add control to entries that do not use it.

An entry records the optional fields it uses in the `x-kb-used` top-level
extension member, a sorted array of field names. Required fields are always
used and never appear there. Entries written before the marker existed fall
back to value presence, so existing records load unchanged; the marker is
written on the next edit.

```text
knowledgebase entry fields <id|slug>          # required and used fields
knowledgebase entry fields --all <id|slug>    # adds unused add-field candidates
knowledgebase entry field add <id|slug> <field> [<value>...]
knowledgebase entry field remove <id|slug> <field>
```

`entry set content.<optional>` marks the field used and `entry unset
content.<optional>` clears the value and the mark. A default renderer shows
only required and used optional fields, in type order. A field the entry does
not use stays in the type definition, so another entry can use it and a later
edit can add it without a schema change.

## Extras

An `x-*` member is untyped metadata that belongs to the entry, either at the
top level or under `content`. Use it for a one-off value that must stay with
the entry but does not deserve a type field.

```text
knowledgebase entry extras <id|slug>
knowledgebase entry extras <id|slug> --set x-<name>=<json> --set content.x-<name>=<json>
knowledgebase entry extras <id|slug> --unset x-<name> --unset content.x-<name>
```

The listing prints `kb-extra` records with scope `entry` or `content`. A value
that parses as JSON is kept as JSON; plain text becomes a JSON string.
`entry add --extra` and `entry set`/`entry unset` take the same paths. Extras
survive records, YAML type round-trips, export/import, an edit and the change
diff. The used-field marker is KB metadata: `entry extras` refuses to set it.

An emit projects extras with the `extras` helper:

```text
{{- with extras .entry }},
"x-extras": {{ toJSON . }}
{{- end }}
```

`extras` returns `{"entry": {...}, "content": {...}}`, copies only `x-*`
members, keeps nested JSON and leaves the used-field marker out. The seeded
`finding` and `page` emits include it as `x-extras`; report preserves unknown
members, so an extra reaches the report without a new type field or emit edit.
Content extras remain visible under `.entry.content` for a custom projection.

## Keys

Keys come from the global registry, so matching is the same for every type:

```yaml
keys:
  - {name: nessus.plugin_id, required: false}
  - {name: cve}
```

A type cannot declare a key inline. Use `knowledgebase key get <name>` to see the
registry; add or edit one with `knowledgebase key set key.json` (one
`kb-key` record from `key get`) and delete an unused one with `knowledgebase
key remove --yes <name>`. A required key must be present on every published
entry. Key collisions across entries are warnings, not errors: several
findings can address one plugin.

## Relations

A relation is declared by the source type; the target type needs no
declaration.

- `target_types: []` accepts any type; a list restricts the targets.
- `multiple: false` allows one link; the default is `true`.
- `required: true` means a published entry needs at least one link under the
  relation.
- Relation names are unique within the type and cannot change while links
  use them.

The seeded `related` relation is enough for most types. Add a specific name
such as `supersedes` only when the meaning earns it.

## Renderers

A renderer turns entries into text for people and other tools. `scope:
entry` renders one entry at a time; `scope: selection` gets all selected
entries in `.entries` and writes one document.

```yaml
render:
  default: markdown
  markdown:
    scope: entry
    template: |
      # {{ .entry.title }}

      {{ .entry.content.body }}
  navi:
    scope: entry
    template: |
      % {{ join .entry.tags ", " }}
      # {{ .entry.title }}
      {{ .entry.content.command }}
```

Template data:

| Name | Scope | Holds |
| --- | --- | --- |
| `.entry` | entry | the entry record: `title`, `summary`, `slug`, `tags`, `keys`, `content`, `links` |
| `.type` | entry | the type definition |
| `.entries` | selection | the selected entries in output order |
| `.inputs` | emit | the scanner records or values that matched |
| `.format` | both | the renderer's name |

Functions are deliberately small and free of side effects: `toJSON`,
`join`, `quote`, `default`, `indent`, `upper`, `lower`, `trim`, `replace`,
`slug`, `heading` and `code`. Go's `range`, `with`, `if`, `eq` and `printf`
work as usual. There are no environment, file, network, process, reflection
or random functions. A missing map key is empty, not an error.

If a type has no `markdown` template, `knowledgebase` generates one from the title,
summary and fields in order. If it has no `text` template, it generates the
plain-text form. A new type is useful before anyone writes a template.

`knowledgebase render --type <type> --format <name>` uses a renderer. `knowledgebase render
--type <type> --json` emits records instead of the document.

## Emits

An emit projects the KNOWLEDGEBASE into another tool's record. The template owns the
whole record; `knowledgebase` adds nothing.

```yaml
emit:
  - name: finding
    kind: finding
    description: An report finding record.
    template: |
      {
        "kind": "finding",
        "title": {{ toJSON .entry.title }},
        "severity": {{ toJSON .entry.content.severity }},
        "sections": {
          "description": {{ toJSON .entry.content.description }},
          "remediation": {{ toJSON .entry.content.remediation }}
        },
        "targets": [
          {{- $first := true }}
          {{- range $in := .inputs }}
            {{- with $in.host }}
              {{- if not $first }},{{ end }}
              {{- $first = false }}
              {"host": {{ toJSON (default .fqdn .ip) }}
                {{- with $in.port }}
                  {{- if or (ne (printf "%T" .) "json.Number") (ne .Float64 0.0) }},"port": {{ . }}{{ end }}
                {{- end }}
              }
            {{- end }}
          {{- end }}
        ]
      }
```

- The output must be exactly one JSON object, no larger than 4 MiB.
- Its `kind` must equal the declaration's `kind`.
- The template receives `.inputs`, the records or values that matched. It may
  be empty; guard for that.
- `knowledgebase entry get --emit <name>` and `knowledgebase match --emit <name>` choose an emit.
  They default to `kb-entry`, never to the first emit.
- `knowledgebase type set` parses every emit template before writing, so a
  syntax error is refused at authoring time; `entry get --emit` previews it on
  a real entry.
- A failed template produces an error-level `problem` and exits 1; no partial
  record is written.
- The port guard omits zero, including numbers decoded as `json.Number`,
  whose underlying string makes `with` alone insufficient. The seeded finding
  emit also omits protocols other than `tcp` and `udp`.

There is no field-selection or output-profile contract beside `--emit`
(S15/U11). `--emit` is the whole-record escape hatch, and no named profile is
added without a real consumer that needs stable field names. If one appears,
it is a versioned projection with exact names and nesting, deterministic
output, and byte-identical online and `--offline` results; unknown profiles or
fields fail rather than being ignored, and `--emit` stays.

## Checks

```yaml
checks:
  inherit: true
  set: full
```

`inherit: true` runs the global set before the type's set. `inherit: false`
runs only the type's set. A missing set blocks apply with a configuration
problem. Structural validation always runs, whatever the binding says. See
[`checks.md`](checks.md).

## Type lifecycle

1. **Create.** The definition must parse, its keys and check set must exist,
   and its templates must parse. No entries exist yet.
2. **Edit.** Every live entry of the type is revalidated against the new
   fields, relations, renderers and emits. If any entry would break, the edit
   is refused with the affected entries named.
3. **Revise.** A successful change bumps the type revision and writes an
   audit record with before and after definitions.
4. **Delete.** Refused while live entries use the type. Deleted entries keep
   the type name in history. The CLI's `type remove` refuses the same way.

Renames are not supported in v1. Create the new type or field, migrate
entries through changes, then retire the old one.

## Generated JSON Schema

A JSON Schema 2020-12 for the type's `content` and the full `kb-entry` record
is generated from the field model for editor tooling. There is no HTTP API:
the type definition remains the source of truth. The schema cannot express
renderers, emits, checks or link semantics.

## Checklist

- [ ] The name is free, lower-case and meaningful.
- [ ] Every field has a kind and the options that kind accepts.
- [ ] Required fields are the ones every entry must carry.
- [ ] Keys are in the global registry and normalise as expected.
- [ ] The default Markdown renderer reads well before a custom one is written.
- [ ] Every emit produces one object with the declared `kind`.
- [ ] A check set exists, or the binding is deliberately empty.
- [ ] An invented entry passes validation and renders before the type is
      used for real content.
