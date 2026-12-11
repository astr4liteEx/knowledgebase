# 10 — CLI

`knowledgebase` follows the house CLI conventions
([cli-tools](../../../conventions/cli-tools.md)). This document is the command
and behaviour contract; chainkit's shared cli generates the help text,
`--describe` and completion from the cobra entries built from one command
table.

## Grammar

```text
knowledgebase <noun> <action> [flags] [args]
```

Nouns are singular. The actions are `get`, `add`, `set`, `unset`, `remove`,
plus the read-only or administrative actions each noun needs. Bare `knowledgebase`
prints usage to stderr and exits 2. An unknown command that is not an
extension exits 2 with a hint.

## Global flags

| Flag | Meaning |
| --- | --- |
| `--config <file>` | Settings file laid over the user's. |
| `--data <dir>` | Local data directory for the solo database, over `data.dir`. |
| `--server <url>` | Server URL, over the configured one. |
| `--token-file <file>` | Token file, over the configured one. |
| `--cookie-file <file>` | Proxy Cookie header file, over the configured one. |
| `--offline` | Read from the cache only; never contact the server. |
| `--json` | JSON Lines on stdout even on a terminal. |
| `--strict` | Warnings make the exit code 1. |
| `--help`, `-h` | Usage on stdout; exit 0. |
| `--describe` | One JSON line describing the command; exit 0 within 2 s. |

`--version` and `version` print the version. `NO_COLOR` and `TERM=dumb`
disable colour; piping never styles output. `--` ends flags.

## Commands

### `knowledgebase entry`

| Command | Summary | Reads | Emits |
| --- | --- | --- | --- |
| `knowledgebase entry get [<id\|slug>...]` | Read entries | server/cache | `kb-entry` or `--emit` records |
| `knowledgebase entry pick` | Choose one or several entries interactively, or print IDs | local database | `kb-entry`, `--emit` record or IDs |
| `knowledgebase entry add [<file>...]` | Propose new entries | records or flags | `kb-change` |
| `knowledgebase entry set <id> [<path> <value>...]` | Propose changes to one entry | server + flags/stdin | `kb-change` |
| `knowledgebase entry unset <id> <path>...` | Propose removing fields/tags/keys/links | server + flags | `kb-change` |
| `knowledgebase entry remove <id>...` | Propose removing entries | server + flags | `kb-change` |
| `knowledgebase entry history <id>` | List an entry's revisions | server | `kb-revision` |
| `knowledgebase entry revert <id> <rev>` | Propose a revert to a revision (admin) | server + flags | `kb-change` |

#### `entry get`

```text
knowledgebase entry get [<id|slug>...] [--type <t>]... [--tag <tag>]... [--all-tags]
             [--key <name>=<value>]... [--query <text>] [--status pending]
             [--include-pending|--published-only] [--limit N]
             [--sort type|title|updated] [--emit <name>]
```

- No IDs and no filters: every published entry, paginated internally.
- IDs and slugs may be mixed, and come out in the order named, each once. An
  unknown ID is a problem (`exists` online, `not-synced` offline), exit 1;
  the others still come out. Naming entries and selecting them with filters
  in one command is a usage error.
- `--type` is repeatable and ORs. `--tag` is repeatable and ORs; `--all-tags`
  ANDs the listed tags. Tags are normalised as the server stores them.
- `--key name=value` filters exact values; repeatable. Values of one key OR
  together and different keys AND, as facets do.
- `--query` is full-text search; it uses the server or the cache in
  `--offline` mode, with the server's index text and query, so both find the
  same entries.
- `--sort` is `type` (then slug; the default), `title` (ignoring ASCII case)
  or `updated` (newest first); `--limit N` stops after N.
- Own pending entries are included and marked unless `--published-only`;
  one warning names them, so a pipeline author knows. `--status pending`
  shows only them and silences the warning. `--status pending` with
  `--published-only` (or `--include-pending` with `--published-only`) is a
  usage error. A pending remove is hidden from an ordinary read and shown by
  `--status pending`.
- `--emit` chooses a type emit; the default is the `defaults.emit` setting,
  itself `kb-entry`, the record. An entry whose type has no such emit is a
  `render` problem, and the others still come out.
- On a TTY with one entry, a detail view (rendered Markdown, tags, keys,
  links by slug); with several, a table. `--table` forces the table; `--json`
  records.
- Problems about a read name where knowledgebase looked as their path: the server's URL,
  or with `--offline` the cache file.

#### `entry pick`

