# 18 — Open questions

None of these block the next build step. Each has a default so an implementer
can proceed; resolve it in the step that first needs the answer.

| # | Question | Default for v1 | Resolve in |
| --- | --- | --- | --- |
| 1 | Should check problems point at a field, not just an entry? | Entry-level by default; accept optional `x-kb-entry` and `x-kb-field` from custom checks; themis stays entry-level. | 06 |
| 2 | How does an admin acknowledge problems found after a forced apply? | Dashboard warning until the change is reverted or a later change touches the entry; no explicit "ack" in v1. | 07/12 |
| 3 | Is `kb entry revert` in v1? | Yes, admin scope, same change path; the UI also links to it from history. | 11 |
| 4 | `kb change get` default scope | Own changes; `--review` for the queue; `--all` for admin. | 11 |
| 5 | htmx version and pin | Vendor the current stable 2.x at step 07, record version and licence; no CDN. | 07 |
| 6 | themis version pinned in the image | 0.1.0 (current release at design time); pin in `versions` with sha256 and backend set at step 13. | 13 |
| 7 | Site name/branding in the UI | Fixed "kb" in v1; `site_name` setting is v1.1. | 07 |
| 8 | Tag metadata in sync | No; tags are strings derived from entries. Descriptions/aliases are v1.1. | 10/11 |
| 9 | FTS5 support in `modernc.org/sqlite` | Verify in step 04; fall back to indexed `LIKE` for `--query` if absent, with a warning in `status`. | 04 |
| 10 | Check problem count cap | 10,000 per run, then truncate with a problem saying so. | 06 |
| 11 | Import conflict policy | Refuse on ID/slug collision; `--dry-run` reports; no replace mode in v1. | 08 |
| 12 | `kb render --json` payload | Records with `{entry_id, format, content}`, not a path; `--out` is separate. | 11 |
| 13 | Cache read-through and pending visibility warning | Include own pending in `entry get`/`match`; one stderr line naming them; `--published-only` silences. | 10/11 |
| 14 | Backup post-hook contract | `backup.after` is a shell command with `$1` = backup path; timeout 10 min; output logged; failure does not delete the backup. | 08 |
| 15 | Admin UI type YAML: full editor or import only? | Both: structured editor plus an Advanced YAML tab; YAML-only is not acceptable for a v1 admin. | 07 |
| 16 | `kb-server` OpenAPI file | Hand-maintained `docs/api/openapi.yaml` generated from the shared route/DTO tests; not a runtime endpoint. | 05 |
| 17 | Entry history pagination | 50 revisions per request, newest first, `--limit` up to 500. | 10 |
| 18 | Check worker default parallelism | 2; configurable via process config; per-change budget 10 min. | 06 |

## Deliberately accepted risks

- Force can publish a secret; this is the owner's choice (ADR 0007). The UI
  must be loud about it.
- Checkers run as the server user and can read host files; check configuration
  is an admin trust boundary.
- The client cache and backups are unencrypted; protect the volume.
- FTS may fall back to `LIKE` if the driver lacks FTS5; search quality, not
  correctness, is affected.

## How to resolve

1. Add the answer to the relevant design document and, if it reverses a
   decision, an ADR.
2. Update the build step's acceptance criteria.
3. Delete the row here.
