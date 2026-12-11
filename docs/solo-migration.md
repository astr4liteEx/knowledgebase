# Moving to the solo core

Step 02.3 removes the default product's server surface: accounts, sessions,
tokens, OAuth, roles, the HTTP API, the admin UI, live/SSE updates, the
healthcheck and the `knowledgebase server` command tree. `knowledgebase` is one
local binary and one SQLite database at `<data.dir>/knowledgebase.sqlite`.
There is no server to log in to, no cache to sync and no separate
`knowledgebase-server` build in the default product.

## One-way migration

The change is one-way. A database created by an older server is still a valid
local database:

1. Stop every old `knowledgebase-server` and client process that uses the
   directory. A local write takes `<data.dir>/knowledgebase.lock`; a server
   would hold the same lock.
2. Point the solo binary at the same directory with `--data <dir>` or
   `data.dir` in the settings file.
3. Run `knowledgebase status`, then read with `entry get`, `type get`,
   `key get` or `log`. The old entries, types, keys, revisions, changes and
   audit rows stay in place. No stored entry is deleted.
4. Author with `type set`, `key set`, `entry add`, `entry set`, `entry unset`
   and `entry remove`. Entry writes stage a local change; `change approve`
   applies it and `change revert` restores an earlier revision.

Old auth, account, session, token, OAuth, role, lifecycle and cache tables are
**left dormant** in an existing database. They are not read by the solo
commands and they are not dropped, so old audit evidence remains available.
Do not use the old HTTP API or admin UI against the database: they are gone.
A later cleanup decision may remove those tables; until then, treat them as
read-only history.

The client cache (`cache.sqlite`) and its pending overlay are no longer used.
Nothing is imported from the cache automatically: a pending draft that only
existed in the cache is not visible to the solo binary. Export it with the old
client before upgrading if it matters. A database made only by the old client
cache is not a knowledge base; point `data.dir` at the old server data
directory instead.

## Command map

| Old surface | Solo core |
| --- | --- |
| `server login`, `server logout`, `server info` | removed; there is no server |
| `sync`, `cache clear`, `cache verify`, `--offline` | removed; reads and writes use the local database directly |
| `lifecycle get` | removed from KB; the source platform owns lifecycle facts (plan 03/02.7) |
| admin UI at `/admin/` | removed; `type set`, `key set`, `entry set` and `entry add` author the same records |
| `change approve`/`reject`/`withdraw` | still local in 02.3; 02.6 replaces peer review with validation, apply and undo |
| HTTP API, healthcheck, live/SSE | removed |

## Packaging

Compose and the two-binary archive are not the solo product's shape. Step 02.5
owns removing the container packaging and shipping one local archive; 02.3
leaves those files in the tree so the later step can remove them cleanly.
