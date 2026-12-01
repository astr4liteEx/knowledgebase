# 23 — Advisory AI review check

Status: todo
Depends on: 14, 17
Owner: -

## Goal

Offer optional, non-authoritative suggestions about a proposed change's
clarity, possible inaccuracies and remediation gaps.

## Work

- [ ] Design the exact integration with the existing configured check
      protocol; do not assume it can already send the right context or
      safely reach a provider. Document any new outbound-data boundary.
- [ ] Make the check opt-in and advisory by default. Show which change
      content and type information will be sent, require an admin to
      configure the provider, and keep provider credentials outside the DB,
      logs and check output.
- [ ] Bound context, output, time and concurrency. Parse model suggestions as
      untrusted problems, escape them, label them AI-generated and warn that
      they may be wrong. A timeout, missing provider or invalid answer must
      not be misreported as a passed fact check.
- [ ] Preserve existing structural validation and review decisions.
      Document the interaction with strict check sets and optional-check
      infrastructure failures; do not silently change approval policy.
- [ ] Update the checks, security and operations designs, docs and fake
      provider fixtures.

## Acceptance

- [ ] The check is absent or disabled unless an admin opts in. Fake-provider
      tests cover valid warnings, invalid output, refusal, timeout and
      unavailable service; no cloud credentials are needed.
- [ ] Outbound payload contains only the documented selected data; prompts,
      generated content, provider errors and credentials do not leak to
      logs. Malicious output cannot execute or alter a change.
- [ ] Optional-check failure and strict-set behavior match their documented
      policy. Structural failures never pass, with or without this check.
- [ ] `go test ./internal/check/... ./internal/server/...` and
      `scripts/check.sh` pass; relevant container CI is green.

## References

- `.design/08-checks.md`, `.design/14-security.md`
- `.design/19-collaboration-and-assistance.md`
- `docs/adr/0016-ai-assistance-and-mcp.md`
