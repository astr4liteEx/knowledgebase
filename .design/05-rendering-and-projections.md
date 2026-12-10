# 05 — Rendering and projections

The KNOWLEDGEBASE has two output mechanisms:

- **Renderers** produce human or document output: Markdown, plain text, a navi
  cheat entry, an Arsenal YAML fragment.
- **Emits** produce records for other tools: report `finding`, report `page`, or any
  record kind a type declares.

Both are Go `text/template` templates, executed by the same shared package on
the server (previews, checks) and in the client (offline reads, `knowledgebase render`,
`knowledgebase match`). They are not arbitrary code (ADR 0009).

## Formats

A type's `render` block defines named formats. Two are reserved and always
available:

| Format | Output | Scope |
| --- | --- | --- |
| `json` | `kb-entry` records; emits are selected with `--emit` | selection |
| `markdown` | Markdown document | entry or selection, default entry |
| `text` | plain text | entry or selection, default entry |

`json` is the record view; it is what `knowledgebase entry get` prints. It cannot be
overridden by a template. `markdown` and `text` may be overridden; without a
template, the server generates a default from the fields.

Custom formats are names such as `navi`, `arsenal`, `html` or `sql`. A name is
a lower-case slug, unique within the type. The type's `default` names the
format used when `knowledgebase render` is given no `--format`; it defaults to
`markdown`.

### Entry scope

A template with `scope: entry` receives one entry and produces one document.
`knowledgebase render` with several selected entries concatenates the documents in
selection order, separated by one blank line. Each template is responsible
for its own trailing newline; the renderer normalises the final newline and
refuses empty output for a non-empty entry unless the format explicitly
allows it.

### Selection scope

A template with `scope: selection` receives all selected entries and produces
one document. Use it for formats that are a list or a file: Arsenal YAML, a
report section, a generated index. The template ranges over `.entries`.
A selection-scope format belongs to one type, so `knowledgebase render` refuses a
selection spanning types with one; entry-scope formats render each entry with
its own type and may span types.

## Template data

### Renderers

| Value | Meaning |
| --- | --- |
| `.entry` | The entry record: `id`, `type`, `slug`, `title`, `summary`, `content`, `tags`, `keys`, `links`, `rev`, timestamps. |
| `.type` | The type definition (name, title, fields, relations, …). |
| `.links` | Resolved outgoing links, keyed by relation name: `{related: [{id, slug, title, summary, type}]}`. Missing targets are absent; published data has none. |
| `.entries` | For `scope: selection`, the selected entries in order. Empty for entry scope. |
| `.format` | The format name. |
| `.now` | The render time, UTC RFC 3339. |

### Emits

| Value | Meaning |
| --- | --- |
| `.entry` | The entry being projected. |
| `.type` | Its type. |
| `.links` | Resolved outgoing links. |
| `.inputs` | All input records (JSON objects) or values (strings) grouped to this entry by `knowledgebase match`, in first-seen order. Empty for `knowledgebase entry get`. |
| `.input` | The first input, or `nil`. |
| `.now` | The render time, UTC RFC 3339. |

Input records are raw JSON objects as read, except values extracted from
plain lines, which are strings. A template must tolerate missing members with
`with` or `default`; `missingkey=zero` makes a missing map key empty rather
than an error.

## Template functions

The function set is deliberately small and side-effect free:

| Function | Result |
| --- | --- |
| `toJSON v` | JSON encoding of `v`, safe to place in JSON output. |
| `join list sep` | Join a list of strings. |
| `quote s` | Go-style quoted string (for YAML/SQL previews). |
| `default fallback v` | `v` unless empty, then `fallback`. |
| `indent n s` | Prefix every line with `n` spaces. |
| `upper s`, `lower s`, `trim s` | Case and whitespace. |
| `replace old new s` | String replacement. |
| `slug s` | Lower-case ASCII slug. |
| `heading level s` | Markdown heading, clamped to levels 1–6. |
| `code lang body` | Fenced code block in `lang`; pass an empty `lang` for none. |

No environment, file, network, process, reflection or random functions are
registered. `html/template` is not used for these outputs; the Markdown is
rendered to HTML for the admin UI with raw HTML disabled and a CSP.

## Default renderers

If a type has no `markdown` template, the default is:

