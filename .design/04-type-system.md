# 04 — Type system

A type is how the knowledge base learns a new kind of knowledge without a
code change. This document defines what a type contains, how it is authored,
and what happens when it changes.

## A type definition

Stored as JSON, authored and exported as YAML:

```yaml
name: report-finding
title: Report finding
group: Reports
description: A reusable finding body, correlated to scanner and CVE IDs.
schema_version: 1

fields:
  - name: severity
    label: Severity
    type: enum
    values: [critical, high, medium, low, info]
    required: true
  - name: description
    label: Description
    type: markdown
    required: true
  - name: remediation
    label: Remediation
    type: markdown
    required: true
  - name: poc
    label: Proof of concept
    type: markdown
  - name: references
    label: References
    type: list
    of: string
    max: 50
  - name: cvss
    label: CVSS
    type: number
    min: 0
    max: 10

keys:
  - name: nessus.plugin_id
  - name: nuclei.template_id
  - name: cve
  - name: cwe

relations:
  - name: related
    label: Related entries
    target_types: []
    multiple: true

render:
  markdown: {template: "..."}
  text: {template: "..."}

emit:
  - name: finding
    kind: finding
    description: An report finding record.
    template: "..."

checks:
  inherit: true
  set: full
```

The type name is a lower-case slug (2–64 characters), immutable after
creation. The title, group, description, fields, relations, renderers, emits
and check binding can change; each change is audited and revalidated.

## Fields

Fields are ordered. The order drives the default renderer, the entry form and
the search body.

| Kind | Value | Use |
| --- | --- | --- |
| `string` | one line of text | Names, IDs, short values. |
| `text` | multi-line plain text | Commands, code, raw snippets. |
| `markdown` | multi-line Markdown | Report prose, notes. |
| `number` | JSON number | CVSS, ports, counts. |
| `bool` | JSON boolean | Flags. |
| `enum` | one string from a fixed list | Severity, status. |
| `list` | JSON array of strings | References, aliases. |

`list` has `of: string` in v1. There is no nested object, list of objects or
attachment field in v1; those need a type-system extension, not a workaround.

### Field options

| Option | Applies to | Meaning |
| --- | --- | --- |
| `name` | all | Lower-case `[a-z][a-z0-9_]*`, unique in the type. |
| `label` | all | Display name; defaults to a title-cased name. |
| `description` | all | Help text in the form. |
| `required` | all | The value must be present and non-empty. |
| `default` | all | Pre-filled in the admin form; not backfilled into old entries. |
| `min`, `max` | number | Inclusive bounds. |
| `min_length`, `max_length` | string, text, markdown | Character counts. |
| `values` | enum | Required non-empty list of allowed values. |
| `pattern` | string | RE2 regular expression the whole value must match. |
| `max` | list | Maximum number of items. |
| `format` | string, text | UI hint: `url`, `cwe`, `cve`, `command`, `code`, `host`. No validation beyond the field's own. |

Unknown field options are an error. Unknown content fields are an error,
except names beginning `x-`, which are preserved as arbitrary JSON.

### Reserved names

A field may not be named any of the entry's top-level members: `kind`,
`schema_version`, `id`, `type`, `slug`, `title`, `summary`, `tags`, `keys`,
`links`, `content`, `rev`, `created_at`, `updated_at`, `status`, or any name
starting `x-` that collides with a record extension.

## Keys

The `keys` block names key definitions from the global registry and says
whether the type requires one:

```yaml
keys:
  - {name: nessus.plugin_id, required: false}
  - {name: cve, required: false}
```

The registry defines extraction, normalisation and format
([06 — Correlation and matching](06-correlation-and-matching.md)). A type
cannot invent a key inline; that would make matching and admin filters
inconsistent. Key collisions across entries are warnings, not errors:
several findings can legitimately address one plugin.

## Relations

A relation is declared by the source type. The target side needs no
declaration; the admin UI shows incoming links and the target type's relation
names.

- `target_types: []` allows any type; a list restricts it.
- `multiple: false` allows one link; the default is `true`.
- `required: true` means a published entry needs at least one link under the
  relation.
- Names are unique within the type and immutable while links use them.

The seeded `related` relation allows any target. Add specific relations such
as `supersedes`, `requires` or `implements` when the semantics earn it; do
not turn every association into a relation.

## Renderers

Renderers produce human or document output:

```yaml
render:
  default: markdown
  markdown:
    scope: entry
    template: |
      # {{ .entry.title }}
      ...
  text:
    scope: entry
    template: |
      {{ .entry.title }}
      ...
  navi:
    scope: entry
    template: |
      % {{ join .entry.tags ", " }}
      # {{ .entry.title }}
      {{ .entry.content.command }}
  arsenal:
    scope: selection
    template: |
      {{ range .entries }}- name: {{ toJSON .title }}
      ...
      {{ end }}
```

`scope: entry` renders one entry at a time; `scope: selection` renders one
document over all selected entries. `markdown` and `text` are reserved names
and always exist: if no template is given, a default is generated. `json` is
a built-in format that prints `kb-entry` records and cannot be overridden.
The full template contract is in
[05 — Rendering and projections](05-rendering-and-projections.md).

## Emits

