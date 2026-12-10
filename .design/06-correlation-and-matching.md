# 06 — Correlation and matching

The KNOWLEDGEBASE does not know about Nessus, nuclei, nmap or report. Correlation is a
generic idea: entries carry external **keys**, and `knowledgebase match` turns a stream of
records or values into the entries those keys point at.

## Key definitions

A key definition is global:

```yaml
name: nessus.plugin_id
title: Nessus plugin ID
description: The pluginID of a Nessus ReportItem.
input: plugin_id
normalize: trim
pattern: '^[0-9]+$'
```

| Member | Meaning |
| --- | --- |
| `name` | Dotted lower-case namespace, immutable. Prefix with the source: `nessus.`, `nuclei.`, `cve`, `cwe`, `mitre.attack_id`. |
| `input` | Dot path into a JSON input record, e.g. `plugin_id`, `host.name`, `template-id`. Optional; without it, a bare value is used. |
| `normalize` | `trim` (default), `lower`, `upper`, or `none`. Applied before storage and matching. |
| `pattern` | Optional RE2 pattern the normalised value must fully match. |
| `description` | Admin UI help. |

A type declares which keys it may carry and whether one value is required:

```yaml
keys:
  - {name: nessus.plugin_id, required: false}
  - {name: cve, required: false}
```

An entry stores `keys` as a map of key name to a sorted array of normalised
strings. One entry can carry several values for a key; several entries can
carry the same value. The relationship is deliberately many-to-many: one
Nessus plugin can point at more than one finding template, and one template
can cover several plugin IDs. An entry may carry up to 10,000 values per key
definition, including `nessus.plugin_id`; each value may be up to 200
characters. See [ADR 0020](../docs/adr/0020-key-value-limit.md).

The seeds are:

| Key | Input path | Normalisation | Pattern |
| --- | --- | --- | --- |
| `nessus.plugin_id` | `plugin_id` | trim | `^[0-9]+$` |
| `nuclei.template_id` | `template-id` | trim | `^[a-z0-9][a-z0-9._-]*$` |
| `cve` | `cve` | upper | `^CVE-[0-9]{4}-[0-9]{4,}$` |
| `cwe` | `cwe` | upper | `^CWE-[0-9]+$` |
| `mitre.attack_id` | `technique_id` | upper | `^T[0-9]{4}(\\.[0-9]{3})?$` |

Admins can add keys without a code change. A key used by entries cannot be
deleted until those entries and types stop using it.

## Input forms

`knowledgebase match` accepts files or stdin. Input is detected per the house rules:

- The first non-blank byte of each source's first data line `{` means JSON
  Lines records. Upstream `problem` records do not determine the input mode.
- Otherwise each non-blank line is a value. Each file is detected on its own;
  `--input records|values` overrides it for every source.
- A line that is a complete JSON scalar (a string, number or boolean) is
  decoded as that scalar; this makes `jq .plugin_id` work without `-r`.
- A file name or extension does not change the detection.

A malformed JSON line is a `problem` (rule `input`), skipped, and the run
exits 1 at the end. Upstream `problem` records are passed on unchanged after
the results, not matched or counted as knowledgebase's own errors (ADR 0025). Other
records are read as data; knowledgebase does not require a particular `kind`, because
scanner tools own their own kinds.

An `observation` record chooses its own key from `scanner`; see the shared
`observation` kind in `chainkit/docs/protocol.md`. The mapping is fixed in knowledgebase:

| `scanner` | Key | Value member |
| --- | --- | --- |
| `nessus` | `nessus.plugin_id` | `check_id` |
| `nuclei` | `nuclei.template_id` | `check_id` |

For an observation, `--key` may be left out; if given, it must name the key
the scanner uses, or the record is a `key` problem. `--input-field` still
overrides `check_id`, as an escape hatch for a hand-written stream. A record
of another kind needs `--key`, and so do bare values. Records from several
scanners may be mixed in one run: each key is looked up separately and an
entry matches only through its own key. An unknown scanner is a `key` problem
and exit 1; a missing or empty `scanner` is skipped with a warning.

