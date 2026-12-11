# Dependencies and licences

knowledgebase is MIT-licensed ([`LICENSE`](../LICENSE)). These are the third-party Go
modules linked into the released binary, with their licences, as
`go list -deps ./cmd/knowledgebase` reports them. Modules that only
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
| `github.com/dustin/go-humanize` | v1.1.0 | MIT | knowledgebase |
| `github.com/gdamore/encoding` | v1.0.1 | Apache-2.0 | knowledgebase |
| `github.com/gdamore/tcell/v2` | v2.6.0 | Apache-2.0 | knowledgebase |
| `github.com/google/uuid` | v1.6.0 | BSD-3-Clause | knowledgebase |
| `github.com/ktr0731/go-ansisgr` | v0.1.0 | MIT | knowledgebase |
| `github.com/ktr0731/go-fuzzyfinder` | v0.9.0 | MIT | knowledgebase |
| `github.com/lucasb-eyer/go-colorful` | v1.3.0 | MIT | knowledgebase |
| `github.com/mattn/go-runewidth` | v0.0.20 | MIT | knowledgebase |
| `github.com/muesli/cancelreader` | v0.2.2 | MIT | knowledgebase |
| `github.com/muesli/mango` | v0.1.0 | MIT | knowledgebase |
| `github.com/muesli/mango-cobra` | v1.2.0 | MIT | knowledgebase |
| `github.com/muesli/mango-pflag` | v0.1.0 | MIT | knowledgebase |
| `github.com/muesli/roff` | v0.1.0 | MIT | knowledgebase |
| `github.com/nsf/termbox-go` | v1.1.1 | MIT | knowledgebase |
| `github.com/pkg/errors` | v0.9.1 | BSD-2-Clause | knowledgebase |
| `github.com/remyoudompheng/bigfft` | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | knowledgebase |
| `github.com/rivo/uniseg` | v0.4.7 | MIT | knowledgebase |
| `github.com/spf13/cobra` | v1.10.2 | Apache-2.0 | knowledgebase |
| `github.com/spf13/pflag` | v1.0.9 | BSD-3-Clause | knowledgebase |
| `github.com/xo/terminfo` | v0.0.0-20220910002029-abceb7e1c41e | MIT | knowledgebase |
| `go.yaml.in/yaml/v3` | v3.0.6 | MIT and Apache-2.0 | knowledgebase |
| `golang.org/x/sync` | v0.25.0 | BSD-3-Clause | knowledgebase |
| `golang.org/x/sys` | v0.49.0 | BSD-3-Clause | knowledgebase |
| `golang.org/x/term` | v0.31.0 | BSD-3-Clause | knowledgebase |
| `golang.org/x/text` | v0.44.0 | BSD-3-Clause | knowledgebase |
| `modernc.org/libc` | v1.80.1 | BSD-3-Clause, with third-party notices | knowledgebase |
| `modernc.org/mathutil` | v1.7.1 | BSD-3-Clause | knowledgebase |
| `modernc.org/memory` | v1.12.1 | BSD-3-Clause | knowledgebase |
| `modernc.org/sqlite` | v1.63.0 | BSD-3-Clause; SQLite itself is public domain | knowledgebase |

The Go standard library and runtime are BSD-3-Clause. Each module's licence
file is in its source, under the Go module cache.

## Vendored assets

The release archive carries the JSON Schemas in `schema/` and the reference
seed in `seed/`. There is no admin UI bundle in the solo product.