Emits turn entries into records for downstream tools:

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
          "remediation": {{ toJSON .entry.content.remediation }},
          "poc": {{ toJSON .entry.content.poc }}
        },
        "targets": [
          {{- $first := true }}
          {{- range $in := .inputs }}
            {{- with $in.host }}
              {{- $host := .name }}
              {{- with .fqdn }}{{ $host = . }}{{ end }}
              {{- if not $host }}{{ $host = .ip }}{{ end }}
              {{- with $host }}
                {{- if not $first }},{{ end }}
                {{- $first = false }}
                {"host": {{ toJSON . }}
                  {{- with $in.port }}
                    {{- if or (ne (printf "%T" .) "json.Number") (ne .Float64 0.0) }},"port": {{ . }}{{ end }}
                  {{- end }}
                  {{- with $in.protocol }}
                    {{- if eq (printf "%T" .) "string" }}
                      {{- if or (eq . "tcp") (eq . "udp") }},"protocol": {{ toJSON . }}{{ end }}
                    {{- end }}
                  {{- end }}
                }
              {{- end }}
            {{- end }}
          {{- end }}
        ]
      }
```

This example is written for raw `nessie-result` records, whose `host` is an
object; it prefers `host.fqdn`, then `host.ip`, then `host.name`. A pipeline
that flattens `host` to a string needs a small template change. The template
must produce exactly one JSON object. Its `kind` must equal the declared
`kind`. The server and client validate the JSON and its size before emitting
it. Emits receive `.inputs`, the records matched to the entry; with no inputs
(for example `knowledgebase entry get`) the array is empty. See
[05 — Rendering and projections](05-rendering-and-projections.md).
The example omits zero ports and protocols other than `tcp` and `udp`; a
`json.Number` needs an explicit zero check because its underlying string is
not empty.

## Check binding

```yaml
checks:
  inherit: true     # run the global check set first
  set: full         # then this set
```

`inherit: false` runs only the type's set. A missing set is a configuration
error shown on the type page and blocking approval of its entries, not a
silent skip. Structural validation always runs, independent of this setting.
See [08 — Checks](08-checks.md).

## Lifecycle

1. **Create.** An admin defines the type in the UI, the CLI (`type set
   <file>`), or a server import. The name must be free, fields valid,
   templates parse, keys exist, relations valid, and the check set exist. No
   entries exist yet, so no revalidation. The CLI write is a local,
   one-writer configuration write (ADR 0028).
2. **Edit.** The server validates the new definition and then checks every
   live entry of that type against it: field validation, required links,
   renderers and emits (with a representative input). If any entry fails, the
   edit is refused with a list of affected entries. A type change is never
   allowed to invalidate published data.
3. **Revise.** Every successful type change increments its revision and
   writes an audit record with the before and after definitions. Clients see
   the new definition on sync.
4. **Delete.** Refused while live entries use the type. Deleted entries keep
   their type name in history; the type can be removed once no live entry
   uses it.

Type renames and field renames are not supported in v1. A rename needs a
migration/alias design; until then, create the new type or field, migrate
entries through changes, and retire the old one.

### Breaking-change matrix

| Change | Result |
| --- | --- |
| Add an optional field | Allowed. |
| Add a required field | Refused if any entry would lack it; add it optional, fill entries, then require it. |
| Remove a field | Refused if any entry has a non-empty value; clear it first. |
| Rename a field | Refused as a rename; add the new field and migrate values. |
| Change a field's kind | Allowed only if every existing value validates and renders. |
| Add an enum value | Allowed. |
| Remove an enum value | Refused while an entry uses it. |
| Make a relation required | Refused while an entry lacks it. |
| Remove a relation | Refused while links use it. |
| Change a relation's target types | Refused while a link would become invalid. |
| Add/replace a renderer or emit | Allowed if every entry renders and every emit parses. |
| Remove a renderer | Allowed; checks or scripts using that format will report it. |
| Change the check set | Allowed; pending changes re-run checks. |
| Rename the type | Not supported. |
| Delete the type | Refused while live entries use it. |

## Authoring

The admin UI presents a form editor:

- a fields table with add, remove, reorder and per-field options;
- key checkboxes from the registry, with required flags;
- a relations table;
- renderer tabs with a template editor and a live preview against a sample
  entry;
- emit tabs with a template editor, sample inputs and a record preview;
- a check-set selector and inheritance toggle;
- an advanced YAML view of the whole definition, with schema validation and
  import/export.

The same YAML is available outside the UI through `POST /api/v1/types` and
`PUT /api/v1/types/{name}`, and in a whole-server export and import. A type
import is an admin configuration write: audited, revalidated, and refused if
it would break entries.

The solo CLI uses the same definition without a server: `type get <name>
--format yaml` exports it, `type set <file>` writes it (with `--if-rev` for an
edit), `type set --dry-run` validates every entry and template, and `type
remove` deletes an unused type. `x-*` extras are kept at every YAML level and
round-trip through the record. A local write takes the data-directory lock, so
it refuses beside a running server. Entry extras follow the same `x-*` rule
and are authored with `entry add --extra` and `entry set`/`entry unset`.

## Generated JSON Schema

`GET /api/v1/types/{name}/schema` returns a JSON Schema 2020-12 document for
the entry's `content` and the full `kb-entry` record. It is generated from the
field model for API consumers and editor tooling. It is not the source of
truth and cannot express renderers, emits, checks or link semantics.

## Why this model

- It is small enough to generate forms, default renderers and validation.
- It is expressive enough for findings, pages, commands, notes and
  correlation entries.
- It keeps arbitrary code out of types; code lives in checks.
- It makes breaking changes visible instead of silently corrupting entries.