```markdown
# {{ .entry.title }}

{{ .entry.summary }}

## <Field label>

<field value>

...
```

Fields are included in declaration order when non-empty. Markdown fields are
inserted as written; text and string fields are inserted in fenced blocks
when they look like code or commands, else as prose. Lists become bullet
lists. Links are listed with their titles and slugs under
`## Related`.

The default `text` renderer is the same content without Markdown syntax:
title, summary, labels and values separated by blank lines.

Defaults exist so a new type is useful immediately and so checks always have
a Markdown view. A type can replace either template.

## Emits in detail

An emit declaration:

```yaml
emit:
  - name: finding
    kind: finding
    description: An report finding record.
    template: "..."
```

- `name` is unique within the type and is what `--emit` names.
- `kind` is the record kind the template must produce. The template owns the
  entire record; knowledgebase adds nothing.
- The output must parse as exactly one JSON object, must be no larger than
  4 MiB, and must have `kind` equal to the declaration. Unknown members are
  kept.
- If the template fails, produces invalid JSON, or has the wrong kind, the
  command emits an error-level `problem` and exits 1. It never emits a
  partial record.
- A type may define several emits (for example `finding` and a future
  `ticket`); `--emit` chooses one. `knowledgebase entry get` and `knowledgebase match` default to
  `kb-entry`; they do not silently use the first emit.
- An entry may be projected with empty `.inputs`; a template that needs a
  host must guard itself. The seeded finding emit omits targets when no input
  has a host.

### Seeded `report-finding` emit

The important projection maps the KNOWLEDGEBASE's fields to report's `finding` record:

```json
{
  "kind": "finding",
  "title": "Reflected cross-site scripting",
  "severity": "high",
  "sections": {
    "description": "...",
    "remediation": "...",
    "poc": "..."
  },
  "targets": [
    {"host": "app.example.test", "port": 443, "protocol": "tcp"}
  ],
  "x-kb": {"id": "kb_01...", "slug": "reflected-xss"}
}
```

report accepts the `finding` kind, fills scope with `report scope match`, and writes
the report. The `x-kb` member is preserved by report and lets a later tool trace
the finding to its template.

The `report-page` type emits a `page` record with `title` and `body`.

## Selection examples

### navi

`command` type, `navi` format, `scope: entry`:

```text
% git, version-control
# Show the current branch
git branch --show-current
```

Selecting all git entries and rendering `navi` concatenates them into one
cheat file.

### Arsenal

`command` type, `arsenal` format, `scope: selection`:

```yaml
- name: Show the current branch
  description: Print the checked-out branch.
  command: git branch --show-current
  tags: [git, version-control]
```

The template ranges over `.entries`; `knowledgebase render --type command --format
arsenal` writes one YAML document. `knowledgebase render --json` on a non-json format
emits one `kb-render` record per entry for entry scope, and one record for a
selection document, named by its first entry; `--out` writes either the
document or the records atomically, and nothing if a render fails.

## Determinism

- Entries are selected in a stable order: the order the command names them,
  else type then slug, else search rank with slug as a tie-break.
- Tags are sorted; keys are sorted by name and value; links by relation then
  target ID.
- `.now` is the only non-deterministic value; formats that include it are
  documented as such. Tests pass a fixed clock.
- Map iteration in templates follows Go's sorted-key behaviour for maps; if a
  type needs another order, it uses a list (field order, links, tags).

## Safety and limits

- Execution has a 2-second deadline and a 4 MiB output cap per document.
- Templates are parsed and checked when a type is saved; a syntax error
  refuses the type.
- A type change that makes an existing entry fail to render is refused.
- The client executes templates from the server. Templates cannot read the
  client's environment, files or tokens; only the data passed in.
- Emit output is parsed and kind-checked before it reaches stdout.
- Markdown is rendered to HTML only in the admin UI, with raw HTML off,
  dangerous link schemes blocked and a restrictive CSP.

## Testing

- Golden tests for default Markdown/text and for each seeded type's formats.
- Golden tests for the `finding` and `page` emits, validated against report's
  schemas where available.
- Template error tests: missing field, wrong kind, oversized output, timeout,
  invalid JSON.
- Fuzz the entry content through the default renderer and the finding emit to
  ensure no panic.
- Determinism test: render twice with a fixed clock and compare bytes.
