# 05 — API, auth and server commands

Status: in-progress
Depends on: 03, 04
Owner: agent

## Goal

A running `kb-server` with the read API, token/session auth, health, lookup
and sync, plus the server command line. No admin UI or change review yet.

## Work

- [ ] `internal/api` shared DTOs for requests/responses, error envelope and
      pagination; the client imports these (step 09), so they are not
      duplicated.
- [ ] `internal/server`:
  - config loading (defaults, YAML, env, flags) and validation;
  - `slog` logging with request IDs; no bodies/tokens;
  - `net/http` router with method/path patterns;
  - middleware: recovery, request ID, auth, rate limit (simple in-memory
    token bucket), body cap, security headers, cache headers;
  - graceful shutdown and timeouts.
- [ ] Auth:
  - bearer token resolution (`kb_<prefix>_<secret>`), hashing, scopes;
  - UI session create/validate/destroy with hashed session IDs, expiry,
    CSRF token, cookie attributes;
  - login rate limit; 401/403 mapping.
- [ ] Read endpoints:
  - `/api/v1/info`, `/me`, `/healthz`, `/readyz`;
  - entries list/detail/history with filters, FTS and pagination;
  - types list/detail/generated schema; keys list/detail; tags;
  - `POST /lookup` with batching and pending visibility;
  - `GET /sync` delta/full with `more`;
  - `GET /log` changelog (from applied changes).
- [ ] Admin config endpoints (no UI yet):
  - types create/update/delete with base rev;
  - keys create/update/delete;
  - tokens list/create/revoke;
  - settings get/update (for step 08);
  - audit list.
- [ ] `cmd/kb-server` wiring:
  - `serve` (real), `init`, `version`, `healthcheck --url`;
  - `token create|list|revoke` for bootstrap and automation;
  - first-run admin token from `KB_ADMIN_TOKEN`, `KB_ADMIN_TOKEN_FILE` or
    `init`;
  - refuse to serve with no admin token.
- [ ] `docs/api/openapi.yaml` covering implemented routes and shapes.
- [ ] Tests with `httptest`:
  - auth matrix (none/bad/revoked/client/reviewer/admin);
  - CSRF for cookie POST, bearer exempt;
  - pagination, limits, unknown IDs, filters, lookup caps, sync batches;
  - type/key revision conflict;
  - health/readiness;
  - graceful shutdown.
- [ ] Golden API responses for every read shape.

## Acceptance

- [ ] `kb-server init --data <tmp>` prints one token; `serve` starts and
      `/readyz` passes.
- [ ] A token can read entries/types/keys, lookup and sync; a client token
      cannot call admin endpoints.
- [ ] An admin token can create a type and key through the API.
- [ ] `GET /sync` with a cursor returns only newer rows and tombstones, and
      `more` is correct.
- [ ] `POST /lookup` returns one group per value, including empty groups.
- [ ] Cookie auth without a CSRF token on a POST is 403; bearer is exempt.
- [ ] No token appears in logs, errors or golden files.
- [ ] `scripts/check.sh` green; OpenAPI file matches the routes.

## Notes

- The API is for the CLI; admin HTML handlers in step 07 use the service
  layer, not HTTP calls to itself.
- Keep request-specific timeouts and a 32 MiB body cap.
- Rate limiting is simple and in-memory; document that it resets on restart.

## References

- `.design/09-api.md`
- `.design/13-operations.md`
- `.design/14-security.md`
- `.design/02-architecture.md`