## The algorithm

`knowledgebase match [--key <key>] --type <type> [--emit <name>]`:

1. Parse flags and resolve the type, and the key definition when `--key` is
   given (online or from the cache). `--type` is always required. There is no
   guessing a key from its name; an observation's key comes from its
   `scanner`.
2. Read inputs. Set upstream `problem` records aside unchanged, even in
   values mode. For each `observation`, choose the key as in Input forms and
   extract `check_id`; for each other JSON record, extract the value at the
   key's `input` path (or the member named by `--input-field`). For each bare
   value, use the line (or the scalar a JSON scalar line decodes to) itself.
   The path must resolve to a scalar in v1; an array is a `key` problem with a
   hint to explode it with jq first, not a silent set of matches. A record
   with no value at the path is skipped with an empty-value warning. A key
   with no `input` used on records needs `--input-field`.
3. Normalise with the key definition. An invalid value (pattern mismatch) is
   a `problem` with rule `key`, skipped, and makes the exit 1. Empty values
   are skipped with a warning problem, not an error.
4. Group inputs by normalised value, preserving first-seen order. Identical
   records are kept (the emit may care about duplicates); use `--dedupe` to
   collapse byte-identical data lines, not upstream problems.
5. Look up every distinct value in one batch per key:
   - online: `POST /api/v1/lookup` with the key, values and type; the server
     returns published entries only;
   - offline: one SQLite query per key over the cache.
6. Filter to entries of the requested type. In both modes, merge the client's
   own pending overlay from the local cache (unless `--published-only`).
   Pending entries are marked in the record they produce
   (`"status":"pending"`) and named on stderr.
7. For each entry, collect every input group whose value appears in the
   entry's keys. This is how a finding covering ten plugin IDs gets all ten
   records.
8. Emit one record per entry, in first-seen input order then entry slug:
   - `--emit kb-entry` (default): the entry record, with a `matched` member
     listing the key values and a `pending` flag where relevant.
   - `--emit <type emit>`: the emit template with `.entry`, `.inputs` and
     `.input`.
9. Emit the upstream and kb-generated problems after the good records, then
   exit according to knowledgebase's own result.

The algorithm is deterministic for a given server state and input order.

## Multiple matches and multiple inputs

- One key value may map to several entries. All are emitted; the order is by
  slug within the value group.
- One entry may match several values. It is emitted once, with all matching
  inputs in `.inputs`.
- A value may appear several times in the input. Each occurrence is in
  `.inputs` unless `--dedupe` collapses exact duplicates.
- A type may have other keys; `knowledgebase match` only uses the requested key.

`knowledgebase match` does not pass its input data records through: it is a converter
whose output is entries, not the scanner stream. Upstream `problem` records
are the exception and pass through unchanged. If a downstream tool needs the
data records as well, run it separately.

## Missing keys

Scanner output contains plenty of plugins with no KNOWLEDGEBASE entry. The default is
quiet:

- Values with no entry are skipped.
- At the end, if any were skipped, knowledgebase prints one stderr summary:
  `knowledgebase: 37 values had no entry`.
- `--report-missing` emits one warning `problem` per missing value (rule
  `no-entry`), after the good records.
- `--require-all` makes any missing value an error-level problem and exits 1.
- `--quiet` suppresses the summary, the missing warnings and the pending
  warning, but not errors.

Warnings do not change the exit code unless `--strict` is given. report writers
stop only on error-level problems, so the default pipeline continues when the
KNOWLEDGEBASE is incomplete.

## The exact pipeline

Full records preserve host and port context:

```sh
set -o pipefail
nessie results --min-severity low scan.nessus \
  | knowledgebase match --key nessus.plugin_id --type report-finding --emit finding \
  | report scope match --drop-out-of-scope \
  | report finding add
```

The seeded finding emit builds:

- `title` and `severity` from the entry;
- `sections` from the Markdown fields;
- `targets` from each matched input's `host` object (`host.fqdn`, else
  `host.ip`, else `host.name`), `port` and `protocol`.

