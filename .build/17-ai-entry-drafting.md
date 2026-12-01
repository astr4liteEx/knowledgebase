# 17 — AI-assisted entry drafting

Status: in-progress
Depends on: 15
Owner: OpenCode

## Goal

Let an approved contributor ask an explicitly configured model for a
reusable entry suggestion, then edit and submit it for normal human review.

## Work

- [ ] Resolve [ADR 0016](../docs/adr/0016-ai-assistance-and-mcp.md). Add
      off-by-default adapters for one cloud provider and an optional locally
      hosted model endpoint; choose and document supported providers at
      implementation time. Configuration and URLs come from the operator,
      not user prompts. No real provider is required by CI. Credentials are
      not stored in the database, output or logs.
- [ ] Add a type-aware editor action for a prompt and explicitly selected
      context. Before sending, show the chosen provider/model and exact
      categories of data leaving the server; require user action. Do not
      send scans, hosts, files, secrets or whole entries automatically.
- [ ] Offer an optional best-effort local secrets preflight with clear
      scanned/not-scanned results. It is advisory, not a prerequisite, and
      must not claim to find all sensitive data.
- [ ] Parse and bound untrusted provider output, show the suggestion in an
      editable form and preserve user input on errors. Validate against the
      selected type; the server's ordinary submission and apply-time
      structural validation remain authoritative.
- [ ] Track minimal provenance via a short-lived server-issued receipt tied
      to the initiating principal/session, not prompt or generated content.
      Mark the submitted change as AI-assisted; require an explicit human
      reviewer decision through an approved account's web session; reject
      service-token approval, force and apply-when-ready for marked changes.
      Accept a client declaration of agent assistance only to add these
      restrictions, never to clear them. Do not claim to detect external or
      manually pasted model output.
- [ ] Bound concurrency, request/output size, timeouts and per-account usage.
      Audit generation metadata without prompts, outputs, secret values or
      unredacted provider errors. Show the actual policy-checks-disabled
      state and the limits of model-generated factual claims.
- [ ] Document provider setup, egress/retention risk, opt-in data selection,
      failure handling, review, provenance and the optional scanner. Update
      API/schema, UI, security and operations design as implemented.

## Acceptance

- [ ] Fake-provider tests cover disabled/unconfigured use, access controls,
      explicit disclosure and consent, timeouts, cancellation, quota,
      malformed/oversized output and unsafe HTML or prompt-injection text.
      Cover the cloud adapter and any implemented local adapter without
      allowing a user request to choose an arbitrary provider URL.
- [ ] No provider call occurs before consent, and its payload contains only
      the selected prompt, type schema and explicitly selected context.
      Secrets scanning may be disabled or unavailable without blocking the
      generation; the interface says when no scan ran.
- [ ] Generation by itself creates no entry or change. A submitted
      AI-assisted change has correct provenance, runs structural validation
      and the deployment's configured policy checks, refuses force and
      apply-when-ready, and requires a human review decision.
- [ ] Provenance receipts cannot be replayed across sessions/accounts or
      forged; editing remains possible and expiry/failure never discards
      form input. Agent-declared assistance applies the same restrictions.
      Logs and error responses do not reveal prompts, completions or
      credentials.
- [ ] Tests include full and checks-disabled modes and a provider outage;
      no real account, model endpoint, scan or secret is needed in CI.
- [ ] `go test ./internal/server/... ./internal/domain/...` and
      `scripts/check.sh` pass; full and slim container CI are green.

## References

- `.design/07-review-pipeline.md`, `.design/08-checks.md`
- `.design/14-security.md`, `.design/19-collaboration-and-assistance.md`
- `docs/adr/0016-ai-assistance-and-mcp.md`
