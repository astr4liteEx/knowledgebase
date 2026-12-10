# 01 — Repository scaffold

Status: **done**
Depends on: —
Owner: design session (2026-11-28)

## Goal

A local git repository with the design, the build plan, the house files, two
compiling stubs and a green `scripts/check.sh`. No feature implementation.

## Work

- [x] `git init -b main`; delete the stray `microsoft.gpg`; no remote.
- [x] `.gitignore`, `.gitattributes`, MIT `LICENSE`, README stub.
- [x] `go.mod` with module `github.com/astr4liteEx/knowledgebase`, Go 1.27.
- [x] Stub `cmd/knowledgebase` and `cmd/knowledgebase-server` with `help`, `version`, `--describe`.
- [x] `internal/version` with the link-time `Value`.
- [x] `scripts/check.sh`: gofmt, `go mod tidy -diff`, vet, race tests,
      static build and version smoke.
- [x] `.github/workflows/ci.yml` calling `scripts/check.sh`.
- [x] `.design/` (decision register and 18 documents).
- [x] `.build/` (this plan).
- [x] `docs/adr/0001`–`0010`, `GLOSSARY.md`, `AGENTS.md`,
      `docs/agents/issue-tracker.md`, `docs/agents/domain.md`.
- [x] Commits: scaffold, design, build plan.

## Acceptance

- [x] `scripts/check.sh` passes from a clean clone.
- [x] `go build ./...` and `go test ./...` pass.
- [x] `knowledgebase help`, `knowledgebase version`, `knowledgebase --describe` and the server equivalents
      work and exit 0; bare names exit 2.
- [x] `.design/` and `.build/` are tracked, not ignored.
- [x] `git status` is clean; the scaffold, design and build commits are
      present in `git log`.
- [x] No remote and no real client data.

## Notes

- At the time, sibling repositories ignored their local agent instructions,
  `docs/adr/` and `.scratch/`. This repository deliberately tracks `AGENTS.md`,
  `docs/adr/`, `.design/` and `.build/`; the design is meant to be reviewed
  and carried forward.
- staticcheck and govulncheck are added with the first real packages in step
  02/13; the scaffold check is deliberately dependency-free.

## References

- `.design/README.md`
- `.design/02-architecture.md`
- `docs/agents/issue-tracker.md`