The emit is written for raw `nessie-result` records, where `host` is an
object. A pipeline that flattens `host` with jq needs a one-line template
change; the full-record pipeline below is the supported one.

Bare IDs work but carry no context:

```sh
nessie results --min-severity low scan.nessus | jq .plugin_id \
  | knowledgebase match --key nessus.plugin_id --type report-finding --emit finding \
  | report finding add
```

This produces finding templates with empty `targets`; report validation will
complain until targets are added. It is useful for extracting the prose, not
for a finished report.

Grouped `nessie items` records can also be matched: the plugin ID is
top-level, but hosts are in `.hosts`. A template must range over them. The
seeded emit is written for `nessie results` (one host per record); a starter
`kb-nessie` extension can handle items if that shape becomes common. Do not
add Nessie-specific code to the core.

## The lookup API

One batch request per `knowledgebase match` invocation:

```json
POST /api/v1/lookup
{"key":"nessus.plugin_id","type":"report-finding","values":["12345","67890"]}
```

Response:

```json
{"matches":[{"value":"12345","entries":[<kb-entry>, ...]}, ...]}
```

Unknown values return an empty `entries` array. The server caps values per
request at 10,000; the client chunks larger streams. The response excludes
other authors' pending entries. `type` is optional in the API but required by
the CLI. A response repeats each entry for every value it matches; a large
batch can exceed the client's 256 MiB response cap, especially for an entry
with many key values. Splitting the input into smaller batches emits a finding
per batch.

## Output ordering and identity

- Input groups are ordered by first occurrence.
- Entries within a group are ordered by slug.
- An entry that matches an earlier group is not emitted again later; its
  `.inputs` already includes all groups.
- Records are one complete line each, with LF endings.
- `knowledgebase match` never merges duplicate records produced by the emit; if two
  entries emit the same finding, both are emitted. Deduplicate downstream
  with jq or fix the keys.
- `.inputs` holds the raw JSON objects for records and strings for values;
  a value line that is a JSON scalar contributes its decoded text.
- Upstream `problem` lines follow the good records in input order, with their
  bytes unchanged apart from the line ending. `--dedupe` and `--quiet` do not
  discard them.

## Errors and exit codes

| Situation | Result |
| --- | --- |
| Unknown key or type | `problem` rule `exists`, exit 1. |
| No entry for a value | Skip; summary; `--require-all` makes it an error. |
| Invalid key value | `problem` rule `key`, skip, exit 1. |
| Malformed input line | `problem` rule `input`, skip, exit 1. |
| Upstream `problem` | Pass it on unchanged; the exit code reflects knowledgebase's own result, even with `--strict`. |
| Emit template error / wrong kind | `problem` rule `render`, exit 1, no partial record. |
| Server unreachable and no `--offline` | stderr line, exit 3. |
| Bad flags | usage, exit 2. |

## Performance

- Lookup is batched; never one HTTP request per scanner record.
- Grouping is O(n) in input records; lines are capped at 16 MiB and there
  can be at most 100,000 distinct values per run. There is no total input
  size cap.
- Matching without an emit does not retain the input records. For an emit,
  knowledgebase retains only members it can prove the template needs; templates that
  inspect whole inputs or use dynamic access retain complete records.
- The cache path uses an index on `(key_name, value, entry_id)`.
- Emitting is O(entries × inputs for that entry); the template sees only its
  own inputs, not the whole stream.

## Testing

- Fixture `nessus-result` records with two hosts, three plugin IDs, one
  missing and one duplicate, all on documentation addresses and
  `example.test` names.
- Golden `knowledgebase match` output for `--emit kb-entry` and `--emit finding`, and
  the same pipeline validated with report in a temporary report when report is on
  `PATH`.
- A malformed line, a missing key, `--report-missing`, `--require-all`.
- Offline and online results identical for the same cache state.
- One entry with two keys matching two input groups.
- A type with two entries for one key; both emitted once.
- A 10,001-value stream is chunked without dropping matches.
- Observation records from two scanners with the same `check_id` reach
  different keys and entries; a mismatched explicit key, an unknown scanner
  and a missing `check_id` each produce their documented problem.
