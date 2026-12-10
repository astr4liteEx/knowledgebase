# 14 — A cancelled authentication read answers 401

Type: bug
Status: todo
Found in: lifecycle lookups (ADR 0023)

`authenticateBearer` answers 401 `auth` "invalid token" for every error from
`AuthenticateToken`, including a cancelled context or a busy database, where
the token was never judged. A 401 is final for a client: `knowledgebase sync --watch`
ends with exit 1 and tells the user to log in again.

It shows as a flaky test. `TestSyncWatchCatchesUpAfterAnOutage` cancels the
open live streams; when that lands while a new stream is authenticating, the
watcher gets the 401 and stops. On a loaded two-core host, with `-race`, it
failed in 4 of 64 runs on commit 2c61653 and in 1 of 64 with the lifecycle
work, each time with "invalid token".

A fix would answer 401 only for `store.ErrAuth` and 503 `unavailable` for
anything else, which the watcher already retries.

## Comments
