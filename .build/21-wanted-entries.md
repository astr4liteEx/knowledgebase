# 21 — Wanted entries

Status: todo
Depends on: 14, 15, 17
Owner: -

## Goal

Help the team identify reusable knowledge gaps without storing or
transmitting raw scans or engagement context.

## Work

- [ ] Add an opt-in way for `knowledgebase match` to submit unmatched normalized key
      values and key-definition names. Default matching, `--report-missing`
      and offline mode remain read-only; no background reporting.
- [ ] Show exactly what will be sent and require explicit consent, including
      an intentional non-interactive option. A key value can itself contain
      sensitive data; don't claim a key or scanner label is automatically
      public. Never submit raw input records, hosts, ports or scan context.
- [ ] Bound and authorize batches; add idempotency so retrying one report
      cannot inflate counts. Define occurrence as one explicitly reported
      distinct key value per run, not host count.
- [ ] Add a list ranked by report count, filtering, dismiss/reopen and a
      link to create an entry or open the AI drafting form. Recheck whether
      a matching published entry now exists; creation still goes through a
      normal reviewed change.
- [ ] Define retention, account/service principal visibility, API/CLI
      records and schemas, migration, backup/restore and export policy.
      Update the glossary, correlation, security and operator docs.

## Acceptance

- [ ] Nothing is written to the server without the opt-in and consent.
      Fake input containing hosts, ports, arbitrary fields and secret-like
      text proves the outbound body contains only allowed key/value fields.
- [ ] Repeated retries of one report count once; separate intentional runs
      are counted as specified. Malformed, unauthorized, excessive or
      conflicting batches fail safely.
- [ ] Resolving, dismissing and reopening a wanted entry is authorized and
      auditable. Starting a draft makes no entry; only an approved change
      publishes it.
- [ ] Offline/read-only operation, normal match exit codes, JSON Lines and
      backup/restore continue to work. No real scan or client data is used.
- [ ] `go test ./internal/cli/... ./internal/server/... ./internal/store/...`
      and `scripts/check.sh` pass; relevant container CI is green.

## References

- `.design/06-correlation-and-matching.md`, `.design/10-cli.md`
- `.design/19-collaboration-and-assistance.md`
