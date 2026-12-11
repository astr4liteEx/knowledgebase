# 0016 — AI assistance and MCP: removed

Status: **removed** (2026-12-10). Steps 17 and 18 implemented AI-assisted
entry drafting and a local MCP server, both under this ADR. Rehaul step 02.1
removed both features, their provider configuration and UI, the MCP SDK
dependency and the demo seed. This record preserves that history; it is not a
current feature description.

## Original decision (historical)

Make web generation optional and disabled until an operator configures a
provider. A person would choose the type, prompt and selected context, see
the provider and model and the outbound-data warning, edit the result and
submit a normal change. Generation and publication stayed separate. Minimal
provenance was recorded; prompts and responses were not.

A local stdio MCP server would be read-only by default, with explicit opt-in
for proposals. It used the configured knowledgebase credentials and existing
service/API permissions, not direct SQLite access, and exposed no approval,
force, administration or arbitrary execution tool. Hosted MCP was a later,
separate proposal.

## Removal

Removed in rehaul step 02.1, following the approved direction that KB has no
AI drafting and no MCP:

- The OpenAI adapter (`internal/assist`), `ai.enabled`/`ai.model` process
  settings, `KNOWLEDGEBASE_AI_*` environment variables, provider validation,
  web routes, templates, form state and tests are gone.
- The assisted-draft receipt table's code path is gone. The database
  migration remains so old databases keep the dormant table; nothing
  destroys or rewrites stored changes.
- `knowledgebase mcp`, its tools, tests, dependency, guide and e2e coverage
  are gone. The MCP Go SDK is no longer linked into either binary.
- The embedded demo seed and `--demo` on `init`/`seed` are gone. The sample
  entries survive only as the test fixture
  `internal/cli/testdata/demo-entries.jsonl`.
- Documentation, the build plan and the external guides no longer claim the
  features exist.

## What remains: agent-assisted provenance

`agent_assisted: true` on the change API is still accepted and recorded as
`assistance.source: "agent"` with the principal. Assistance is immutable for
the life of the change. An agent-assisted change needs an explicit decision
by an approved reviewer in an account web session; bearer-token decisions,
force and apply-when-ready answer 403 `permission`. `/api/v1/info` still
advertises `agent-assistance-v1` for clients that depend on this contract.

Provider provenance (`source: "provider"`, provider, model and generation
time) remains readable for changes written before this removal. Nothing
creates it now.

## Consequences

- Existing entries, changes and audit history are not deleted or migrated.
- Existing databases can be opened and used normally; the unused
  `assisted_drafts` table remains dormant unless a later cleanup decision
  removes it.
- A client that declared agent assistance keeps the stricter review path even
  though no in-product generation exists.
- Manual paste or an external assistant still cannot be detected; the mark is
  provenance for declared work, not a guarantee about all content.
