# 18 — Local MCP integration

Status: in-progress
Depends on: 15, 17
Owner: OpenCode

## Goal

Let a local MCP client read knowledge and, when explicitly enabled, submit
proposals under a kb principal without granting it review or admin tools.

## Work

- [ ] Resolve the local MCP portion of
      [ADR 0016](../docs/adr/0016-ai-assistance-and-mcp.md); pin and audit
      the official Go SDK version supported at implementation time.
- [ ] Add `kb mcp` over stdio with bounded, read-only tools for entry search,
      entry/type/key reads, key lookup and rendering. Define schemas, clear
      tool descriptions, input/output limits, permissions and errors.
- [ ] Add explicit `--enable-proposals` for add/set/remove and change status.
      Check the server capability and submit through the existing API and
      change pipeline, marking MCP proposals as agent-assisted under step
      17's review restrictions. If provenance support is unavailable, refuse
      proposal mode rather than silently bypass it. No tool may approve,
      force, administer, execute commands or write SQLite directly.
- [ ] Reuse the configured server and token with normal scope checks.
      Recommend a dedicated least-privilege personal token; state explicitly
      that a powerful token still has its ordinary API authority outside
      the MCP process.
- [ ] Document setup for standard MCP clients, stdio protocol output,
      read-only defaults, the proposal opt-in, untrusted prompt/content,
      revision conflicts and the lack of a hosted endpoint. Keep
      `--describe` and `--help` side-effect free; no tokens or content in
      diagnostics.
- [ ] Update CLI design, help, completion, dependency licences and tests.

## Acceptance

- [ ] An in-process fake MCP client can initialize and use all read tools
      against a test server; invalid requests and oversized output fail
      safely. CI needs no model or external server.
- [ ] Read-only mode exposes no write tools. Proposal mode is opt-in,
      respects the user's scopes and base revisions, marks the proposal,
      cannot approve/force or auto-apply, and exercises the normal checks
      and human review path.
- [ ] A revoked/downgraded token cannot continue to read or propose; an old
      server lacking the needed proposal capability fails safely.
- [ ] Stdio contains only MCP protocol messages while serving; help and
      `--describe` return promptly without starting a server. Failure,
      shutdown, cancellation and broken pipes do not leak credentials.
- [ ] `go test ./internal/cli/... ./internal/client/... ./internal/server/...`
      and `scripts/check.sh` pass; full and slim container CI are green.

## References

- `.design/09-api.md`, `.design/10-cli.md`, `.design/14-security.md`
- `.design/19-collaboration-and-assistance.md`
- `docs/adr/0016-ai-assistance-and-mcp.md`
