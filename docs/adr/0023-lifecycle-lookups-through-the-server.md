# 0023 — Look up hardware lifecycles at eol.network, through the server

Status: accepted (2026-12-08)

## Context

A report often has to say whether a switch or firewall is still supported.
Each vendor publishes those dates in its own place and format.
[eol.network](https://eol.network/api-docs) compiles them behind one JSON API.
The owner asked for it to be added to the server, with a client query, if the
data is good enough. Its etiquette asks users to cache, because the data
changes weekly at best.

### What we checked

On 2026-12-08, against vendors' own pages:

| Check | Result |
| --- | --- |
| End of sale and end of life in three vendors' own tables: WatchGuard's Firebox T, M and X, XTM and AP rows (116), SonicWall's TZ rows (33) and Palo Alto Networks' PA models (63) | 212 of 212 products present, every date equal |
| Two Cisco notices, EOL13603 and EOL11376, every milestone | 16 of 16 equal |
| End of software maintenance against SonicWall's Limited Retirement Mode | 31 of 31 equal |
| The API's status against its own dates, over 9 vendors | 332 of 332 dated products agree |
| Coverage and age | 244 hardware vendors, about 205,000 product IDs, refreshed two days before |
| Terms | Internal tools may use the API. Attribution is asked for; republishing, bulk copying and presenting the data as authoritative are not allowed |

It also has weaknesses, and they shaped the decision:

- One person runs it in their spare time, with no warranty or service level,
  and says not to act on it without asking the vendor.
- It mostly lists products whose end is announced. The C9200L-48P-4X, which
  Cisco names as a 2960-X's replacement, returns nothing. Neither does a
  ProLiant DL380 Gen9 or a PowerEdge R710. No record does not mean supported.
- Its search answers with near misses. `UAP-AC-PRO` returns only the
  UAP-AC-IW-PRO, a different product.
- It ignores a vendor filter it does not know and searches every vendor.
- For Fortinet, `end_of_sw_maintenance_date` holds the Last Service Extension
  Date, a contract date one year before support ends (14 of 14 products).
- It attaches known exploited CVEs by vendor or name pattern. An SRX100H2
  carries CVE-2023-36844, which affects EX switches only.

## Decision

The data is good enough to use as a reference that names its source, and not
as an authority. So:

- `knowledgebase-server` asks eol.network; clients ask `knowledgebase-server`, through
  `GET /api/v1/lifecycle` and `knowledgebase lifecycle get`. One cache and one rate limit
  serve the whole team.
- It is off until the operator enables it, because queries go to a third
  party. No key is needed. An optional key, from the environment only, raises
  the limit.
- The server keeps each answer, "no record" included, in its database and
  serves it for seven days before asking again. When eol.network cannot be
  asked, an older answer is served and marked `stale`. The cache holds the
  5,000 latest answers.
- The server stays under eol.network's limit by itself, sends one request at a
  time, honours `Retry-After`, and never asks for a second page.
- A record says whether it is the product named (`exact`) or one the search
  found (`similar`). An exact product is returned alone. The client warns about
  similar products and about missing ones.
- The status follows the dates each time a record is read, so a cached record
  never claims support that has ended.
- knowledgebase drops the CVEs and Fortinet's mislabelled date. A vendor eol.network does
  not know is an error.
- Every record links to eol.network's page for the product, which links to the
  vendor's notice, and names the notice where the vendor numbers them.
- Only the query, the vendor and a User-Agent are sent. The default User-Agent
  identifies nobody; eol.network asks for a project name and a contact, and
  the operator decides what to disclose. The server refuses a query that
  holds an address or a host name.

Lifecycle records are not entries. They are never reviewed, synced or
exported, so the rule that every entry mutation is a change
([ADR 0003](0003-entry-writes-are-changes.md)) is untouched.

## Alternatives and consequences

- **A separate tool.** The house page gives each data source its own tool. A
  shared cache needs something that is always running, and for this team that
  is `knowledgebase-server`.
- **A cache in each client.** Every client would ask the same questions and
  spend its own limit, against the etiquette.
- **Copying whole vendors.** The API allows full listings of five vendors a
  month and marks them with synthetic products. Asking only for what people
  need avoids both.
- **Answering from products seen in other answers.** Two vendors can use one
  product ID, and only eol.network knows whether they do. A cached answer
  therefore serves its own query only.
- **`POST /api/v1/match`.** It takes 100 models at once but needs a key, so we
  could not check its answers. It is the next step if long lists matter: the
  keyless limit is 10 new models a minute, or 60 with a key.
- **Cisco's EoX API** is authoritative, for one vendor, behind a contract
  login. **endoflife.date** is a good source for software, which eol.network's
  API does not cover. Either could be added beside this one.
- eol.network can change or disappear. Cached answers then go stale and new
  queries fail with a clear message; nothing else in knowledgebase depends on it.
