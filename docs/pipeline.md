# Scanner pipeline and rendering

> **Solo core (02.3).** `knowledgebase` reads the local database directly.
> `--offline`, `knowledgebase sync` and the server-only examples below are
> historical; step 02.7 removes the remaining lifecycle/provider docs. See
> `docs/solo-migration.md`.
`knowledgebase` sits between scanner output and the tools that write reports. The
pipeline is deliberately small:

```text
scanner results ──> knowledgebase match ──> report finding add ──> report
                       │
                       └── knowledgebase render ──> navi / Arsenal / other documents
```

The scanner's job is to produce records. `knowledgebase` maps their keys to reusable
entries and projects each entry into the target tool's kind. It never parses a
Nessus file itself; [scanparse](https://github.com/astr4liteEx/scanparse) and
`report-parse-scan` do that.

## Keys

A key definition lives in the global registry and names the JSON member to
read:

```yaml
name: nessus.plugin_id
title: Nessus plugin ID
description: The pluginID of a Nessus ReportItem.
input: plugin_id
normalize: trim
pattern: '^[0-9]+$'
```

The seeded keys are `nessus.plugin_id`, `nuclei.template_id`, `cve`, `cwe`,
`mitre.attack_id` and `finding`. An entry lists the values it carries:

```json
{"kind":"kb-entry","type":"report-finding","slug":"reflected-xss",
 "keys":{"nessus.plugin_id":["11219"],"cve":["CVE-2024-0001"]}, ...}
```

An entry can carry up to 10,000 values per key definition, so one finding can
cover many Nessus plugins. The limit applies to all key definitions; each
value is limited to 200 characters. Other request and change size limits
still apply. A lookup response repeats the entry for each matching value; a
very large number of matches to the same entry can exceed the client's
256 MiB response limit. If this happens, match smaller input batches; each
batch emits its own finding.

`knowledgebase match` reads the key's `input` member from each record, normalises it
(`trim`, `upper`, or the key's own rule), checks the pattern, and looks up
every published entry carrying that value. A value with no entry is quiet by
default and summarised once on stderr.

A shared `observation` record carries its key implicitly. `knowledgebase match` chooses
the key from `scanner` and reads `check_id`, so `--key` is left out:

| `scanner` | Key |
| --- | --- |
| `nessus` | `nessus.plugin_id` |
| `nuclei` | `nuclei.template_id` |

This keeps the pipeline scanner-neutral: one invocation reads observations
from several scanners and matches each through its own key. A record of
another kind still needs `--key`; if `--key` is given with observations it
must agree with the scanner.

## Input

Records are JSON Lines. A bare value is also accepted, one per line; the first
non-blank data line decides (`{` means records). Upstream `problem` records
do not determine the mode. `--input records|values` overrides the detection,
and `--input-field <path>` replaces the key's `input` path.

A Nessus result from scanparse looks like:

```json
{"kind":"nessus-result","plugin_id":11219,"host":{"fqdn":"app.example.test","ip":"192.0.2.10"},"port":443,"protocol":"tcp"}
```

The fixture in [`nessus-results.jsonl`](nessus-results.jsonl) uses
documentation addresses only:

```json
{"kind":"nessus-result","plugin_id":11219,"host":{"fqdn":"app.example.test","ip":"192.0.2.10"},"port":443,"protocol":"tcp"}
{"kind":"nessus-result","plugin_id":11219,"host":{"fqdn":"app2.example.test","ip":"192.0.2.11"},"port":443,"protocol":"tcp"}
{"kind":"nessus-result","plugin_id":57608,"host":{"name":"dc.example.test","ip":"192.0.2.20"},"port":445,"protocol":"tcp"}
{"kind":"nessus-result","plugin_id":104743,"host":{"fqdn":"web.example.test","ip":"192.0.2.30"},"port":443,"protocol":"tcp"}
{"kind":"nessus-result","plugin_id":99999,"host":{"fqdn":"stale.example.test","ip":"192.0.2.99"},"port":443,"protocol":"tcp"}
```

A scanner-neutral observation for the same finding looks like this:

```json
{"kind":"observation","schema_version":1,"scanner":"nessus","check_id":"11219","title":"Invented check","target":{"host":"app.example.test","ip":"192.0.2.10","port":443,"protocol":"tcp"}}
```

See chainkit's `docs/protocol.md` for the shared kind. The `check_id` is
always a string. `--input-field` overrides it for a hand-written stream.

## Matching

```sh
knowledgebase match --key nessus.plugin_id --type report-finding \
  --emit finding docs/nessus-results.jsonl

# Observations choose their own key; no --key is needed.
knowledgebase match --type report-finding --emit finding observations.jsonl
```

The command groups the input by normalised value, then emits each matching
entry once. With `--emit finding`, the type's template receives every input
that matched the entry in `.inputs`, in first-seen order, so repeated plugin
IDs become one finding with several targets:

```json
{"kind":"finding","title":"Reflected cross-site scripting","severity":"high",
 "sections":{"description":"…","remediation":"…"},
 "targets":[
   {"host":"app.example.test","port":443,"protocol":"tcp"},
   {"host":"app2.example.test","port":443,"protocol":"tcp"}
 ],
 "x-kb":{"id":"kb_...","slug":"reflected-xss"}}
```

Useful flags:

| Flag | Effect |
| --- | --- |
| `--key <key>` | Match this key; required for records other than observations and for bare values |
| `--emit <name>` | Project with a type emit; the default is the `kb-entry` record plus a `matched` member |
| `--dedupe` | Drop byte-identical data lines before grouping; keep every upstream problem |
| `--report-missing` | One warning per value with no entry |
| `--require-all` | A missing value becomes an error and exit 1 |
| `--quiet` | No missing-value summary or warnings; errors remain |
| `--published-only` | Leave your own pending entries out |
| `--offline` | Match against the cache, after `knowledgebase sync` |

Pending entries are included by default and marked with one warning, so a
proposal can be tested before approval. A bare-value input still matches, but
the emit gets no host or port; pipe full records when the target matters.

Upstream `problem` records pass through unchanged after the findings, including
in values mode and under `--dedupe`, `--quiet` or `--strict`. They are not
matched. `knowledgebase match` exits by its own result, so an upstream error alone does not
make it exit 1; a downstream writer can still see the error and refuse to
change the report. Exit 0 also permits values with no entry. Test the records
with `jq`; use `--require-all` only when every value must be known.

## report

`report finding add` reads finding records on stdin and writes one file per
finding, inside a report folder created by `report new`:

```sh
knowledgebase match --key nessus.plugin_id --type report-finding --emit finding --dedupe \
  results.jsonl > findings.jsonl &&
  report scope match < findings.jsonl > findings-scoped.jsonl &&
  report finding add < findings-scoped.jsonl
```

Staging each step prevents a failed match from importing a partial stream.
The seeded emit's nested `x-kb` provenance is passed through unchanged. Use
an report version that accepts nested extra members; report v0.2.0 does not. Protect
these files as report content. If using a shell pipeline instead, set
`set -o pipefail` to make failures visible; it does not undo a partial import.
`report scope match` maps hosts to the report's scope; unresolved targets can
cause the final import to be refused.

The seeded `report-finding` emit maps `description`, `remediation` and `poc`
into report's sections and builds targets from each input's host and port. It
omits port zero and protocols other than `tcp` and `udp`. Seeding only adds
missing types: an existing server keeps its saved `report-finding` definition.
An admin must update its finding and table emits and its `finding` key in
**Admin → Types** using
[`seed/types/report-finding.yaml`](../seed/types/report-finding.yaml), preserving
any local customisations. The server seeds the missing `finding` key itself,
and clients using the cache must sync afterwards.
A type can define other emits, for example `page` for report-level prose:

```sh
knowledgebase entry get --type report-page --emit page > pages.jsonl &&
  report page add < pages.jsonl
```

### Report table

`inventory summary` prints one `inventory-summary` record per verified table
row. The `finding` key selects one of four seeded `report-finding` entries,
one per report finding:

| Value | Entry |
| --- | --- |
| `software` | Outdated or unsupported software |
| `operating-system` | Outdated or unsupported operating systems |
| `network-device` | Outdated or unsupported network devices |
| `hardware` | Other outdated or unsupported hardware |

The `table` emit writes each summary record as one table row and collects its
affected assets into report targets:

```sh
inventory summary |
  knowledgebase match --type report-finding --emit table --require-all |
  report scope match |
  report finding add
```

An `inventory-summary` record chooses the `finding` key itself, so `--key`
is optional and must name `finding` if given. It is an error to force another
key on one.

The table is the user's six columns: Software, Version, CVEs, Unsupported,
EoL Date and Affected assets. It sits in its own report section, **Outdated and
unsupported**; the entry's description and remediation hold the standing
text. A rerun can replace only that section, leaving hand-written text in
other sections alone:

```sh
inventory summary |
  knowledgebase match --type report-finding --emit table --require-all |
  jq -r 'select(.title == "Outdated or unsupported software") |
    .sections["Outdated and unsupported"]' > table.md
report finding set F-001 "sections.Outdated and unsupported" < table.md
```

The emit reads the summary row's `product` (or `software` or `name`),
`version`, `cves`, `unsupported`, `support.ends` (or `eol`, `eol_date` or
`ends`), and `targets` (or `assets` or `affected_assets`). A target may be a
host string or an object with `hostname`, `host`, `fqdn`, `name`, `ip`,
`address`, `ips`, `asset_id` or `id`, plus optional `port` and `protocol`.
An unknown `finding` value is a key problem. `--require-all` makes a missing
entry an error. `knowledgebase match` passes upstream `problem` records through
unchanged, and `report finding add` refuses the whole batch when one is present.
A summary row whose `targets` is not a list fails its emit as a whole; no
partial finding is written.

CVEs match the product and version. Verifying a version does not verify its
CVEs, and the seeded standing text says so. `--offline` matches the cache
after `knowledgebase sync`; the summary itself needs no network.

The seeded `report-finding` type accepts one invented entry per category to try the flow.
Replace their titles and standing text with the project's wording before the
report is used for real work.

## Rendering

`knowledgebase render` turns selected entries into a document with a type's renderer:

```sh
knowledgebase render --type command --format navi > commands.cheat
knowledgebase render --type command --tag git --format arsenal --out git.yml
knowledgebase render --type report-finding --format markdown
```

Selection follows the command's arguments, then `--type`, `--tag`,
`--query` and `--key` filters. Entry-scope renderers concatenate one document
per entry; selection-scope renderers receive every entry in `.entries` and
write one document. `--out` writes atomically; a render failure writes
nothing. `--json` emits `kb-render` records instead of the document.

The seeded `command` type renders navi entries:

```text
% git, version-control
# Show the current branch
git branch --show-current
```

and an Arsenal selection:

```yaml
- name: Show the current branch
  description: Print the checked-out branch.
  command: git branch --show-current
  tags: [git, version-control]
```

## A complete local pipeline

```sh
set -euo pipefail

knowledgebase server login --url http://127.0.0.1:8080 --token-file ~/.config/knowledgebase/admin.token
knowledgebase sync

# Scanner results to findings, in a report folder.
knowledgebase match --key nessus.plugin_id --type report-finding --emit finding --dedupe \
  docs/nessus-results.jsonl > findings.jsonl
report scope match < findings.jsonl > findings-scoped.jsonl
report finding add < findings-scoped.jsonl

# Reusable cheat sheets.
knowledgebase render --type command --format navi > commands.cheat
knowledgebase render --type command --format arsenal --out commands.yml

# Report prose.
knowledgebase entry get --type report-page --emit page > pages.jsonl
report page add < pages.jsonl
```

The example runs against a local server with invented data.

## Safety

- Fixtures use documentation addresses (`192.0.2.0/24`, `198.51.100.0/24`,
  `2001:db8::/32`) and `example.test` names. Never commit a real scan or a
  client report.
- `knowledgebase` treats scanner records as untrusted data. `match` accepts any total
  input size, caps each line at 16 MiB and each run at 100,000 distinct
  values, validates key values against the registry, and never executes a
  scanner. An oversized line is reported and skipped; later lines are read.
- A record's unknown members are preserved, so an upstream scanner field is
  not lost between `knowledgebase` and the next tool.
