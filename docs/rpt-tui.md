# Using kb from rpt-tui

The optional chains add kb actions to the
[rpt-tui](https://github.com/astr4liteEx/rpt-tui) command palette. They need
`kb`, `rpt` and `jq` on `PATH`; selection uses kb's built-in menu, not fzf.
Log in with `kb server login` first. Run `kb sync` before choosing offline.

## Install

From a source checkout:

```sh
scripts/install.sh --client-only --rpt-tui
```

From a kb release archive:

```sh
bash install.sh --client-only --rpt-tui
```

Both install `integrations/rpt-tui/kb.yaml` to
`${XDG_CONFIG_HOME:-$HOME/.config}/rpt-tui/chains.d/kb.yaml`. Installation
is opt-in and does not alter `rpt-tui/config.yaml`. It refuses to overwrite
a different existing `kb.yaml`; review that file and remove or rename it
yourself before updating the chains. In an open rpt-tui, use `reload-config`
from the command palette.

## Chains

Press `/` or `ctrl-p` in rpt-tui and choose:

| Chain | Action |
| --- | --- |
| `kb-browse` | Choose any entry and show it |
| `kb-add-finding` | Choose a published `report-finding` and add its finding emit |
| `kb-add-page` | Choose a published `report-page` and add its page emit |
| `kb-match-nessus` | Choose a JSON Lines file of Nessus results, match published findings, match their targets to report scope, and add them |

Each form has an `OFFLINE` switch. Leave it off to read the server; turn it on
to use the local cache. There is no automatic fallback if the server is down.
The browser includes your pending entries and marks them; the import chains
use published entries only.

The picker shows ten entries at a time. Type `/` followed by words and press
Enter to filter by ID, type, slug, title, summary, tags or keys. `/` clears
the filter, `n` and `p` change page, and a displayed number chooses an entry.
`q` or EOF cancels; no subsequent chain step runs. The UI is on stderr and
the selected record is on stdout, so redirection does not hide the prompt.
See the [CLI design](../.design/10-cli.md#entry-pick) for the command's
filters and emit options.

A selected finding has no scanner inputs, so its emit has no targets. Add
targets in rpt after importing it. The Nessus chain receives host and port
context from its input records, then uses `rpt scope match`; unresolved
targets can cause rpt to refuse the import. Unmatched Nessus key values are
summarised by kb. Each step is staged in rpt-tui's private `RUN_TMP`; a failed
step stops the chain before the report write.

The seeded finding and page emits include a nested `x-kb` object with an ID
and slug. rpt v0.2.0 crashes when importing that object, so the import chains
use jq to replace it with string fields: `x-kb-id`, `x-kb-slug`, and
`x-kb-json`, which contains the complete original object as JSON text.
Other record members pass through. If a record already contains any of
those flat names, the chain refuses it rather than overwriting a member.

rpt-tui may retain run transcripts in its history, including menu labels and
output. Its history settings are documented by rpt-tui; avoid opening
sensitive entries on a machine where those transcripts should not be stored.
