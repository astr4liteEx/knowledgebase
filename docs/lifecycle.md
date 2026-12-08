# Hardware lifecycle lookups

`kb lifecycle get` says when a hardware product stops being sold and
supported. `kb-server` gets the dates from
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
| `lifecycle.enabled` | `KB_LIFECYCLE_ENABLED` | Off unless true |
| `lifecycle.user_agent` | `KB_LIFECYCLE_USER_AGENT` | How the server names itself to eol.network; the default, `lifecycle-lookup/1.0`, identifies nobody |
| — | `KB_LIFECYCLE_API_KEY` | Optional eol.network API key; environment only |

eol.network [asks](https://eol.network/aup) automated clients for a User-Agent
with a project name and a contact, so that it can reach you before it blocks
you. What you disclose is your choice, so kb does not fill it in.

No key is needed. Without one, eol.network allows 10 requests a minute from
one address; a [free key](https://eol.network/register) raises that to 60. Only
queries that are not cached count.

With compose, set the variables in `.env`. `kb server info` lists the
`lifecycle` capability once lookups are on. Any token with `read` can use them.

## Look something up

```sh
kb lifecycle get WS-C2960X-48FPD-L
kb lifecycle get "FortiGate 60E" "Cisco ISR4331/K9"
kb lifecycle get --vendor "Palo Alto" PA-220
jq .model inventory.jsonl | kb lifecycle get
```

Name a product ID where you can. Case, spaces, hyphens and a leading vendor
name do not matter. Quote a model that has spaces. One product is shown in
full on a terminal and several as a table; a pipe gets one record each:

```json
{"kind":"kb-lifecycle","schema_version":1,"query":"WS-C2960X-48FPD-L","match":"exact","vendor":"cisco","vendor_name":"Cisco","product_id":"WS-C2960X-48FPD-L","name":"Catalyst 2960-X 48 GigE PoE 740W, 2 x 10G SFP+, LAN Base","product_type":"chassis","series":["Catalyst 2960-X series"],"status":"end_of_sale","announced":"2020-10-31","end_of_sale":"2022-10-31","end_of_software_maintenance":"2023-10-31","end_of_security_support":"2027-10-31","end_of_support":"2027-10-31","replacement":"C9200L-48P-4X","source":{"name":"eol.network","url":"https://eol.network/cisco/catalyst-2960-x-series/WS-C2960X-48FPD-L","document":"EOL13603","title":"End-of-Sale and End-of-Life Announcement for the Cisco Catalyst 2960X Product Family","collected_at":"2026-11-07T20:12:53Z"},"fetched_at":"2026-12-08T21:19:40Z"}
```

## Read the answer

**Check `match` first.** `exact` is the product you named. `similar` is a
product the search found instead, and kb warns about it. Its dates may not be
your product's dates: asking for a `UAP-AC-PRO` finds only the
`UAP-AC-IW-PRO`.

**No record does not mean supported.** eol.network mostly lists products whose
end has been announced. It has few servers, and its API leaves software out.
kb warns, and prints a `problem` record with the rule `exists`.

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
jq .model inventory.jsonl | kb lifecycle get > lifecycle.jsonl
jq -c 'select(.status == "end_of_life" and .match == "exact")
  | {query, end_of_support, link: .source.url}' lifecycle.jsonl
```

Then look at what was not answered exactly:

```sh
jq -r 'select(.match == "similar") | .query' lifecycle.jsonl | sort -u
jq -r 'select(.kind == "problem") | .message' lifecycle.jsonl
```

A long list of new models reaches the limit on requests. kb says so, waits and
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
| Nothing is cached and the request limit is reached | 429 with `Retry-After`; `kb` waits when that is two minutes or less, and otherwise exits 3 |
| Nothing is cached and eol.network is down or refuses the server | 503 with `Retry-After`; exit 3. The server log has the status and eol.network's error code |
| More than 50 similar products | The first 50 and the total; name the model more fully |
| More than 5,000 cached answers | The ones fetched longest ago are dropped |

## How good is the data?

Before adding it, we compared 212 products with three vendors' own tables and
16 milestones with two Cisco notices. Every date agreed. That is four vendors
of the 244 it covers, so a date from another may still be wrong. The check, the
weaknesses it found and what kb does about them are in
[ADR 0023](adr/0023-lifecycle-lookups-through-the-server.md).

kb leaves out two things eol.network sends. Its known exploited CVEs are
attached by vendor rather than by product, so a firewall can carry a CVE that
only affects switches. For Fortinet, its end of software maintenance is really
the last day to extend a support contract.

If you use a date in a report, cite the vendor's notice. eol.network asks to be
credited too; the record's `source.url` is enough. Send it corrections at
[eol.network/contribute](https://eol.network/contribute).
