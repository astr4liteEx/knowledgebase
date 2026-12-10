# 13 — Packaging, CI, release and docs

Status: done
Depends on: 07, 08, 11, 12
Owner: agent

## Goal

A shippable v0.1: pinned checker versions, full and slim images, compose,
install/release scripts, CI including a container smoke test, the user-facing
README and guides, seed data and a demo.

## Suggested order

1. `versions`, Dockerfile, compose, healthcheck: a working container.
2. install/release scripts, version stamping, CI container job.
3. Seed data, README/guides, demo tapes.

## Work

- [x] `versions` file:
  - knowledgebase version source note; prosecheck release version, per-arch URL and sha256;
  - backend set/version references (prosecheck's own pin file);
  - no version named anywhere else.
- [x] `Dockerfile`:
  - Go build stage (CGO off, trimpath, ldflags version);
  - optional checks stage: download prosecheck, verify sha256, `prosecheck setup`
    into a fixed backend directory;
  - runtime `debian:bookworm-slim`, CA certs, non-root UID/GID 10001, copy
    binaries/schema/seed/assets/backends;
  - `WITH_CHECKS=1` full image; `WITH_CHECKS=0` slim image;
  - `HOME`/`PROSECHECK_BACKENDS` set so checks find backends;
  - healthcheck via `knowledgebase-server healthcheck`.
- [x] `compose.yaml` and `.env.example`:
  - image tag, data/backups volumes, config mount, read-only rootfs,
    tmpfs, cap drop, no-new-privileges, healthcheck, restart policy;
  - documented tailnet/TLS options.
- [x] `scripts/install.sh` (client/server binaries to `--prefix` or
      `~/.local/bin`), `scripts/release.sh` (dirty/tag checks, reproducible
      archives with `bin/`, `schema/`, `seed/`, `compose.yaml`, `install.sh`,
      README, LICENSE, SHA256SUMS), `scripts/dev.sh` (local server+client
      against a temp data dir).
- [x] Version stamping and `--version` on both binaries; release refuses a
      mismatch between tag and `internal/version.Value`/the version source.
- [x] CI:
  - extend `scripts/check.sh` with staticcheck, govulncheck, schema/golden
    tests and the client/server end-to-end;
  - a container job: build full image, compose up, `/readyz`, login, read,
    proposal, check, approve, sync, backup/restore smoke;
  - a slim-image job that starts with checks disabled.
- [x] Seed and demo:
  - `knowledgebase-server seed --demo` (or init flag) loads the seeded types/keys and
    hand-written sample entries;
  - `docs/demo/*.tape` and `setup.sh` for quick start, proposal, pipeline and
    render; re-record after output stabilises.
- [x] Documentation:
  - full README per the house order: overview, install, quick start,
    commands, records, extensions, settings, exit codes, recipes,
    development;
  - `docs/type-authoring.md`, `docs/checks.md`, `docs/deployment.md`,
    `docs/backup-restore.md`, `docs/api.md` (or OpenAPI), `docs/pipeline.md`;
  - update `GLOSSARY.md` with any new terms;
  - `.design` and `.build` links remain correct.
- [x] Release workflow on `v*` tags: build archives, checksums, images,
      release notes from the annotated tag.

## Acceptance

- [x] `docker compose up -d` builds/starts the full image, becomes healthy,
      and completes a login → read → propose → approve → sync flow.
- [x] The slim image starts with checks disabled and reports that clearly.
- [x] `scripts/release.sh` on a `v0.1.0` tag produces both Linux archives,
      checksums, and images reproducibly; the binaries report `0.1.0`.
- [x] `scripts/check.sh` runs staticcheck/govulncheck and the end-to-end test;
      a missing audit tool fails.
- [x] README commands are copy-paste correct against a fresh compose server.
- [x] The demo tape shows the Nessus fixture pipeline and the admin review
      without real data.
- [x] Seed data contains no client content and uses documentation addresses.
- [x] `knowledgebase help` lists `knowledgebase-stats`; install puts it on `PATH`.

## Notes

- prosecheck 0.1.0 is the current release at design time; verify the tag, URL,
  sha256 and backend set before pinning. The image build is the only place
  that downloads it.
- The full image is the default because the review pipeline is the product;
  the slim image is for deployments that already manage checker binaries.
- Do not publish an image with `latest` in compose or docs; pin the version.

## References

- `.design/13-operations.md`
- `.design/15-testing-and-release.md`
- `.design/14-security.md`
- `../../conventions/cli-tools.md` (repository and release)

## Result

Tests run on 2026-11-30:

- `scripts/check.sh`: formatting, tidy, pins, vet, staticcheck, govulncheck,
  race tests, the real client/server end-to-end run and the release snapshot
  all passed.
- `docker compose up -d` built the full image from a clean volume, `/readyz`
  became green, and the README login → read → propose → approve → sync flow
  passed. `scripts/container-smoke.sh` added a check with real prosecheck,
  approved it and completed a backup/restore drill.
- `WITH_CHECKS=0 docker compose up -d` built the slim image; it logged the
  warning, reported `checks.disabled` and `checks-disabled`, recorded one
  skipped check, and passed the same smoke flow with `--slim`.
- A local annotated `v0.1.0` tag on the step commit produced
  `kb_0.1.0_linux_amd64.tar.gz` and `..._arm64.tar.gz` twice with identical
  `dist/SHA256SUMS`. `knowledgebase version` and `knowledgebase-server version` reported `0.1.0`,
  and the stamped `knowledgebase-stats` reported `0.1.0`. `scripts/release.sh --images`
  built both image variants from the same tag; both report `0.1.0`, run as
  `10001:10001` and carry the version label. The test tag was deleted after
  the check; the release workflow creates the real one.
- `scripts/install.sh --prefix <tmp>` put `knowledgebase`, `knowledgebase-server` and `knowledgebase-stats` on
  the prefix's `bin`; `knowledgebase help` listed the extension and its version.
- The demo tapes were recorded from `docs/demo/setup.sh` with invented data:
  quick start, proposal, admin review/approval, the Nessus pipeline and navi
  and Arsenal renders.

Notes:

- The numeric release version is the tag without its `v` (ADR 0012), so
  archives and images use `0.1.0` and `knowledgebase version` matches the acceptance.
- The slim image's disabled state is deliberate, not a missing-binary side
  effect (ADR 0011). The full image's entrypoint finds
  `/usr/local/bin/prosecheck`; the slim one sets `KNOWLEDGEBASE_CHECKS_DISABLED=1`.
- The source `compose.yaml` uses `pull_policy: build` so `docker compose up -d`
  builds the checkout. Release archives get a generated compose without the
  build section and pull the pinned image.
- The demo's admin tape uses the CLI review queue because VHS records a
  terminal; the admin UI calls the same service.
- The compose smoke found that a duplicate slug could validate against the
  change's own overlay and fail at the unique constraint. The overlay now
  exposes the published owner of a slug, and the approval returns 409. This
  was fixed with the step because the acceptance flow for a repeated smoke
  run depends on it.
- `.design/13` also had `log.requests`, which the server refuses alongside the
  two fixed limits; all three left the example.
