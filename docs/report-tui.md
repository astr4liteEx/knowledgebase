# Using knowledgebase from report-tui

The optional chains add knowledgebase actions to the
[report-tui](https://github.com/astr4liteEx/report-tui) command palette. They need
`knowledgebase` and an `report` version that accepts nested extra members on `PATH`;
report v0.2.0 does not. Selection uses knowledgebase's built-in menu, not fzf. Log in with
`knowledgebase server login` first. Run `knowledgebase sync` before choosing offline.

## Install

From a source checkout:

```sh
scripts/install.sh --client-only --report-tui
```

From a knowledgebase release archive:

```sh
bash install.sh --client-only --report-tui
```

Both install `integrations/report-tui/knowledgebase.yaml` to
`${XDG_CONFIG_HOME:-$HOME/.config}/report-tui/chains.d/knowledgebase.yaml`. Installation
is opt-in and does not alter `report-tui/config.yaml`. It refuses to overwrite
a different existing `knowledgebase.yaml`; review that file and remove or rename it
yourself before updating the chains. In an open report-tui, use `reload-config`
from the command palette.

## Chains

Press `/` or `ctrl-p` in report-tui and choose:

| Chain | Action |
| --- | --- |
| `knowledgebase-browse` | Choose any entry and show it |
| `knowledgebase-add-finding` | Choose a published `report-finding` and add its finding emit |
| `knowledgebase-add-page` | Choose a published `report-page` and add its page emit |
| `knowledgebase-match-nessus` | Choose a JSON Lines file of Nessus results, match published findings, match their targets to report scope, and add them |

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
targets in report after importing it. The Nessus chain receives host and port
context from its input records, then uses `report scope match`; unresolved
targets can cause report to refuse the import. Unmatched Nessus key values are
summarised by knowledgebase. Each step is staged in report-tui's private `RUN_TMP`; a failed
step stops the chain before the report write.

The seeded finding and page emits include a nested `x-kb` object with an ID
and slug. The chains pass it and other record members through unchanged.

report-tui may retain run transcripts in its history, including menu labels and
output. Its history settings are documented by report-tui; avoid opening
sensitive entries on a machine where those transcripts should not be stored.
