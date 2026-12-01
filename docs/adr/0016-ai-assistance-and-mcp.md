# 0016 — AI assists proposals; MCP uses existing authority

Status: accepted for AI-assisted drafting, implemented in step 17; the local
MCP portion remains proposed until step 18.

## Context

The owner wants AI suggestions for entries and an MCP integration. Cloud
models are acceptable for initial generation; an input secrets pass is
useful but not required. Generated material can be wrong, contain
instructions, or disclose sensitive input before any review takes place.

## Decision

Make web generation optional and disabled until configured, with an
operator-configured cloud provider and an optional local-model endpoint. A
person chooses the type, prompt and selected context, sees the configured
provider and model and the outbound-data warning, edits the result and submits
a normal change. Keep generation and entry publication separate. An optional local
secrets scan warns when available but is not described as a guarantee or a
prerequisite. Do not log prompt/response content or credentials.

Record minimal provenance for generation through kb. AI-assisted proposals
need an explicit reviewer decision through an approved account's web
session; the initial design disallows service-token approval, force and
apply-when-ready for those proposals. A client declaration of agent
assistance adds the same restrictions and cannot remove them. Structural
validation always runs and policy checks reflect the actual deployment; slim
mode remains visibly checks-disabled. Manual paste or external model use
cannot reliably be detected, so provenance is not a universal guarantee
about content or proof that a reviewer is human.

Provide a local stdio MCP server, read-only by default, with explicit opt-in
for proposals only. It uses the configured kb credentials and existing
service/API permissions, not direct SQLite access. It exposes no approval,
force, administration or arbitrary execution tool. Hosted MCP is later,
opt-in, and requires a separate network/authentication threat review.
GitHub OAuth identity is not itself an MCP authorization server.
See [design 19](../../.design/19-collaboration-and-assistance.md) and
[steps 17–18](../../.build/README.md).

### Step 17 implementation choices

- The first provider is OpenAI's Chat Completions API, with an operator-chosen
  model and process-only credential. It is disabled unless explicitly enabled
  and configured. No local-model endpoint is implemented in this step. Provider
  HTTP redirects are refused and requests and responses are bounded; fake
  providers are used in tests.
- The new-entry editor sends only the prompt, the selected type's field and
  relation schema, and excerpts explicitly supplied by the author. A local
  best-effort secrets preflight is optional and is not a guarantee.
- Provenance records contain no prompt or response. Generation receipts bind
  the initiating principal, browser session and editor draft; submission
  persists the assistance mark with the change. Agent declarations add the
  same restrictions and cannot remove recorded provenance.
- Approval or rejection of a marked change requires a current approved
  account web session with review permission, checked again inside the
  decision transaction. API token decisions and force answer 403
  `permission`, and apply-when-ready is unavailable for marked changes. Withdrawal does not publish. Imports remain
  a separate exception.

## Alternatives and consequences

- Autonomous publication is rejected: it would evade meaningful human
  review, even if structural validation still ran.
- A mandatory secrets scanner would contradict the owner's desired
  availability and still would not prove that data is safe to send.
- The model provider receives the disclosed prompt/context whether or not a
  change is ever submitted. Explicit consent, bounds, error handling and
  provider configuration are required.
- MCP tool restrictions do not reduce the authority of a token used outside
  MCP; a dedicated least-privilege personal token is recommended.
