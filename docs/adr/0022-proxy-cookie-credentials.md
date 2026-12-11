# 0022 — Send optional proxy cookies with client requests

Status: accepted (2026-12-03)

## Context

A knowledge base can sit behind an authenticating proxy such as Pangolin.
The proxy can require a session cookie even for `/api/v1/info`, before knowledgebase
gets to use its own bearer token.

## Decision

`knowledgebase server login --cookie` prompts without echo for Cookie request-header
pairs and, after the server and token checks succeed, saves them in a private
client-owned file, separate for each settings file and server URL.
`--cookie-file` reads a private user-owned file instead. Login records only
that path, the checked server URL and file ownership, never the cookie values.
Later requests, including live streams and other API calls, send the cookies
alongside the bearer token.

Saved cookies are bound to the exact checked server URL. An explicit
`--cookie-file`, `KNOWLEDGEBASE_COOKIE` or `KNOWLEDGEBASE_COOKIE_FILE` is a deliberate override
for the requested server. Redirects remain disabled. Logout deletes the
currently configured kb-owned cookie file and settings, not another profile's
file, a user-owned file or an environment variable.
Files must be regular, no larger than 16 KiB and unreadable by group or
others. Cookie values never go in argv, settings, the cache or diagnostics;
an error envelope that echoes credentials is withheld.

## Alternatives and consequences

- Putting cookie values directly in settings or command arguments would
  expose session credentials through config output, shell history or process
  lists.
- An automatic cookie jar or browser login would add session acquisition and
  expiry rules to knowledgebase. These are static, explicitly supplied request cookies;
  when they expire, the user supplies new ones and restarts long-lived
  commands.
- When a cookie is missing or expired, the proxy, not knowledgebase-server, answers:
  with a redirect to its login page, or a refusal without knowledgebase-server's error
  envelope. knowledgebase reports that answer as a problem (exit 1) that points at the
  proxy cookie rather than the token, and still never follows the redirect.
- A cookie can grant proxy access but never replaces the knowledgebase token or changes
  knowledgebase-server's authorization. HTTP sends both credentials without transport
  encryption; use HTTPS except for trusted local development.
