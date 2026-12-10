# 17 — AI-assisted entry drafting

Status: done
Depends on: 15
Owner: OpenCode

## Goal

Let an approved contributor ask an explicitly configured model for a
reusable entry suggestion, then edit and submit it for normal human review.

## Work

- [x] Resolve [ADR 0016](../docs/adr/0016-ai-assistance-and-mcp.md). Add
      off-by-default adapters for one cloud provider and an optional locally
      hosted model endpoint; choose and document supported providers at
      implementation time. Configuration and URLs come from the operator,
      not user prompts. No real provider is required by CI. Credentials are
      not stored in the database, output or logs.
- [x] Add a type-aware editor action for a prompt and explicitly selected
      context. Before sending, show the chosen provider/model and exact
      categories of data leaving the server; require user action. Do not
      send scans, hosts, files, secrets or whole entries automatically.
- [x] Offer an optional best-effort local secrets preflight with clear
      scanned/not-scanned results. It is advisory, not a prerequisite, and
      must not claim to find all sensitive data.
- [x] Parse and bound untrusted provider output, show the suggestion in an
      editable form and preserve user input on errors. Validate against the
      selected type; the server's ordinary submission and apply-time
      structural validation remain authoritative.
- [x] Track minimal provenance via a short-lived server-issued receipt tied
      to the initiating principal/session, not prompt or generated content.
      Mark the submitted change as AI-assisted; require an explicit human
      reviewer decision through an approved account's web session; reject
      service-token approval, force and apply-when-ready for marked changes.
      Accept a client declaration of agent assistance only to add these
      restrictions, never to clear them. Do not claim to detect external or
      manually pasted model output.
- [x] Bound concurrency, request/output size, timeouts and per-account usage.
      Audit generation metadata without prompts, outputs, secret values or
      unredacted provider errors. Show the actual policy-checks-disabled
      state and the limits of model-generated factual claims.
- [x] Document provider setup, egress/retention risk, opt-in data selection,
      failure handling, review, provenance and the optional scanner. Update
      API/schema, UI, security and operations design as implemented.

## Acceptance

- [x] Fake-provider tests cover disabled/unconfigured use, access controls,
      explicit disclosure and consent, timeouts, cancellation, quota,
      malformed/oversized output and unsafe HTML or prompt-injection text.
      Cover the cloud adapter and any implemented local adapter without
      allowing a user request to choose an arbitrary provider URL.
- [x] No provider call occurs before consent, and its payload contains only
      the selected prompt, type schema and explicitly selected context.
      Secrets scanning may be disabled or unavailable without blocking the
      generation; the interface says when no scan ran.
- [x] Generation by itself creates no entry or change. A submitted
      AI-assisted change has correct provenance, runs structural validation
      and the deployment's configured policy checks, refuses force and
      apply-when-ready, and requires a human review decision.
- [x] Provenance receipts cannot be replayed across sessions/accounts or
      forged; editing remains possible and expiry/failure never discards
      form input. Agent-declared assistance applies the same restrictions.
      Logs and error responses do not reveal prompts, completions or
      credentials.
- [x] Tests include full and checks-disabled modes and a provider outage;
      no real account, model endpoint, scan or secret is needed in CI.
- [x] `go test ./internal/server/... ./internal/domain/...` and
      `scripts/check.sh` pass; full and slim container CI are green.

## References

- `.design/07-review-pipeline.md`, `.design/08-checks.md`
- `.design/14-security.md`, `.design/19-collaboration-and-assistance.md`
- `docs/adr/0016-ai-assistance-and-mcp.md`

## Notes

- The drafting portion of ADR 0016 selects OpenAI Chat Completions
  (`internal/assist`). The endpoint is fixed in code and redirects are
  refused; the operator sets only `ai.enabled`, `ai.model` and the
  environment-only `KNOWLEDGEBASE_AI_OPENAI_API_KEY`. The optional locally hosted
  endpoint is not implemented. The MCP portion of the ADR remains for step 18.
- The provider receives the prompt, the type's generated schema without
  field defaults, its relation constraints and the excerpts the author typed,
  nothing else. Output is decoded strictly, checked against the type and only
  fills empty fields of the editable form; it never creates an entry or change.
- A draft receipt is 256 random bits, stored hashed, valid for 30 minutes and
  bound to the account session and a reserved new-entry ID
  (`assisted_drafts`, migration 0003). It can be renewed in that session
  without another provider call. The reservation means an API call or an
  edited form cannot submit that entry without its provenance. The draft's
  change ID is derived from its entry ID, so a retried submission returns the
  same change.
- A change's `assistance` member is immutable. `agent_assisted: true` on
  `POST /api/v1/changes` records an agent declaration; `/api/v1/info`
  advertises `agent-assistance-v1` for step 18 to check. Approving, rejecting
  or forcing a marked change with a bearer token or a token UI session answers
  403 `permission` (new `store.ErrPermission`); the approving account session
  and its review grant are rechecked in the decision transaction.
- An audit row is written before each provider call and on success, with the
  provider and model only. Limits: two concurrent generations, a per-account
  bucket of four a minute with a burst of two, 40-second deadline, 12 KiB
  prompt, 32 KiB excerpts, 256 KiB request and response.
- Tests: `TestOpenAIPayloadAndValidSuggestion`,
  `TestOpenAIRejectsUntrustedResponses`, `TestOpenAICancellationAndInputBounds`,
  `TestOpenAITimeoutAndRedirect`, `TestPreflightIsAdvisory`,
  `TestAssistedDraftConsentReceiptAndReview`,
  `TestAssistedDraftDisabledOutageQuotaAndCSRF`,
  `TestAssistedDraftChecksDisabledIsExplicit`,
  `TestAssistedDraftReceiptSurvivesServerRestart`,
  `TestAssistedDraftGlobalConcurrency`,
  `TestAgentAssistedReviewRequiresAccountSession`,
  `TestAssistedStoreRejectsRevokedOrUnprivilegedReviewer`,
  `TestAssistedChangeRecordSchema` and `TestAIConfiguration`.
- Verification: `go test ./internal/server/... ./internal/domain/...` passed,
  and `scripts/check.sh` passed on a copy identical to this tree. The full and
  slim images were built with `docker compose up -d --build --wait` and passed
  `scripts/container-smoke.sh` (with `--slim` for `WITH_CHECKS=0`), the same
  steps as the CI container jobs, run locally. GitHub Actions has not yet run
  on this commit.
- The drafting items added to `docs/admin-ui-checklist.md` have not had a
  browser pass; step 14's UI review covers them.
