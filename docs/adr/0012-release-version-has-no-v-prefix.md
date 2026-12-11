# 0012 — The release version has no v prefix

Status: accepted (2026-11-30)

## Context

Release tags are `v0.1.0`, but the binaries and images name the version
`0.1.0`. The tag is a git ref; the version is a value users read in
`knowledgebase version`, archive names and image tags. Keeping the `v` in both makes
archive names `kb_v0.1.0_linux_amd64.tar.gz` and image tags `:v0.1.0`, which
do not match the house examples or the acceptance for v0.1.

## Decision

A `v*` tag is the release trigger. `scripts/release.sh` strips the `v` for
`internal/version.Value`, archive names, extension versions, image tags and
the compose default. `knowledgebase version` and `knowledgebase-server version` report `0.1.0`; the
GitHub release is tagged `v0.1.0`. The release script accepts
`internal/version.Value` as `0.0.0-dev`, `0.1.0` or `v0.1.0` so an
intermediate source tree is not a trap, but stamps the numeric form.

## Alternatives

- **Keep the `v` everywhere.** One string, but it produces `knowledgebase v0.1.0` and
  `kb_v0.1.0_…`, against the accepted output and naming.
- **Tag without the `v`.** Loses the common git convention and the release
  workflow's simple `v*` filter.

## Consequences

- Users see `0.1.0` in binaries, archives and images, and `v0.1.0` in git
  and the release page.
- The release script owns the conversion; nothing else parses the tag.

## Update (step 02.5)

The release is one local archive and one `knowledgebase` binary. Image tags,
the compose default and `knowledgebase-server version` are removed with the
container and two-binary packaging; the tag-to-version rule is unchanged.
