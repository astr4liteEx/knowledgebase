# Lifecycle lookups

In its plain-model mode, `knowledgebase lifecycle get` says when a hardware product stops being sold and
supported. `knowledgebase-server` gets the dates from
[eol.network](https://eol.network), a free community service that compiles
vendors' public notices, and caches every answer for the whole team.

eol.network is a reference, not an authority. Confirm a date in the vendor's
notice before you put it in a report. Every record has a `source.url`, the
product's page at eol.network, and that page links to the notice.

## Turn it on

Lookups are off by default, because the server sends what people ask for to a
third party. Enable them in the server's configuration and restart:

```yaml
lifecycle:
  enabled: true
  user_agent: "Example inventory (+https://ops.example.test/contact)"
```

| Setting | Environment variable | Meaning |
| --- | --- | --- |
| `lifecycle.enabled` | `KNOWLEDGEBASE_LIFECYCLE_ENABLED` | Off unless true |
| `lifecycle.user_agent` | `KNOWLEDGEBASE_LIFECYCLE_USER_AGENT` | How the server names itself to eol.network; the default, `lifecycle-lookup/1.0`, identifies nobody |
| — | `KNOWLEDGEBASE_LIFECYCLE_API_KEY` | Optional eol.network API key; environment only |

eol.network [asks](https://eol.network/aup) automated clients for a User-Agent
with a project name and a contact, so that it can reach you before it blocks
you. What you disclose is your choice, so knowledgebase does not fill it in.

No key is needed. Without one, eol.network allows 10 requests a minute from
one address; a [free key](https://eol.network/register) raises that to 60. Only
queries that are not cached count.

With compose, set the variables in `.env`. `knowledgebase server info` lists the
`lifecycle` capability once lookups are on. Any token with `read` can use them.

## Look something up

```sh
knowledgebase lifecycle get WS-C2960X-48FPD-L
knowledgebase lifecycle get "FortiGate 60E" "Cisco ISR4331/K9"
knowledgebase lifecycle get --vendor "Palo Alto" PA-220
jq .model inventory.jsonl | knowledgebase lifecycle get
```

Name a product ID where you can. Case, spaces, hyphens and a leading vendor
name do not matter. Quote a model that has spaces. One product is shown in
full on a terminal and several as a table; a pipe gets one record each:

```json
{"kind":"kb-lifecycle","schema_version":1,"query":"WS-C2960X-48FPD-L","match":"exact","vendor":"cisco","vendor_name":"Cisco","product_id":"WS-C2960X-48FPD-L","name":"Catalyst 2960-X 48 GigE PoE 740W, 2 x 10G SFP+, LAN Base","product_type":"chassis","series":["Catalyst 2960-X series"],"status":"end_of_sale","announced":"2020-10-31","end_of_sale":"2022-10-31","end_of_software_maintenance":"2023-10-31","end_of_security_support":"2027-10-31","end_of_support":"2027-10-31","replacement":"C9200L-48P-4X","source":{"name":"eol.network","url":"https://eol.network/cisco/catalyst-2960-x-series/WS-C2960X-48FPD-L","document":"EOL13603","title":"End-of-Sale and End-of-Life Announcement for the Cisco Catalyst 2960X Product Family","collected_at":"2026-11-07T20:12:53Z"},"fetched_at":"2026-12-08T21:19:40Z"}
```

## Read the answer

**Check `match` first.** `exact` is the product you named. `similar` is a
product the search found instead, and knowledgebase warns about it. Its dates may not be
your product's dates: asking for a `UAP-AC-PRO` finds only the
`UAP-AC-IW-PRO`.

**No record does not mean supported.** eol.network mostly lists products whose
end has been announced. It has few servers, and its API leaves software out.
knowledgebase warns, and prints a `problem` record with the rule `exists`.

`status` is worked out from the dates each time the record is read:

| Status | Meaning |
| --- | --- |
| `end_of_life` | `end_of_support` has passed |
| `end_of_sale` | `end_of_sale` has passed, and support has not ended or has no date |
| `supported`, `announced` | No published end date has passed |
| `legacy`, `vintage`, `discontinued`, `unverified`, `unknown` | eol.network's word for a product without usable dates; read `notes` |

A date the vendor did not publish is absent. `replacement` is the vendor's text
and not always a product ID.

**`end_of_software_maintenance` is not the end of security fixes.** It ends
routine releases. Cisco and SonicWall can still fix serious vulnerabilities
after it, until `end_of_security_support` or `end_of_support`. Do not report a
product as unpatched from this date alone.

With `--strict`, a similar product or a missing one makes the exit code 1.

## Find unsupported devices in an inventory

```sh
jq .model inventory.jsonl | knowledgebase lifecycle get > lifecycle.jsonl
jq -c 'select(.status == "end_of_life" and .match == "exact")
  | {query, end_of_support, link: .source.url}' lifecycle.jsonl
```

Then look at what was not answered exactly:

```sh
jq -r 'select(.match == "similar") | .query' lifecycle.jsonl | sort -u
jq -r 'select(.kind == "problem") | .message' lifecycle.jsonl
```

A long list of new models reaches the limit on requests. knowledgebase says so, waits and
goes on, so 100 new models take about ten minutes without a key. The next run
answers from the cache at once.

## What leaves the server

For a query that is not cached, eol.network receives the text of the query,
the vendor if you gave one, the User-Agent, the API key if you set one, and
the server's address. It does not receive who asked.

The server refuses a query that holds an IP or MAC address, a URL, an email
address or a host name, and the client refuses JSON records, in case the wrong
column is piped in. Neither can recognise a serial number, an asset tag or a
bare machine name, so check what you pipe.

The server does not log queries. It keeps them in its database with their
answers, and so in its backups.

## Limits and failures

| Situation | What happens |
| --- | --- |
| The answer is less than seven days old | It comes from the cache |
| It is older | The server asks again |
| It is older and eol.network cannot be asked | The old answer, with `stale` true and a warning |
| Nothing is cached and the request limit is reached | 429 with `Retry-After`; `knowledgebase` waits when that is two minutes or less, and otherwise exits 3 |
| Nothing is cached and eol.network is down or refuses the server | 503 with `Retry-After`; exit 3. The server log has the status and eol.network's error code |
| More than 50 similar products | The first 50 and the total; name the model more fully |
| More than 5,000 cached answers | The ones fetched longest ago are dropped |

## How good is the data?

Before adding it, we compared 212 products with three vendors' own tables and
16 milestones with two Cisco notices. Every date agreed. That is four vendors
of the 244 it covers, so a date from another may still be wrong. The check, the
weaknesses it found and what knowledgebase does about them are in
[ADR 0023](adr/0023-lifecycle-lookups-through-the-server.md).

knowledgebase leaves out two things eol.network sends. Its known exploited CVEs are
attached by vendor rather than by product, so a firewall can carry a CVE that
only affects switches. For Fortinet, its end of software maintenance is really
the last day to extend a support contract.

If you use a date in a report, cite the vendor's notice. eol.network asks to be
credited too; the record's `source.url` is enough. Send it corrections at
[eol.network/contribute](https://eol.network/contribute).

## Structured hardware and software queries

Use `--queries-jsonl` for inventory integration. This is a separate input
mode; the plain-model behavior and `kb-lifecycle` schema above do not change.
Its schemas are
[`kb-lifecycle-query`](../schema/kb-lifecycle-query.schema.json) and
[`kb-lifecycle-answer`](../schema/kb-lifecycle-answer.schema.json), both
`schema_version: 1`. `knowledgebase version --json` lists their supported versions;
`knowledgebase lifecycle get --describe` describes the command. Unknown kinds, schema
versions, fields and duplicate fields are rejected.

Software lookups use [endoflife.date's API v1](https://endoflife.date/docs/api/v1/),
independently of the hardware source. Both sources default to off. To enable
software without enabling hardware, set the following server process setting
and restart:

```yaml
lifecycle:
  software_enabled: true
  user_agent: "Example inventory (+https://ops.example.test/contact)"
```

Or set `KNOWLEDGEBASE_LIFECYCLE_SOFTWARE_ENABLED=1`; compose passes it from `.env`.
The existing `lifecycle.enabled` / `KNOWLEDGEBASE_LIFECYCLE_ENABLED` controls hardware.
Both use `lifecycle.user_agent` / `KNOWLEDGEBASE_LIFECYCLE_USER_AGENT`; the optional
`KNOWLEDGEBASE_LIFECYCLE_API_KEY` is sent only to eol.network. `knowledgebase server info` advertises
`lifecycle` for hardware and `lifecycle-software-v1` for software, independently.
Each endpoint requires `read` scope.

For example, with both sources enabled:

```sh
cat <<'JSONL' | knowledgebase lifecycle get --queries-jsonl > answers.jsonl
{"kind":"kb-lifecycle-query","schema_version":1,"id":"q1","type":"software","cpe":"cpe:/a:apache:tomcat","version":"8.5.62"}
{"kind":"kb-lifecycle-query","schema_version":1,"id":"q2","type":"software","product":"tomcat","version":"8.5.62"}
{"kind":"kb-lifecycle-query","schema_version":1,"id":"q3","type":"hardware","model":"WS-C2960X-48FPD-L"}
JSONL
```

The caller supplies an opaque, nonempty string `id` of up to 256 Unicode characters.
Each nonblank input line produces one answer with the same ID, even if two
queries are identical or one fails. knowledgebase writes JSON Lines even to a terminal.
Malformed JSON, a missing or invalid ID, a duplicate ID field in one object, or
an oversized line has no reliably recoverable ID: its error answer has
`"id":null`. Other invalid records with an unambiguous ID retain it. Lines up
to 16 MiB are accepted; longer lines are drained, reported and followed by
the remaining queries. Duplicate IDs across separate queries are allowed, but
unique IDs make correlation unambiguous.

A software query requires exactly one canonical endoflife.date `product`
identifier or a product alias knowledgebase knows, or one `cpe`, and a separate literal
`version`. Product IDs use lower-case letters, digits and hyphens. Product
aliases are matched case-insensitively after white space is collapsed; knowledgebase
holds the aliases that map scanner names, such as a scanner's OS name, to the
canonical product ID. Versions are at most 100 ASCII letters, digits or
`._+-` and start with a letter or digit. CPEs support common
unescaped CPE 2.2 URI and CPE 2.3 formatted-string forms with a specific part,
vendor and product. Escaped/percent-encoded components and wildcards in these
components are not supported. An embedded literal version must equal the
separate version, ignoring case, or the query is an input error. Additional
CPE qualifiers such as edition, update or language are not discarded: because
the source's product mapping cannot establish them, a known product with such
qualifiers is `ambiguous`.

As a privacy precaution, software versions, product aliases and CPE
components that look like an IP/MAC address, URL, email or host name are
rejected as well. This can also reject a legitimate version that resembles an
IPv4 address; a caller must not substitute an asset identifier to work around
the check.

An answer's `outcome` is:

| Outcome | Meaning |
| --- | --- |
| `matched` | One sufficiently specific product and, for software, one release matched. |
| `ambiguous` | More than one plausible product/release, an overly broad version, an unverified CPE qualifier, or a hardware `similar` result. `candidates` are possibilities, **not** dates asserted for the asset. |
| `not-found` | No applicable product or release was found in the dataset. It does not imply support. |
| `error` | Invalid input, a disabled/unreachable server or an unavailable source. It does not imply support. |

Hardware answers use `match.product: "exact-model"` and put the unchanged
`kb-lifecycle` record in `hardware`. Similar records and multiple exact
records appear only under `candidates[].hardware`; those records may contain
their own dates and status, which describe the candidates, not the query.

For software, `match.product` is `exact-product`, `exact-alias`,
`exact-cpe` or `exact-cpe-alias`; `exact-cpe` and `exact-cpe-alias` mean a
single source product explicitly names the same CPE part, vendor and product.
`exact-alias` and `exact-cpe-alias` say that a local knowledgebase alias resolved the
name; they are still exact answers about the dataset, not candidates. An
unknown alias is `not-found`, never a guess. `match.release` is
`exact-cycle`, `exact-latest`, or `cycle-prefix`.

knowledgebase's aliases are server reference data, seeded from
[`seed/lifecycle-aliases.yaml`](../seed/lifecycle-aliases.yaml) and stored
beside the cached dataset. A product alias maps a scanner's product name to a
canonical product ID; a CPE alias maps a CPE product key to one the dataset
lists, while the version remains the caller's. An alias whose target is not in
the current source dataset is ignored. Aliases do not replace a canonical
product ID the source lists: an exact ID wins over an alias of the same text.
The prefix is delimited by a dot, so `8.5.62` can match cycle `8.5` but `8.50`
cannot. A version that is a prefix of one or more cycle names is too broad
and is ambiguous. All plausible cycles and products are considered, rather
than silently picking the longest prefix, one edition, or one vendor.
Candidates have product IDs/names and, where applicable, release IDs/labels,
but no software dates.

A matched software answer has `product.id`, `product.name`, `release.id`,
`release.label`, `release.supplied_version`, `release.evidence`, `labels`
and `source`. For example, these dates are **invented fixture values**, not
an authoritative lifecycle statement:

```json
{"kind":"kb-lifecycle-answer","schema_version":1,"id":"q1","outcome":"matched","match":{"product":"exact-cpe","release":"cycle-prefix"},"product":{"id":"tomcat","name":"Apache Tomcat"},"release":{"id":"8.5","label":"8.5","supplied_version":"8.5.62","evidence":{"releaseDate":"2016-01-01","isLts":false,"ltsFrom":null,"isEol":true,"eolFrom":"2024-03-31","isEoes":null,"eoesFrom":null,"isMaintained":false,"latest":{"name":"8.5.100","date":"2024-03-19","link":null}}},"labels":{"eoas":null,"eol":"Security Support","eoes":"Extended Security Updates","discontinued":null},"source":{"name":"endoflife.date","url":"https://endoflife.date/tomcat","generated_at":"2026-12-01T00:00:00Z","fetched_at":"2026-12-08T12:00:00Z","stale":false}}
```

`evidence` retains the API v1 names `releaseDate`, `isLts`, `ltsFrom`,
`isEoas`, `eoasFrom`, `isEol`, `eolFrom`, `isDiscontinued`,
`discontinuedFrom`, `isEoes`, `eoesFrom`, `isMaintained` and `latest`
when the source supplies them. `latest` contains `name`, `date` and `link`,
or is null; an empty name means no latest version is known. The `labels`
object gives the source's product-specific meanings for `eoas`, `eol`,
`eoes` and `discontinued`: a generic `eolFrom` is **not** automatically
security support. A field absent from the source stays absent; JSON null,
false and a date remain distinct. Booleans describe the source's state when
it generated the dataset; they do not automatically change as time passes
and do not establish historical state. There is no `--as-of` mode.

The source is reference material, not a support or vulnerability verdict.
Confirm dates and editions in the vendor's notice. A newer upstream version
does not prove a distribution package is vulnerable or unpatched: vendors
can backport fixes. Do not infer support from a missing record, cycle, date,
or a failed source.

### Structured exits, privacy and cache

Problems are emitted on stdout after answers and on stderr. `not-found`,
`ambiguous` and stale data warn and exit 0, or 1 with `--strict`. Invalid
inputs exit 1. An unavailable backend, disabled endpoint, unreachable server
or `--offline` exits 3; if a batch has both backend and input failures, 3 wins.
Other queries are still processed and their answers preserved. Conflicting
flags or positional models with `--queries-jsonl` are usage errors (2).
Broken-pipe handling follows the rest of knowledgebase.

The CLI validates an allowlist before each request. Query IDs are used only
in the local answer: they are not sent to knowledgebase-server or a provider, used in
a cache key, or logged. No hostnames, addresses, scan paths, plugin output or
other extra fields are forwarded. For a hardware lookup, the CLI sends the
model to knowledgebase-server and, on a cache miss or refresh, the server sends the model
to eol.network; the hardware validation and its limitations described above
still apply. In particular it cannot reliably distinguish a serial number,
asset tag or bare machine name from a model. Callers must choose the correct
product-model field.

For software, the CLI sends only the product ID or alias, or CPE, and the
version to knowledgebase-server. The server fetches exactly
`https://endoflife.date/api/v1/products/full`, with its User-Agent, on the
first software lookup and after seven days. No product, version, query ID or
other inventory data is sent to endoflife.date, although it sees the server's
network address and User-Agent. There is no HTML scraping and no software
request to eol.network.

knowledgebase-server validates the dataset's v1 major version, envelope, identifiers,
release fields and dates before atomically replacing the working cache. One
refresh runs at a time, is limited to 32 MiB and 25 seconds, does not follow
redirects and backs off after failure or as `Retry-After` requests. When a
refresh fails, the prior dataset continues to answer with `source.stale:
true`; with no usable dataset, the answer is `error`, not `not-found`.
`source.generated_at` is the dataset's own generation time and
`source.fetched_at` is when knowledgebase-server fetched it. The complete dataset,
fetch time and local alias table live in the server SQLite database and its
backups, not the client cache, sync or export. Software queries themselves
are not cached individually. Hardware cache entries still contain the model
and, if supplied in plain mode, vendor. Neither cache contains query IDs.