```text
knowledgebase entry pick [--type <t>]... [--tag <tag>]... [--all-tags]
              [--key <name>=<value>]... [--query <text>] [--sort type|title|updated]
              [--limit N] [--emit <name>] [--multi] [--ids]
```

- Reads and filters the same local selection as `entry get`. It accepts no
  positional entry names.
- On a terminal it opens the embedded go-fuzzyfinder UI (`Find`, or
  `FindMulti` with `--multi`) with a preview of the focused entry's type,
  slug, title, status, keys, tags and rendered Markdown. A terminal library
  that cannot start falls back to the line menu: ten entries per page, `/words`
  filters by ID, type, slug, title, summary, tag or key, `/` clears it, `n`
  and `p` page, `v <n>` previews, a number chooses in single mode and toggles
  in `--multi`, `a` marks every match, `c` clears, and `q` cancels. The picker
  is one seam; `KNOWLEDGEBASE_PICKER=line` or `=fuzzy` selects it.
- Requires terminal stdin and stderr, except with `--ids`: off a terminal,
  `--ids` makes the filters the selection and prints one ID per line without
  reading a menu. On a terminal, `--ids` prints the chosen IDs. `--multi`
  selects several in list order and an empty line confirms. `--ids` and
  `--emit` cannot be combined.
- The menu and preview go to stderr; stdout is the selected record, emit or
  IDs, a detail/table on a terminal and JSON Lines when piped or `--json`.
  Only the selected pending entries produce a pending warning.
- With `--emit`, entries whose type lacks that emit are shown as unselectable
  in the count and left out before the menu, so a multi selection cannot
  write a partial result. Cancellation, EOF or no entries exits 1 without
  output; missing terminal streams are a usage error that names `--ids`.

#### `entry add`

```text
knowledgebase entry add [<file>...] [--type <t>] [--title ...] [--slug ...] [--summary ...]
             [--tag ...] [--key name=value]... [--field name=value]...
             [--field-file name=path]... [--message ...] [--dry-run]
             [--force --reason <text>] [--wait]
```

- With files or piped stdin, reads `kb-entry` records; all go in one change.
  A record may omit its ID and slug: knowledgebase generates the ID and derives the slug
  from the title. The server sets revisions and timestamps on apply.
- With flags (or no records and no input), creates one entry from them;
  `--type` and `--title` are required. Several `--field` values for one list
  field make its list; a scalar field takes one. `--field-file` reads a
  Markdown/text field from a file; `--field name=-` is not allowed (stdin is
  reserved for records). Mixing files or piped records with the entry flags
  is a usage error.
- `--slug` defaults to a slug of the title; the server refuses a collision.
- The client generates `kb_<ulid>` IDs and one `chg_<ulid>` for the change.
- `--dry-run` validates against the cached type and prints the `kb-change` it
  would send, with every op and base revision; on a terminal the detail view
  shows the diff. Nothing is sent. Offline only a draft works.
- `--message` is the change message; without it knowledgebase writes a summary such as
  `Add <slug>` or `Update <slug>`.
- `--wait` waits for checks and prints the final change. Ready and applied
  exit 0; blocked, failed, rejected, withdrawn and stale exit 1, and a wait
  that runs out exits 3.
- `--force` requires the `force` scope and a mandatory `--reason`; it applies
  immediately after structural validation. The scope is checked before
  anything is submitted. Because it applies at once, it refuses `--wait` and
  `--dry-run`; a dry run without `--force` still checks the structure.

#### `entry set`

```text
knowledgebase entry set [flags] <id> [<path> <value>...]
```

