# 05 — API, auth and server commands

Status: done
Depends on: 03, 04
Owner: agent

## Goal

A running `knowledgebase-server` with the read API, token/session auth, health, lookup
and sync, plus the server command line. No admin UI or change review yet.

## Work

- [x] `internal/api` shared DTOs for requests/responses, error envelope and
      pagination; the client imports these (step 09), so they are not
      duplicated.
- [x] `internal/server`:
  - config loading (defaults, YAML, env, flags) and validation;
  - `slog` logging with request IDs; no bodies/tokens;
  - `net/http` router with method/path patterns;
  - middleware: recovery, request ID, auth, rate limit (simple in-memory
    token bucket), body cap, security headers, cache headers;
  - graceful shutdown and timeouts.
- [x] Auth:
  - bearer token resolution (`kb_<prefix>_<secret>`), hashing, scopes;
  - UI session create/validate/destroy with hashed session IDs, expiry,
    CSRF token, cookie attributes;
  - login rate limit; 401/403 mapping.
- [x] Read endpoints:
  - `/api/v1/info`, `/me`, `/healthz`, `/readyz`;
  - entries list/detail/history with filters, FTS and pagination;
  - types list/detail/generated schema; keys list/detail; tags;
  - `POST /lookup` with batching and pending visibility;
  - `GET /sync` delta/full with `more`;
  - `GET /log` changelog (from applied changes).
- [x] Admin config endpoints (no UI yet):
  - types create/update/delete with base rev;
  - keys create/update/delete;
  - tokens list/create/revoke;
  - settings get/update (for step 08);
  - audit list.
- [x] `cmd/knowledgebase-server` wiring:
  - `serve` (real), `init`, `version`, `healthcheck --url`;
  - `token create|list|revoke` for bootstrap and automation;
  - first-run admin token from `KNOWLEDGEBASE_ADMIN_TOKEN`, `KNOWLEDGEBASE_ADMIN_TOKEN_FILE` or
    `init`;
  - refuse to serve with no admin token.
- [x] `docs/api/openapi.yaml` covering implemented routes and shapes.
- [x] Tests with `httptest`:
  - auth matrix (none/bad/revoked/client/reviewer/admin);
  - CSRF for cookie POST, bearer exempt;
  - pagination, limits, unknown IDs, filters, lookup caps, sync batches;
  - type/key revision conflict;
  - health/readiness;
  - graceful shutdown.
- [x] Golden API responses for every read shape.

## Acceptance

- [x] `knowledgebase-server init --data <tmp>` prints one token; `serve` starts and
      `/readyz` passes.
- [x] A token can read entries/types/keys, lookup and sync; a client token
      cannot call admin endpoints.
- [x] An admin token can create a type and key through the API.
- [x] `GET /sync` with a cursor returns only newer rows and tombstones, and
      `more` is correct.
- [x] `POST /lookup` returns one group per value, including empty groups.
- [x] Cookie auth without a CSRF token on a POST is 403; bearer is exempt.
- [x] No token appears in logs, errors or golden files.
- [x] `scripts/check.sh` green; OpenAPI file matches the routes.

## Notes

- The API is for the CLI; admin HTML handlers in step 07 use the service
  layer, not HTTP calls to itself.
- Keep request-specific timeouts and a 32 MiB body cap.
- Rate limiting is simple and in-memory; document that it resets on restart.

### Implementation notes

- `internal/api` owns the shared HTTP DTOs. Sync records are flattened with
  `updated_seq`; `EntryResponse` flattens `incoming` onto the entry record.
  Type and key detail/create/update responses are the records themselves;
  list endpoints wrap them in an object.
- Bearer auth covers `/api/v1`; the admin HTML surface uses the `/admin`
  session cookie. The session and CSRF cookies are HttpOnly, SameSite=Lax,
  Path=/admin, and Secure when `base_url` is HTTPS. Login requires a token
  with `review` or `admin`; a client token is refused.
- CSRF is checked on unsafe session requests. Bearer requests are exempt.
  `/admin/logout` is the first session-protected route; step 07 adds the pages.
- Rate limits are 120 requests/minute per token and 10 login attempts/minute
  per IP, in memory, reset on restart.
- `config.LoadConfig` reads defaults, YAML, then KNOWLEDGEBASE_* environment variables;
  flags override in `cmd/knowledgebase-server`. Unknown keys are errors except `x-*`.
- `serve` refuses to start without an active admin token. It accepts
  `KNOWLEDGEBASE_ADMIN_TOKEN` or `KNOWLEDGEBASE_ADMIN_TOKEN_FILE` on first start; `init` prints a
  generated token once. `token create|list|revoke` work directly on the store.
- `GET /log` takes a sequence cursor; time-based `--since` remains a CLI
  concern in step 11.
- `POST /lookup` normalises and de-duplicates values before lookup, so it
  returns one group per distinct normalised value, including empty groups.
- `docs/api/openapi.yaml` is checked against the route table by a test, and
  every read shape has a golden response under `internal/server/testdata/golden`.
- The server tests cover the auth matrix, revoked tokens, CSRF, pagination,
  filters, lookup caps, sync, type/key revision conflicts, rate limits,
  security headers, no-token logging and graceful shutdown.

## References

- `.design/09-api.md`
- `.design/13-operations.md`
- `.design/14-security.md`
- `.design/02-architecture.md`
