# 18 — Local MCP integration

Status: done
Depends on: 15, 17
Owner: OpenCode

## Goal

Let a local MCP client read knowledge and, when explicitly enabled, submit
proposals under a knowledgebase principal without granting it review or admin tools.

## Work

- [x] Resolve the local MCP portion of
      [ADR 0016](../docs/adr/0016-ai-assistance-and-mcp.md); pin and audit
      the official Go SDK version supported at implementation time.
- [x] Add `knowledgebase mcp` over stdio with bounded, read-only tools for entry search,
      entry/type/key reads, key lookup and rendering. Define schemas, clear
      tool descriptions, input/output limits, permissions and errors.
- [x] Add explicit `--enable-proposals` for add/set/remove and change status.
      Check the server capability and submit through the existing API and
      change pipeline, marking MCP proposals as agent-assisted under step
      17's review restrictions. If provenance support is unavailable, refuse
      proposal mode rather than silently bypass it. No tool may approve,
      force, administer, execute commands or write SQLite directly.
- [x] Reuse the configured server and token with normal scope checks.
      Recommend a dedicated least-privilege personal token; state explicitly
      that a powerful token still has its ordinary API authority outside
      the MCP process.
- [x] Document setup for standard MCP clients, stdio protocol output,
      read-only defaults, the proposal opt-in, untrusted prompt/content,
      revision conflicts and the lack of a hosted endpoint. Keep
      `--describe` and `--help` side-effect free; no tokens or content in
      diagnostics.
- [x] Update CLI design, help, completion, dependency licences and tests.

## Acceptance

- [x] An in-process fake MCP client can initialize and use all read tools
      against a test server; invalid requests and oversized output fail
      safely. CI needs no model or external server.
- [x] Read-only mode exposes no write tools. Proposal mode is opt-in,
      respects the user's scopes and base revisions, marks the proposal,
      cannot approve/force or auto-apply, and exercises the normal checks
      and human review path.
- [x] A revoked/downgraded token cannot continue to read or propose; an old
      server lacking the needed proposal capability fails safely.
- [x] Stdio contains only MCP protocol messages while serving; help and
      `--describe` return promptly without starting a server. Failure,
      shutdown, cancellation and broken pipes do not leak credentials.
- [x] `go test ./internal/cli/... ./internal/client/... ./internal/server/...`
      and `scripts/check.sh` pass; full and slim container CI are green.

## References

- `.design/09-api.md`, `.design/10-cli.md`, `.design/14-security.md`
- `.design/19-collaboration-and-assistance.md`
- `docs/adr/0016-ai-assistance-and-mcp.md`

## Notes

- The SDK is `github.com/modelcontextprotocol/go-sdk` v1.9.0, the newest
  stable release on 2026-12-01. Audit: pure Go (static `CGO_ENABLED=0`
  builds), needs Go 1.25 or later, Apache-2.0 and MIT during its licence
  transition, and links `jsonschema-go`, two `segmentio` modules,
  `uritemplate` and `golang.org/x/oauth2`, `sync` and `time` into `knowledgebase` only;
  `knowledgebase-server` is unchanged. `knowledgebase` grows by about 2.5 MB. `govulncheck` is
  clean. `docs/dependencies.md` lists every linked module with its licence,
  and a new `scripts/check.sh` step fails when it differs from what the
  binaries link.
- `knowledgebase mcp` is in `internal/cli` (`mcp.go`, `mcp_read.go`, `mcp_propose.go`,
  `mcp_schema.go`). It builds its client with `Context.Client(true)` and
  never opens the cache. Read tools: `search_entries` (summaries, 1–100 a
  page, a cursor for one type), `get_entries` and `render_entries` (up to 20
  entries; a render reads at most 100 linked entries), `list_types`,
  `get_type`, `get_keys` and `lookup_key` (up to 100 values). Proposal
  tools: `propose_new_entry`, `propose_entry_update` (only the members given
  change; `null` content or an empty list clears), `propose_entry_removal`
  (refused while other entries link to it) and `get_change` (status, check
  problems, at most 20 a check, and a diff cut at 64 KiB; never a check's raw
  output).
- Input schemas are written out with bounds and the domain's name patterns;
  the SDK refuses arguments outside them, unknown members included. Output
  schemas are inferred from the result types, with knowledgebase's records as open
  objects. Bounds: 4 MiB a client message (a longer one ends the session),
  256 KiB a result, four calls at once, two minutes a call. Tool failures
  are error results with the API's code, status, request ID and problems.
- Proposal mode refuses to start without `agent-assistance-v1` (exit 3) or
  the `propose` scope (exit 1), checks the capability before each
  submission, sends `agent_assisted: true`, retries a lost answer once with
  the same change ID, and withdraws a change returned without the mark.
  Updates and removals refuse a `base_rev` that is not the current revision.
  A token with review, force or admin is warned about at start.
- Tests (`internal/cli/mcp_test.go`) use the SDK's client with in-memory
  transports against the fixture server, and `Run` on in-process pipes:
  `TestMCPReadOnlyOffersOnlyReadTools`, `TestMCPReadTools`,
  `TestMCPBoundsRequestsAndResults`,
  `TestMCPProposalsAreAgentAssistedAndReviewed`,
  `TestMCPBlockedProposalListsItsProblems`,
  `TestMCPScopesRevocationAndDowngrade`, `TestMCPProposalsNeedAgentAssistance`,
  `TestMCPBoundsConcurrentCalls`, `TestMCPCancelledCallStopsItsRequest`,
  `TestMCPInputSchemasMatchInputs`, `TestMCPPatternsAgreeWithDomain`,
  `TestMCPStdioCarriesOnlyProtocol`, `TestMCPEndsOnSignalClosedPipeAndBadInput`,
  `TestMCPStartChecks` and `TestMCPHelpAndDescribeStartNothing`.
  `scripts/e2e.sh` also drives the built `knowledgebase mcp` on OS pipes against a real
  server, and checks that the admin token cannot approve its proposal.
- Verification: the step's `go test` command and `scripts/check.sh` passed
  on a copy identical to this tree. The full and slim images were built with
  `docker compose up -d --build --wait` and passed
  `scripts/container-smoke.sh` (with `--slim` for `WITH_CHECKS=0`), the
  steps the CI container jobs run, locally. GitHub Actions has not yet run
  on this commit.
- Not built: a local draft validation tool (design 19 allows one) and
  withdrawing from MCP; the user withdraws with `knowledgebase change withdraw`.
  Hosted MCP is step 24.