- Flags go before the ID. Everything after the ID is one path and its value,
  or a lone path whose value comes from stdin (like report's `set`). One path per
  invocation; several values make a list for a list field.
- Paths: `title`, `summary`, `tags`, `keys.<name>`, `content.<field>`,
  `links.<relation>`. `slug`, `id`, `type` and `rev` are refused with the
  path grammar (exit 2). An unknown field, key, relation or tag is a problem
  with its structural rule (exit 1).
- `--link <relation>=<target>` adds a link; `--unlink <relation>=<target>`
  removes one; repeatable. `--links <relation>=<target,...>` replaces a
  relation's links. A target is an entry ID or slug; the client resolves a
  slug to its ID before building the change, and a missing target is a `link`
  problem.
- Multiple values after a path make a list for list fields; for scalar fields
  it is a usage error.
- `--if-rev <rev>` refuses if the entry moved. Without it, the revision read
  for the edit is the base.
- The client's own pending edit is the view it edits, but the published
  entry is the base: the submitted `set` carries the published `before` and
  the view with the new value as `after`. A pending add cannot be edited by
  `set` (withdraw it first), and a pending remove is refused.
- `--dry-run` prints the change it would send, with the diff on a terminal;
  `--message`, `--wait`, `--force --reason <text>` and the dry-run/offline
  rules are as for `add`.
- A stale base is a `rev` problem, exit 1; sync and retry.

#### `entry unset`

Removes optional fields, tags, keys or links:

```text
knowledgebase entry unset [flags] <id> <path>...
```

`content.<field>` clears an optional field; a required field refuses.
`tags` clears all tags; to remove one tag, set the remaining list with
`entry set <id> tags`. `keys.<name>` clears one key; `links.<relation>`
clears every link under a relation; `--unlink` removes one target. An
unregistered field, key or relation is a problem, not a silent no-op. The
base revision, dry run, wait, message and force rules are `entry set`'s.

Path grammar is deliberately small in v1. Bulk tag editing beyond a single
entry is a script over records.

#### `entry fields` and `entry field`

```text
knowledgebase entry fields [--all] <id|slug>
knowledgebase entry field <add|remove> [flags] <id|slug> <field> [<value>...]
```

An entry uses a required field always and an optional field only when it is
listed in the top-level `x-kb-used` array. `entry fields` prints one
`kb-field` record per required or used field in type order; `--all` adds the
unused optional fields as add-field candidates. `entry field add` marks an
optional field used and optionally sets its value; `entry field remove` clears
both. `entry set content.<field>` marks the field used and `entry unset
content.<field>` clears the value and the mark. Unused optional fields stay in
the type definition. Default renderers show only required and used optional
fields; an entry written before the marker existed falls back to value
presence and gets the marker on its next edit.

#### `entry extras`

```text
knowledgebase entry extras [flags] <id|slug> [--set <name>=<json>]... [--unset <name>]...
```

Without an edit it prints one `kb-extra` record per `x-*` member with scope
`entry` or `content`. `--set` and `--unset` take `x-<name>` or
`content.x-<name>` and stage one change that keeps every other member. JSON is
kept as JSON and plain text becomes a string. `x-kb-used` is KB metadata and
is refused here; it is edited only through `entry field`. The used marker is
also kept out of the extras listing, the change diff shows every top-level
`x-*` member, and emits reach extras through `{{ extras .entry }}`.

#### `entry remove`

```text
knowledgebase entry remove [--yes] [--cleanup] [--dry-run] [--message <text>] [--force --reason <text>] [--wait] <id>...
```

- Asks on a TTY; elsewhere `--yes` is required, or exit 2.
- Refuses while other entries link to it, naming them by slug; `--cleanup`
  reads the incoming links (with each referrer's revision) and adds the link
  removals to the same change, before the remove ops, so the change is atomic.
- `--force` skips policy checks, not the link rule.
- `--dry-run` skips the confirmation and prints the removal and cleanup diff,
  including the referrer changes. Offline, a dry run reads the links from the
  cache.
- A pending add cannot be removed; withdraw its change first.

#### `entry history`

Prints `kb-revision` records, newest first: revision, change ID, author,
time, summary. The entry may be named by ID or slug. `--limit` (50 by
default, at most 500) and `--offline` apply; offline, knowledgebase shows the revisions
online history reads kept, since `knowledgebase sync` does not fetch history.

#### `entry revert`

Admin only. Creates a change whose ops restore the entry to the given
revision. The client reads the revision's snapshot from
`GET /entries/{idOrSlug}/history/{rev}`, not only the revision list. It runs
structural validation and policy checks; `--force` follows the force policy
and requires `--reason`. A message is required. Reverting an entry that was
removed re-adds it; reverting does not rewrite history.

### `knowledgebase match`

The correlation command; see
[06 — Correlation and matching](06-correlation-and-matching.md).

```text
knowledgebase match [--key <name>] --type <t> [--emit <name>] [--input-field <path>]
         [--input records|values] [--dedupe] [--include-pending|--published-only]
         [--report-missing] [--require-all] [--quiet] [--offline] [--strict]
         [<file>...]
```

- `--type` is required. `--key` is required for bare values and for records
  that are not observations; there is no guessing a key from its name alone.
  An `observation` chooses its key from `scanner` and reads `check_id`.
- Reads records or values from the files named or stdin. Each source is
  detected on its own: the first non-blank data line beginning with `{` means
  JSON Lines records, otherwise lines are values. Upstream problems do not
  determine the mode. A line that is a complete JSON scalar is decoded, so
  `jq .plugin_id` works without `-r`; `--input` overrides the detection.
  `--input-field` overrides the key's `input` path for records, and
  `check_id` for observations.
- Passes upstream `problem` records through unchanged after the results,
  including in values mode. They are not matched or deduplicated, and do not
  change knowledgebase's exit status, even under `--strict` (ADR 0025).
- Extracts the key value, normalises it with the key definition and checks
  its pattern. A non-scalar (an array or object) is a `key` problem with a
  hint to explode it with jq first; a missing or empty value is a warning.
  A malformed line is an `input` problem; both make the exit 1, and the
  other inputs still come out.
- Groups by the normalised value in first-seen order; `--dedupe` collapses
  byte-identical data lines. One entry is emitted once, with every matching
  input in first-seen order.
- Looks up every distinct value in batches of 10,000: online one
  `POST /lookup` per batch, offline the cache's indexed lookup. An entry
  with several matching key values gets all their inputs.
- `--emit kb-entry` (the default) prints the entry record with a `matched`
  member listing the key values; a pending view also carries the overlay's
  `status`/`pending_change` and a `pending` flag. `--emit <type emit>`
  projects it with `.entry`, `.inputs` (the raw objects or value strings)
  and `.input`.
- Your own pending entries are merged in and marked, with one warning;
  `--published-only` leaves them out. A bare-value stream gives an emit that
  reads hosts no targets; knowledgebase says so in one note.
- A value with no entry is quiet by default with one stderr summary;
  `--report-missing` makes each a warning problem, `--require-all` an error,
  and `--quiet` drops the summary, the missing warnings and the pending
  warning, never errors.
- `--offline` uses the cache and gives the same records as an online run
  after `knowledgebase sync`; otherwise the server is the source.

### `knowledgebase render`

```text
knowledgebase render [<id|slug>...] [--type <t>]... [--tag <tag>]... [--all-tags]
          [--key name=value]... [--query <text>] [--format <name>]
          [--out <file>] [--offline] [--include-pending|--published-only]
```

- Selects entries by name or with the same filters as `entry get` (no
  `--sort` or `--limit`): type then slug order.
- `--format` defaults to the type's default; `json` prints `kb-entry` records,
  all other formats print rendered documents. `--format json` needs no type
  definition and always works across types.
- If the selection spans types and no `--format` is given, every selected type
  must share the same default; otherwise it is a usage error. With an
  entry-scope format the selection renders one document per entry, in
  selection order; a selection-scope format needs one type, and a selection
  spanning types with one is a usage error.
- With several entries and an entry-scope format, documents are concatenated
  with one blank line; selection-scope formats get one document.
- `--out` writes atomically (a temporary file renamed into place, an existing
  file's mode kept); stdout otherwise. Nothing is written if any entry fails
  to render or a named entry or type is missing: render is all or nothing.
- An unknown format or a type without it is a `render` problem, exit 1.
- `--json` on a non-json format emits `kb-render` records
  (`{entry_id, format, content}`) for automation: one per entry for an
  entry-scope format, and one for a selection document, named by its first
  entry. `--json` with `--format json` is still the `kb-entry` records.
- Your own pending entries are included and warned about; `--published-only`
  leaves them out.

### `knowledgebase type` and `knowledgebase key`

```text
knowledgebase type get [<name>...] [--format records|yaml] [--offline]
knowledgebase type set [<file>] [--if-rev <rev>] [--dry-run]
knowledgebase type remove [--yes] <name>...
knowledgebase key get [<name>...] [--offline]
knowledgebase key set [<file>] [--if-rev <rev>] [--dry-run]
knowledgebase key remove [--yes] <name>...
```

`type get` and `key get` print `kb-type` / `kb-key` records; on a TTY a
summary table. `type set` reads one `kb-type` record or one YAML document;
`key set` reads one `kb-key` record. Both write the local database as audited
configuration changes, keep `x-*` extras, and require `--if-rev` (or the
record's own `rev`) to replace an existing definition. `--dry-run` validates
and prints the definition without creating or changing the database. `type
remove` and `key remove` delete unused definitions, ask on a terminal and need
`--yes` elsewhere.

`type new` and `key new` print starter definitions in the authoring forms
(one required Markdown `body` field, and a trim-normalised key) for `type set`
and `key set`. `type get --format yaml` prints the authoring form, extras
included. `type set` revalidates every published entry of the type, parses
every renderer and emit template, and refuses a non-`x-*` unknown member.
Entry extras are authored with `entry add --extra`, `entry extras` and `entry
set`/`entry unset` paths `x-<name>` (top-level) and `content.x-<name>`; a value
that parses as JSON is kept as JSON and other values as text.

The local database is `<data.dir>/knowledgebase.sqlite`; the first write seeds
the built-in definitions. The command takes the data-directory lock, so it
refuses beside a running server. Reads use the local database when `--data` or
`data.dir` selects it, or when no server is configured and the database
exists; a configured server keeps the transitional read path.

### `knowledgebase lifecycle`

```text
knowledgebase lifecycle get [--vendor <vendor>] [<model>...]
knowledgebase lifecycle get --queries-jsonl
```

Looks up when hardware products stop being sold and supported
([ADR 0023](../docs/adr/0023-lifecycle-lookups-through-the-server.md); the user
guide is [`docs/lifecycle.md`](../docs/lifecycle.md)).

- Takes product IDs or models as arguments, or one per line on stdin, each
  asked once. A line that is a JSON scalar is decoded, as `knowledgebase match` does. JSON
  records are refused whole, before anything is asked: they hold more than a
  model. A terminal stdin without arguments is a usage error.
- Prints `kb-lifecycle` records in the order asked. On a terminal one product
  is a detail view and several a table, with a note that the vendor's notice
  is the authority.
- A model with only similar products is a warning on stderr; each record's
  `match` says so too. A model with no record is an `exists` problem at warning
  level. An answer past its age is a warning and has `stale` true. They exit 0,
  or 1 with `--strict`.
- A model the server refuses, such as an address, is an `input` problem; the
  others are still asked, and the exit code is 1.
- On 429 it says so on stderr, waits as `Retry-After` asks and goes on, when
  the wait is two minutes or less and for at most three waits a model.
  Otherwise, and for a source that does not answer, it exits 3 after the
  records it has, saying how many models it got through.
- The cache is the server's. `--offline` exits 3 and the client cache is not
  touched. A server that does not offer lookups is exit 3.
- In opt-in structured mode, stdin carries `kb-lifecycle-query` and stdout
  carries one `kb-lifecycle-answer` per query even on a terminal, plus standard
  problems. IDs never leave knowledgebase; invalid input and backend failures do not
  prevent later answers. See ADR 0024 and the guide for the schemas, ambiguity,
  partial-failure exit codes and privacy boundaries.

### `knowledgebase change`

| Command | Summary |
| --- | --- |
| `knowledgebase change get [<id>...]` | Own changes, or one; with `--review`, the queue for reviewers; `--all` for admins. |
| `knowledgebase change withdraw <id>` | Stop an open change. |
| `knowledgebase change recheck <id>...` | Re-run checks (author or reviewer). |
| `knowledgebase change approve <id>...` | Approve (review scope); `--note`. |
| `knowledgebase change reject <id>... --reason` | Reject (review scope). |
| `knowledgebase change force <id>... --reason` | Force (force scope). |

`change get` with no IDs lists your own changes newest first; `--review` is
the queue a reviewer works through (ready, blocked and failed), and `--all`
is every author's changes; both need the scope and are refused without it.
`--status <state>` narrows the list.

`change get` prints a `kb-change` record; on a TTY with one change, a detail
view with diff, status and check problems. `--diff` and `--checks` show only
that part of the detail. A change the server no longer has but the cache does
is printed with status `unknown`, its local diff kept, and exit 1. `--wait`
polls until the checks finish: ready and applied exit 0, blocked, failed,
rejected, withdrawn and stale exit 1, and a wait that runs out exits 3. The
decision commands print the resulting change and continue over several IDs,
reporting each failure. Changes are online only.

### `knowledgebase log`

```text
knowledgebase log [--since <seq|time>] [--until <time>] [--entry <id|slug>] [--type <t>]
       [--limit N]
```

Prints `kb-log` records, newest first. `--since` accepts a sequence number, a
date (`2026-11-28`, midnight UTC), an RFC 3339 time, or a duration ago (`30m`,
`24h`, `7d`, `2w`); `--until` takes the same times. Both bounds are inclusive,
and every filter narrows the server's query. `--limit` is 100 by default and
at most 1,000. Online only in v1: `--offline` exits 3.

### `knowledgebase status`

Prints one `kb-status` record (or a key/value view on a TTY): server URL and
health, API/schema versions, cache path/cursor/age, pending change count and
last sync. It reads the cache without creating or changing it. Works offline,
with the server section marked not asked. A server that does not answer is
shown too (`reachable` false, `error` the reason) and makes the exit code 3,
as does no server configured.

### `knowledgebase sync`

```text
knowledgebase sync [--full] [--quiet] [--watch]
```

- Incremental from the cache cursor; `--full` clears types/entries and
  refetches (pending changes are preserved), and moves a corrupt cache aside
  to rebuild it.
- Prints a `kb-sync` record with counts and the new cursor; `--quiet` prints
  nothing on success.
- Safe to interrupt; the next run resumes from the stored cursor. A paged
  full sync may count entry tombstones in continuation batches, including
  entries deleted between pages; it is not one point-in-time snapshot.
- A cache migrated from an older client while it holds definitions requires
  one `--full` to discard deletions that client may have missed; pending
  changes survive, and the requirement clears with the first committed
  batch. A server without `sync-definition-tombstones` causes a warning:
  its incremental sync cannot report deleted types or keys.
- Refused with `--offline`, and for a cache bound to another server until
  `knowledgebase cache clear`. See [11 — Client cache and sync](11-client-cache-and-sync.md).
- `--watch` keeps the cache current until interrupted. It syncs once, with
  `knowledgebase sync`'s errors, then follows the server's live stream
  ([09 — API](09-api.md#live-updates)) and syncs again after every
  reconnect and whenever the stream says published state changed. The
  cursor decides what is fetched, so a missed invalidation only delays a
  sync. It prints a `kb-sync` record for the first sync and for each that
  moves the cursor, one at a time (each drawn when it happens on a
  terminal). A dropped stream, a failed sync or a busy cache is retried
  with a jittered pause that doubles up to a minute, honouring
  `Retry-After`; a note on stderr says when live updates stop and resume.
  A lost token (`auth`, or a 401/403) ends it with exit 1; a server behind
  the cache, a cache bound elsewhere, or a server without the `live`
  capability, with exit 3. SIGINT, SIGTERM or a closed stdout reader end
  it with exit 0; every committed batch stays.

### `knowledgebase cache`

```text
knowledgebase cache verify
knowledgebase cache clear [--yes]
```

`verify` checks SQLite integrity without changing the cache and prints a
`kb-cache` record with the cached counts; a damaged cache is a `cache`
problem, exit 1. `clear` empties types/entries/history, resets the cursor and
unbinds the server, and prints the empty cache's `kb-cache` record. When
local change records exist, open or finished, it asks on a terminal
(declining is exit 1) and needs `--yes` elsewhere (exit 2 without it), says
how many it deleted, and never deletes a change silently.

### `knowledgebase server`

```text
knowledgebase server login [--url <url>] [--token-file <path>] [--cookie | --cookie-file <path>]
knowledgebase server info
knowledgebase server logout [--yes]
```

`login` prompts for a token on the terminal with echo off before the prompt
shows (or reads `--token-file`, which must be `0600`; with neither and no
terminal it is a usage error). It checks `/info` and the token (`/me`) before
it writes anything; then it writes the URL to the settings file and the
token to the token file (`server.token_file`, `~/.config/knowledgebase/token` by
default) with mode `0600`, or with `--token-file` records that file's path as
`server.token_file` instead of copying the secret. `--url` defaults to the
configured server. It prints the `kb-server-info` record with `server_url`
and `auth`.
`--cookie` also prompts, without echo, for one or more Cookie request-header
pairs and, after both checks succeed, saves them in a mode-`0600` file under
`$XDG_CONFIG_HOME/knowledgebase/`, separate for each settings file and server URL.
`--cookie-file` instead reads a private user-owned file and remembers its
absolute path without copying it. Login stores the cookie file's path, the
checked URL and whether knowledgebase owns the file as `server.cookie_file`,
`server.cookie_url` and `server.cookie_managed`; never the cookie values.
Without either option, login reuses any configured cookies. A saved cookie
file is refused for another server URL. Explicit
`--cookie-file`, `KNOWLEDGEBASE_COOKIE` and `KNOWLEDGEBASE_COOKIE_FILE` overrides are deliberately
sent to the URL in effect. Cookies accompany every request, including `/info`
and the live stream; redirects are not followed. A cookie is never put in
argv or printed. See [the proxy guide](../docs/proxy-cookies.md).
`info` prints server name, version, API/schema versions, the URL used, and,
with a token, the current auth (name, role, scopes) and the counts of
entries, types and key definitions it can read.
`logout` asks on a terminal and needs `--yes` elsewhere; it deletes knowledgebase's own
token and currently configured managed cookie file and removes their paths
and the cookie binding from the settings file. Other profiles' cookies,
user-owned files and environment credentials remain and are reported. The
URL and cache stay.

### `knowledgebase config`

```text
knowledgebase config get [<path>]
knowledgebase config set <path> <value>...
knowledgebase config unset <path>...
```

YAML config at `$XDG_CONFIG_HOME/knowledgebase/config.yaml`; unknown keys are errors.
Precedence: defaults, file, environment, flags. Paths use dots. Tokens are
never set through `config set`; use `server login`, `--token-file` or
`KNOWLEDGEBASE_TOKEN`.

- `get` prints one `kb-config` record per client setting: `key`, the
  effective `value`, its `source` (`default`, `file`, `env` or `flag`) and
  `from` (the file and line, the variable or the flag). A section such as
  `server` gives its settings; `x-*` keys the files set are listed too.
- `set` and `unset` edit the `--config` file when one is given, otherwise
  the user's file, through the YAML node tree, so comments, key order and
  `x-*` keys survive. A file linked in from elsewhere is written where it
  lives. A known setting takes one value, checked as any layer is; an
  `x-*` key takes any value, and several make a list. Each prints the
  setting's `kb-config` record as it now is.
- A refused path or value is a problem naming the settings file, exit 1.

### `knowledgebase tasks`, `table`, `help`, `version`, completion

- `knowledgebase tasks` prints the task index: find and select, add or edit an
  entry, author a type/key/extras, review and settle a change, and inspect the
  local database, with the command that starts each. It reads nothing.
- `knowledgebase table` draws the records on stdin as tables on a terminal, passes them
  unchanged otherwise. It is a filter: upstream problems do not change its
  exit status, even under `--strict`, but malformed input and other failures
  found by `knowledgebase table` do. On a terminal, upstream problems are shown on stderr
  and included in the displayed totals, not counted as knowledgebase's own findings.
- `knowledgebase help [command]` draws fang's help, built-ins first and then extensions
  on `PATH` from their `--describe`; `--json` emits `command` records for
  every built-in entry, including a noun and each of its actions (`config`
  and `config get`), then the extensions. An extension's `source` is
  `extension`. A noun's `--describe` usage lists its actions' usages joined
  by ` | `, as report's do.
- `knowledgebase version [--json]` prints the version, API and record schema versions,
  and the pinned checker (prosecheck) if bundled. `--json` prints report's
  `version` record with `format` set to the API version, plus `name`, `api`
  and `schema_versions` (each kind knowledgebase newly produces and its version,
  including knowledgebase's own kinds and the shared `command`, `problem` and `version`).
  `knowledgebase --version` prints the shared `version` record, with the same
  `schema_versions` and `format`, even on a terminal.
- `knowledgebase completion bash|zsh|fish|powershell` prints cobra's completion script,
  which calls `knowledgebase __complete` on each tab. The installer does not install the
  script; the README shows loading it from the user's shell profile.
  `--describe` and help describe the command like any other.
- `knowledgebase __complete` is cobra's completion protocol. It completes nouns,
  actions, flags, type names, tags, entry slugs (IDs once the word starts
  with `kb_`), change IDs, formats and emits from the cache, read-only and
  within 300 ms: it never creates the cache or asks the server, and a
  missing or locked cache completes nothing. An extension completes its
  own words through the shared extension protocol; its answer is passed on
  as the shell's candidates.

## Settings

```yaml
data:
  dir: ~/.local/share/knowledgebase
server:
  url: https://kb.example.ts.net
  token_file: ~/.config/knowledgebase/token
  cookie_file: ""
  cookie_url: ""
  cookie_managed: false
  ca_file: ""
cache:
  path: ~/.local/share/knowledgebase/cache.sqlite
defaults:
  emit: kb-entry
  format: ""
network:
  timeout: 30s
  retry_reads: false
```

- `$XDG_CONFIG_HOME/knowledgebase/config.yaml`; data in `$XDG_DATA_HOME/knowledgebase/`.
- Environment: `KNOWLEDGEBASE_URL`, `KNOWLEDGEBASE_TOKEN`, `KNOWLEDGEBASE_TOKEN_FILE`, `KNOWLEDGEBASE_COOKIE`,
  `KNOWLEDGEBASE_COOKIE_FILE`, `KNOWLEDGEBASE_CONFIG`, `KNOWLEDGEBASE_DATA`,
  `KNOWLEDGEBASE_CACHE`, `KNOWLEDGEBASE_TIMEOUT`. `KNOWLEDGEBASE_CONFIG` names the user's file in place of
  the XDG one; `--config` is laid over it.
- `network.timeout` bounds one request (1s to 1h). `network.retry_reads`
  retries a failed read once, after a 502, 503, 504 or no answer; writes are
  never retried.
- A token or cookie file readable by group or others is refused with the
  `chmod 600` that fixes it.
- A token is never read from argv or printed. Errors show `kb_abc…(31 chars)`
  at most.
- Unknown config keys are an error with the file and key, except `x-*`.
- `--token-file` wins over `KNOWLEDGEBASE_TOKEN`, which wins over the configured token
  file. `--cookie-file` wins over `KNOWLEDGEBASE_COOKIE`, which wins over
  `KNOWLEDGEBASE_COOKIE_FILE` and the configured cookie file. `--server` wins over
  `KNOWLEDGEBASE_URL`. Explicit cookie overrides are not tied to the saved URL.

## Output

- stdout carries records only; JSON Lines when piped or `--json`.
- On a TTY, `entry get`, `entry pick`, `change get`, `type get`, `key get`, `lifecycle get`, `log`, `status`,
  `sync`, `server info`/`login` and `cache verify`/`clear` draw tables or
  details. `render` writes the document (that is its purpose). `match` is a
  pipeline source, so its records stay JSON Lines on a terminal too. `table`
  draws any records.
- Records are one complete line, LF, deterministic; unknown members are
  preserved when passing records through.
- stderr messages: `knowledgebase: <path>:<line>:<column>: [warning: ]<message>`, with
  compiler-style problem views on a terminal (`error[rule] message`, then
  `--> path:line:column`, then totals), as report and prosecheck draw them.
- Text from data is cleaned before it reaches a terminal: control
  characters, bidirectional controls and invalid UTF-8 show as visible
  escapes (`\x1b`, `\u202e`, `\xff`), as report shows them.
- Tables fit the terminal's width: prose columns are cut with `…` first,
  then the widest columns.
- Problems are report `problem` records after good records, and one stderr line
  each. A writer or sink stops on an upstream error-level problem; filters
  pass it through.
- Colour uses the 16 ANSI colours; severities are consistent across tools.
- No secret is ever printed; check/problem previews are already masked.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Success; warnings may have been reported. |
| 1 | Problems in the data or the request (unknown ID, stale rev, blocked change, missing entry). |
| 2 | Usage error only. |
| 3 | Couldn't do the work: server unreachable, cache unreadable, timeout, check infrastructure failure on a wait. |
| 126 | An extension couldn't start. |
| 128+n | An extension was killed by signal n. |

`knowledgebase match` with missing entries is 0 plus a summary; `--require-all` makes
it 1. `knowledgebase entry add --wait` is 0 when the checks pass (the change is `ready`
and waits for a reviewer, or is already `applied`); blocked, failed, rejected,
withdrawn and stale are 1.

Without `--wait`, `knowledgebase change get` prints whatever it found and exits 0;
scripts test the `status` member with jq.

## Extensions

`knowledgebase <name>` runs the first `kb-<name>` on `PATH` when no builtin matches.
Builtins win. Arguments after the name pass unchanged; knowledgebase's own global flags
before the name are handled by knowledgebase. stdin/out/err and exit code are the
extension's. `KNOWLEDGEBASE_BIN` is set to the running binary. Every extension answers
`--describe`, which draws its help and `help --json` record. Its records are
passed through as JSON Lines, even on a terminal, as chainkit dispatches the
extension untouched.

A starter `knowledgebase-stats` ships as the template. It reads `kb-entry` records from
the files named or stdin (usually `knowledgebase entry get --json`), refuses a terminal
stdin with exit 2, needs jq 1.7 (exit 3 when it is missing or older), and
counts entries by type and tag. `--json` prints one `knowledgebase-stats` record with
the entries, types and tags. `scripts/check.sh` and a pseudo-terminal test
cover it; step 13 installs it.

## Conformance checklist

- [ ] `--describe` one line, under 2 s, no side effects.
- [ ] `--help` on stdout, exit 0; bare usage on stderr, exit 2.
- [ ] Records on stdout when piped; tables only on a TTY.
- [ ] Unknown command exits 2 with a hint; unknown data exits 1.
- [ ] A terminal stdin with no files exits 2, never blocks.
- [ ] `knowledgebase ... | head -1` exits quietly.
- [ ] Malformed input lines get a line number and exit 1; other records still
      come out.
- [ ] Two runs on the same data are byte-identical.
- [ ] No token or secret in output, errors or logs.
- [ ] Works with no `KNOWLEDGEBASE_*` variables set.

## Prototypes

See [16 — Prototypes](16-prototypes.md) for transcripts of the main flows.
