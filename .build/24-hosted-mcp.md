# 24 — Hosted MCP integration

Status: todo
Depends on: 14, 15, 18
Owner: -

## Goal

Make the restricted MCP tool surface available to remote team clients
without weakening account, token or review boundaries.

## Work

- [ ] Write and resolve a hosted-MCP transport/authentication ADR and threat
      review before implementation. Recheck current MCP specification and
      SDK transport behaviour; do not rely on an old protocol draft.
- [ ] Add an opt-in endpoint to the existing server process, off by default.
      Use the same read-only-default surface and proposal opt-in as step 18,
      the existing service layer and per-request knowledgebase authorization.
- [ ] Initially support explicitly provisioned, least-privilege knowledgebase bearer
      tokens over TLS on a trusted network. GitHub OAuth tokens are not knowledgebase
      access tokens. Never accept credentials in a URL or grant anonymous
      access.
- [ ] If delegated OAuth is required for a particular client, separately
      design and implement standards-compliant authorization-server
      metadata, resource/audience binding, PKCE, consent and revocation;
      do not claim that GitHub sign-in supplies these automatically.
- [ ] Bound requests, connections, timeouts and output; guard against
      cross-origin/DNS-rebinding attacks as required by the selected
      transport. Audit access without logging tokens or sensitive content.
- [ ] Document deployment, TLS, proxy configuration, client setup,
      permissions, outages, revocation and compatibility.

## Acceptance

- [ ] Endpoint is absent or inaccessible when disabled. Valid authorized
      requests work through the service layer; missing, wrong, downgraded
      and revoked credentials cannot read or write.
- [ ] No MCP tool can approve, force or administer, including with an admin
      token. Proposal mode is explicitly enabled, scoped, marked and goes
      through the normal review pipeline.
- [ ] Transport security, origin handling, connection limits, cancellation,
      disconnect, timeouts and concurrent requests are tested with a fake
      MCP client. No external OAuth service or model is required by CI.
- [ ] If delegated OAuth is included, its separate threat review and
      negative security tests pass before the endpoint advertises it.
- [ ] `go test -race ./internal/server/... ./internal/cli/...` and
      `scripts/check.sh` pass; relevant container CI is green.

## References

- `.design/09-api.md`, `.design/14-security.md`
- `.design/19-collaboration-and-assistance.md`
- `docs/adr/0016-ai-assistance-and-mcp.md`
