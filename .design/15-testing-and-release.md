# 15 — Testing and release

## Test layers

| Layer | What it covers | Where |
| --- | --- | --- |
| Unit | Domain validation, IDs/slugs, canonical bytes, diffs, template functions, defaults, key extraction, config parsing, table rendering. | `internal/domain`, `internal/render`, `internal/cli` |
| Store | Migrations, entries/types/keys/links, revisions, changes, apply atomicity, FTS, tombstones, sync cursor, tokens, audit. | `internal/store` with temp SQLite |
| Check runner | Staged directories, env scrub, exit codes, problem mapping, stages, timeouts, force-after-apply, the workers bound. | `internal/check` with fake scripts |
| Operations | Backups while serving, sidecars, retention, hooks, the scheduler, restore drills, export goldens, import round trips and conflicts, settings precedence, the data directory lock. | `internal/backup`, `internal/transfer`, `internal/settings`, `internal/datalock`, `cmd/knowledgebase-server` |
| API | Handlers, auth matrix, CSRF, pagination, lookup, sync, error mapping, idempotency, limits. | `internal/server` with `httptest` |
| CLI in-process | `run` with in-memory streams, flags, config precedence, records, exit codes, table vs JSON. | `internal/cli` |
| Client/server | A real `httptest` server and a real client with a temp cache: propose, check, approve, sync, match, offline. | `internal/client`, `testdata` |
| Admin UI | Template rendering and key states, permission tests, form validation, XSS fixtures. | `internal/server` (`ui_*_test.go`); templates in `web/` |
| Conformance | The `.design/10-cli.md` checklist for every command and extension. | `scripts/check.sh` / tests |
| Container | Build the image, start compose, `/readyz`, one client flow, backup/restore. | CI container job |
| Pipeline | `nessie` fixture → `knowledgebase match --emit finding` → validate against report's schema (or run `report validate -` when report is present). | `testdata`, optional CI |

## Fixtures and safety

- Never commit real scans, reports or client content. Use documentation
  addresses and `example.test`.
- A Nessus `nessus-result` fixture is hand-written in JSON Lines (not XML);
  knowledgebase reads records, not scans.
- Seed entries are generic examples written for the repository.
- Provider-shaped tokens in tests are built at run time, never committed as
  literals, so secret scanners stay quiet.
- Test temp directories are created under `t.TempDir()`; no test writes the
  repository or the user's XDG directories.

## `scripts/check.sh`

Everything CI runs, in order:

1. `gofmt -l` (fail on any output).
2. `go mod tidy -diff`, and `docs/dependencies.md` against the modules the
   binaries link.
3. `go vet ./...`.
4. staticcheck (pinned in a `tools` module or installed by CI).
5. `go test -race ./...`.
6. Schema tests: every record kind emitted validates against `schema/`.
7. Golden tests for CLI records, API responses and seeded renders/emits.
8. `govulncheck ./...`.
9. Static build smoke: `knowledgebase version`, `knowledgebase-server version`, `--describe`.
10. Container smoke (separate CI job): build, compose up, `/readyz`, a
    client login/add/approve/sync/restore flow.

A missing audit tool fails the run; it does not skip. The scaffold's script
starts with steps 1–3, 5 and a build; later steps add the rest.

## Test cases per area

### Domain

- Slug generation, conflicts, input validation.
- Canonical bytes and rev stability across map order.
- Field constraints each kind; unknown fields; `x-*` preservation.
- Key normalisation and patterns; duplicates allowed; limits.
- Link relations, target types, cardinality, self-link, cleanup.
- Change ops, base revs, limits, idempotency.

### Store

- Migration from empty and from each version.
- Apply add/set/remove; revision rows; index/FTS updates; tombstone sync.
- Concurrent change apply: one wins, one stale; no partial state.
- FTS query and fallback; tag/key filters; pagination.
- Backup `VACUUM INTO` + integrity; restore into a fresh DB.
- Token/session/audit behaviour.

### Checks

- Fake checker for pass/warn/error/exit 3/timeout/malformed/huge/wrong kind.
- Stage order, stop-on-error, strict, optional, disabled.
- Problem mapping and dedupe; path with no entry stays change-level.
- Force: structural failure refused; policy failure applied with post-run
  problems; audit reason.
- Prosecheck preset against a hand-written entry; missing backend → failed.
- HTTP checker pass/problems/500/timeout/redirect refusal.

### API

- Auth: no token, bad token, revoked, insufficient scope, force.
- CSRF: cookie POST without/with token; bearer exempt.
- Change create/idempotency/stale/approval/rejection/force.
- Sync delta, tombstones, full, batching, unknown cursor.
- Lookup batching, caps, type filter, pending visibility.
- Admin config endpoints and revision conflicts.
- Error envelope and request IDs.

### CLI

