# Dependencies and licences

knowledgebase is MIT-licensed ([`LICENSE`](../LICENSE)). These are the third-party Go
modules linked into the released binaries, with their licences, as
`go list -deps ./cmd/knowledgebase ./cmd/knowledgebase-server` reports them. Modules that only
tests or tools use are not listed. `scripts/check.sh` fails when this table
and the linked modules disagree, so a new dependency is listed, with its
licence, in the change that adds it.

| Module | Version | Licence | Linked into |
| --- | --- | --- | --- |
| `charm.land/fang/v2` | v2.0.1 | MIT | knowledgebase |
| `charm.land/lipgloss/v2` | v2.0.1 | MIT | knowledgebase |
| `github.com/astr4liteEx/chainkit` | v0.0.0 | MIT | knowledgebase |
| `github.com/charmbracelet/colorprofile` | v0.4.2 | MIT | knowledgebase |
| `github.com/charmbracelet/ultraviolet` | v0.0.0-20260205113103-524a6607adb8 | MIT | knowledgebase |
| `github.com/charmbracelet/x/ansi` | v0.11.6 | MIT | knowledgebase |
| `github.com/charmbracelet/x/exp/charmtone` | v0.0.0-20250603201427-c31516f43444 | MIT | knowledgebase |
| `github.com/charmbracelet/x/term` | v0.2.2 | MIT | knowledgebase |
| `github.com/charmbracelet/x/termios` | v0.1.1 | MIT | knowledgebase |
| `github.com/charmbracelet/x/windows` | v0.2.2 | MIT | knowledgebase |
| `github.com/clipperhouse/displaywidth` | v0.11.0 | MIT | knowledgebase |
| `github.com/clipperhouse/uax29/v2` | v2.7.0 | MIT | knowledgebase |
| `github.com/dustin/go-humanize` | v1.1.0 | MIT | knowledgebase, knowledgebase-server |
| `github.com/google/jsonschema-go` | v0.4.3 | MIT | knowledgebase |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause | knowledgebase, knowledgebase-server |
| `github.com/lucasb-eyer/go-colorful` | v1.3.0 | MIT | knowledgebase |
| `github.com/mattn/go-runewidth` | v0.0.20 | MIT | knowledgebase |
| `github.com/modelcontextprotocol/go-sdk` | v1.9.0 | Apache-2.0 and MIT (see below) | knowledgebase |
| `github.com/muesli/cancelreader` | v0.2.2 | MIT | knowledgebase |
| `github.com/muesli/mango` | v0.1.0 | MIT | knowledgebase |
| `github.com/muesli/mango-cobra` | v1.2.0 | MIT | knowledgebase |
| `github.com/muesli/mango-pflag` | v0.1.0 | MIT | knowledgebase |
| `github.com/muesli/roff` | v0.1.0 | MIT | knowledgebase |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | knowledgebase, knowledgebase-server |
| `github.com/rivo/uniseg` | v0.4.7 | MIT | knowledgebase |
| `github.com/segmentio/asm` | v1.1.3 | MIT | knowledgebase |
| `github.com/segmentio/encoding` | v0.5.4 | MIT | knowledgebase |
| `github.com/spf13/cobra` | v1.10.2 | Apache-2.0 | knowledgebase |
| `github.com/spf13/pflag` | v1.0.9 | BSD-3-Clause | knowledgebase |
| `github.com/xo/terminfo` | v0.0.0-20220910002029-abceb7e1c41e | MIT | knowledgebase |
| `github.com/yosida95/uritemplate/v3` | v3.0.2 | BSD-3-Clause | knowledgebase |
| `github.com/yuin/goldmark` | v1.8.7 | MIT | knowledgebase-server |
| `go.yaml.in/yaml/v3` | v3.0.6 | MIT and Apache-2.0 | knowledgebase, knowledgebase-server |
| `golang.org/x/oauth2` | v0.35.0 | BSD-3-Clause | knowledgebase |
| `golang.org/x/sync` | v0.25.0 | BSD-3-Clause | knowledgebase |
| `golang.org/x/sys` | v0.49.0 | BSD-3-Clause | knowledgebase, knowledgebase-server |
| `golang.org/x/text` | v0.44.0 | BSD-3-Clause | knowledgebase, knowledgebase-server |
| `golang.org/x/time` | v0.15.0 | BSD-3-Clause | knowledgebase |
| `modernc.org/libc` | v1.80.1 | BSD-3-Clause, with third-party notices | knowledgebase, knowledgebase-server |
| `modernc.org/mathutil` | v1.7.1 | BSD-3-Clause | knowledgebase, knowledgebase-server |
| `modernc.org/memory` | v1.12.1 | BSD-3-Clause | knowledgebase, knowledgebase-server |
| `modernc.org/sqlite` | v1.63.0 | BSD-3-Clause; SQLite itself is public domain | knowledgebase, knowledgebase-server |

The Go standard library and runtime are BSD-3-Clause. Each module's licence
file is in its source, under the Go module cache.

## The MCP Go SDK

`knowledgebase mcp` ([guide](mcp.md)) uses the official
[MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk), pinned at
v1.9.0. Its licence file records a transition from MIT to Apache-2.0: new
code is Apache-2.0, and contributions whose authors have not agreed to
relicense stay MIT. Treat it as both. It brings in `jsonschema-go`, the two
`segmentio` modules, `uritemplate`, and `golang.org/x/oauth2`, `sync` and
`time`; none is linked into `knowledgebase-server`. The SDK's OAuth support is linked
but unused: `knowledgebase mcp` serves stdio only.

When it was adopted (step 18), the SDK's own requirements were reviewed:
the module needs Go 1.25 or later, has no cgo, and adds about 2.5 MB to
`knowledgebase`. `govulncheck` in `scripts/check.sh` covers it like every other module.

## Vendored assets

The admin UI embeds htmx and the JetBrains Mono font with their licence
files; see [`web/README.md`](../web/README.md). The release audit in step 14
covers attribution for them and for the vendored JSON Schemas.
