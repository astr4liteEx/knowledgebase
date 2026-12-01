# Dependencies and licences

kb is MIT-licensed ([`LICENSE`](../LICENSE)). These are the third-party Go
modules linked into the released binaries, with their licences, as
`go list -deps ./cmd/kb ./cmd/kb-server` reports them. Modules that only
tests or tools use are not listed. `scripts/check.sh` fails when this table
and the linked modules disagree, so a new dependency is listed, with its
licence, in the change that adds it.

| Module | Version | Licence | Linked into |
| --- | --- | --- | --- |
| `github.com/dustin/go-humanize` | v1.1.0 | MIT | kb, kb-server |
| `github.com/google/jsonschema-go` | v0.4.3 | MIT | kb |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause | kb, kb-server |
| `github.com/modelcontextprotocol/go-sdk` | v1.9.0 | Apache-2.0 and MIT (see below) | kb |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | kb, kb-server |
| `github.com/segmentio/asm` | v1.1.3 | MIT | kb |
| `github.com/segmentio/encoding` | v0.5.4 | MIT | kb |
| `github.com/yosida95/uritemplate/v3` | v3.0.2 | BSD-3-Clause | kb |
| `github.com/yuin/goldmark` | v1.8.7 | MIT | kb-server |
| `go.yaml.in/yaml/v3` | v3.0.6 | MIT and Apache-2.0 | kb, kb-server |
| `golang.org/x/oauth2` | v0.35.0 | BSD-3-Clause | kb |
| `golang.org/x/sync` | v0.25.0 | BSD-3-Clause | kb |
| `golang.org/x/sys` | v0.49.0 | BSD-3-Clause | kb, kb-server |
| `golang.org/x/text` | v0.44.0 | BSD-3-Clause | kb, kb-server |
| `golang.org/x/time` | v0.15.0 | BSD-3-Clause | kb |
| `modernc.org/libc` | v1.80.1 | BSD-3-Clause, with third-party notices | kb, kb-server |
| `modernc.org/mathutil` | v1.7.1 | BSD-3-Clause | kb, kb-server |
| `modernc.org/memory` | v1.12.1 | BSD-3-Clause | kb, kb-server |
| `modernc.org/sqlite` | v1.63.0 | BSD-3-Clause; SQLite itself is public domain | kb, kb-server |

The Go standard library and runtime are BSD-3-Clause. Each module's licence
file is in its source, under the Go module cache.

## The MCP Go SDK

`kb mcp` ([guide](mcp.md)) uses the official
[MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk), pinned at
v1.9.0. Its licence file records a transition from MIT to Apache-2.0: new
code is Apache-2.0, and contributions whose authors have not agreed to
relicense stay MIT. Treat it as both. It brings in `jsonschema-go`, the two
`segmentio` modules, `uritemplate`, and `golang.org/x/oauth2`, `sync` and
`time`; none is linked into `kb-server`. The SDK's OAuth support is linked
but unused: `kb mcp` serves stdio only.

When it was adopted (step 18), the SDK's own requirements were reviewed:
the module needs Go 1.25 or later, has no cgo, and adds about 2.5 MB to
`kb`. `govulncheck` in `scripts/check.sh` covers it like every other module.

## Vendored assets

The admin UI embeds htmx and the JetBrains Mono font with their licence
files; see [`web/README.md`](../web/README.md). The release audit in step 14
covers attribution for them and for the vendored JSON Schemas.
