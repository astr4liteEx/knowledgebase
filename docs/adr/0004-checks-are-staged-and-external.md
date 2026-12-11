# 0004 — Checks are staged, configured and external

Status: accepted (2026-11-28); updated 2026-12-11 (02.7)

## Context

The brief asks for a CI/CD-like pipeline, configurable globally and per data
category, with new check types possible. prosecheck already implements lint,
spelling, style and secrets around pinned backends and emits report `problem`
records. Hardcoding prosecheck in the KNOWLEDGEBASE would tie two release cycles together
and make other checks second-class.

## Decision

The pipeline has two layers:

1. **Structural validation**, built into the server, always runs and cannot
   be skipped: field schema, key format, link integrity, relation rules,
   slug and ID uniqueness, base revisions.
2. **Policy checks**, configured as reusable checks and ordered check sets:
   - `builtin` checks for KNOWLEDGEBASE-specific rules;
   - `command` checks that run a program in a staged directory and read report
     `problem` records.

A check set has stages. Checks in a stage run in parallel; later stages wait
when the set stops on error. Global checks and the type's checks both run,
unless the type opts out of inheritance.

prosecheck is shipped as the first `command` check preset, pinned by version in
the container image, not imported as a library.

## Update (02.7)

The `http` check kind is removed. `knowledgebase` makes no network request;
an operator's command checker may still use the network itself. Stored HTTP
check definitions are not deleted, but they no longer pass validation and a
run reports an unknown check kind until the check is edited to `builtin` or
`command`.

## Alternatives

- **Embed prosecheck packages in knowledgebase-server.** Fewer moving parts, but couples the
  releases, requires the backends at build time and gives custom checks a
  different shape.
- **Hardcode lint/spell/style/secrets.** Simple for the seeded types, but the
  brief's per-category configuration and other check types are lost.
- **Run checks only in the client.** Untrusted, inconsistent and impossible
  to enforce before publication.

## Consequences

- A checker can be any language; the contract is the staged directory,
  `problem` records and exit codes.
- The container either bakes the prosecheck binary and backends in (default) or
  is built slim and given prosecheck by the deployment.
- Structural validation is not a configurable check and cannot be disabled by
  a check set or by force.
- Check configuration has its own admin screens, validation and audit trail.
