# 13 — Packaging, CI, release and docs

Status: in-progress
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

- [ ] `versions` file:
  - kb version source note; themis release version, per-arch URL and sha256;
  - backend set/version references (themis's own pin file);
  - no version named anywhere else.
- [ ] `Dockerfile`:
  - Go build stage (CGO off, trimpath, ldflags version);
  - optional checks stage: download themis, verify sha256, `themis setup`
    into a fixed backend directory;
  - runtime `debian:bookworm-slim`, CA certs, non-root UID/GID 10001, copy
    binaries/schema/seed/assets/backends;
  - `WITH_CHECKS=1` full image; `WITH_CHECKS=0` slim image;
  - `HOME`/`THEMIS_BACKENDS` set so checks find backends;
  - healthcheck via `kb-server healthcheck`.
- [ ] `compose.yaml` and `.env.example`:
  - image tag, data/backups volumes, config mount, read-only rootfs,
    tmpfs, cap drop, no-new-privileges, healthcheck, restart policy;
  - documented tailnet/TLS options.
- [ ] `scripts/install.sh` (client/server binaries to `--prefix` or
      `~/.local/bin`), `scripts/release.sh` (dirty/tag checks, reproducible
      archives with `bin/`, `schema/`, `seed/`, `compose.yaml`, `install.sh`,
      README, LICENSE, SHA256SUMS), `scripts/dev.sh` (local server+client
      against a temp data dir).
- [ ] Version stamping and `--version` on both binaries; release refuses a
      mismatch between tag and `internal/version.Value`/the version source.
- [ ] CI:
  - extend `scripts/check.sh` with staticcheck, govulncheck, schema/golden
    tests and the client/server end-to-end;
  - a container job: build full image, compose up, `/readyz`, login, read,
    proposal, check, approve, sync, backup/restore smoke;
  - a slim-image job that starts with checks disabled.
- [ ] Seed and demo:
  - `kb-server seed --demo` (or init flag) loads the seeded types/keys and
    hand-written sample entries;
  - `docs/demo/*.tape` and `setup.sh` for quick start, proposal, pipeline and
    render; re-record after output stabilises.
- [ ] Documentation:
  - full README per the house order: overview, install, quick start,
    commands, records, extensions, settings, exit codes, recipes,
    development;
  - `docs/type-authoring.md`, `docs/checks.md`, `docs/deployment.md`,
    `docs/backup-restore.md`, `docs/api.md` (or OpenAPI), `docs/pipeline.md`;
  - update `GLOSSARY.md` with any new terms;
  - `.design` and `.build` links remain correct.
- [ ] Release workflow on `v*` tags: build archives, checksums, images,
      release notes from the annotated tag.

## Acceptance

- [ ] `docker compose up -d` builds/starts the full image, becomes healthy,
      and completes a login → read → propose → approve → sync flow.
- [ ] The slim image starts with checks disabled and reports that clearly.
- [ ] `scripts/release.sh` on a `v0.1.0` tag produces both Linux archives,
      checksums, and images reproducibly; the binaries report `0.1.0`.
- [ ] `scripts/check.sh` runs staticcheck/govulncheck and the end-to-end test;
      a missing audit tool fails.
- [ ] README commands are copy-paste correct against a fresh compose server.
- [ ] The demo tape shows the Nessus fixture pipeline and the admin review
      without real data.
- [ ] Seed data contains no client content and uses documentation addresses.
- [ ] `kb help` lists `kb-stats`; install puts it on `PATH`.

## Notes

- themis 0.1.0 is the current release at design time; verify the tag, URL,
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