- Every command's `--help` and `--describe`.
- Bare/noun/action usage and exit 2.
- Records vs tables; `--json`; pipe EPIPE.
- Config precedence and unknown keys.
- `entry get/add/set/unset/remove`; stdin values; `--if-rev`; dry-run.
- Pending overlay, rejection, approval, stale.
- `match` groups, missing keys, dedupe, emit errors.
- `render` formats, selection scope, output cap.
- `sync`/offline/cache verify/clear; corrupted cache.
- Completion candidates.
- `lifecycle get` against a fake eol.network: exact, similar and missing
  products, refused addresses and records, waiting out a limit, stale answers,
  and a server without lookups. No test contacts the real service.
- `knowledgebase mcp` with the SDK's in-process client against a test server: every
  tool, schema refusals, result and message bounds, concurrency and
  cancellation; read-only mode without write tools; proposals marked,
  rev-checked and refused to token decisions; revoked and downgraded tokens;
  a server without `agent-assistance-v1`; and through `knowledgebase`'s entry point on
  in-process pipes, stdout that is only MCP messages and the exits on EOF,
  signals, a closed stdout and bad input.

### Admin UI

- Each page renders with empty, populated and error states.
- Forms validate and preserve input on error.
- Reviewer permissions; CSRF; session expiry.
- Diff rendering and Markdown sanitization (XSS fixtures).
- Check polling and force dialog warnings.

## Golden files

- `testdata/golden/<case>.jsonl` and `.err` for CLI records and messages.
- `UPDATE_GOLDEN=1` rewrites; the diff is reviewed.
- API goldens for each response shape.
- Render/emit goldens per seeded type with a fixed clock.
- A change to a golden is a contract change; update docs and schemas in the
  same commit.

## Performance checks

- Generate 20,000 entries; measure:
  - full sync, incremental sync;
  - `entry get --type` and FTS query;
  - lookup of 10,000 key values;
  - apply of a 500-op change;
  - backup of the resulting DB.
- Targets on a laptop: full sync under 10 s, lookup under 200 ms, apply under
  2 s, backup under 5 s. These are guardrails, not promises; record the
  numbers in the step that adds each path.
- Memory: server under 256 MiB with 20,000 entries, excluding check backends.

## CI

`.github/workflows/ci.yml` installs Go from `go.mod`, runs
`scripts/check.sh`, and has full and slim container jobs. Each builds its
image, starts compose, waits for `/readyz` and runs the same client flow;
the slim job also checks the disabled-checks report. No job needs a real scan
or a network service. prosecheck is either installed from the pinned release in
the image or faked in unit tests; the full container job uses the real
bundled prosecheck.

## Release

- One version source: `internal/version.Value`, stamped by
  `scripts/release.sh` from the `v*` tag without its `v` with
  `-ldflags "-X github.com/astr4liteEx/knowledgebase/internal/version.Value=<version>"`.
  A `v0.1.0` tag makes both binaries report `0.1.0`.
- `release.sh` refuses a dirty tree, a non-`v*` tag, or a tag mismatch.
- Archives: `kb_<version>_linux_<arch>.tar.gz` for `amd64` and `arm64`,
  containing `bin/knowledgebase`, `bin/knowledgebase-server`, `schema/`, `seed/`, `compose.yaml`,
  `install.sh`, `README.md`, `LICENSE` and `SHA256SUMS`.
- Build static with `CGO_ENABLED=0 -trimpath`; reproducible tar flags.
- Container images `ghcr.io/astr4liteex/knowledgebase:<version>` and
  `:<version>-slim`, multi-arch, with the prosecheck pins baked in the full image.
  The release workflow builds and pushes both. `scripts/release.sh` builds the
  archives and, with `--images`, the same two images locally for a check.
- A GitHub release publishes the archives, checksums and notes from the
  annotated tag.
- The CI container jobs run the full image through compose and the smoke
  flow, and start the slim image to check that it reports disabled checks.

## Demos

Record VHS tapes from `docs/demo/*.tape`:

- quick start: `knowledgebase-server init`, `knowledgebase server login`, `knowledgebase entry get`;
- proposal: `knowledgebase entry set`, `knowledgebase change get`, approval, sync;
- pipeline: nessie fixture → `knowledgebase match` → report;
- render: navi and Arsenal exports;
- admin: the review queue, its checks and an approval. The recorded tape uses
  the CLI; the admin UI calls the same service.

A shared `setup.sh` builds the invented data and a `common.tape` holds the
shared settings. Re-record when output changes.

## Conformance and acceptance for v0.1

- [ ] `scripts/check.sh` green from a clean clone.
- [ ] Container image starts with compose, `/readyz` green, one client flow.
- [ ] The Nessus-to-report pipeline produces valid findings with targets.
- [ ] A type, key, check set and entry can be created entirely in the UI.
- [ ] Proposal → checks → approve → sync → offline read works.
- [ ] Force refuses a structural failure and audits a policy bypass.
- [ ] Backup and restore drill matches counts and content.
- [ ] No real client data or secrets in the repository; `govulncheck` clean.
- [ ] CLI conformance checklist passes for every command.
- [ ] README, `.design`, `.build` and ADRs agree with the behaviour.
