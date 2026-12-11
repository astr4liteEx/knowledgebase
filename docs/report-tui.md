# Using knowledgebase from report-tui

The optional chains add knowledgebase actions to the
[report-tui](https://github.com/astr4liteEx/report-tui) command palette. They need
`knowledgebase` and an `report` version that accepts nested extra members on `PATH`;
report v0.2.0 does not. Selection uses knowledgebase's picker.
All chains read the local database; there is no login, sync or offline switch.

## Install

From a source checkout:

```sh
scripts/install.sh --report-tui
```

From a knowledgebase release archive:

```sh
bash install.sh --report-tui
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

Every form reads the local database. The browser and import chains use
published entries only.

On a terminal the picker uses the embedded fuzzy finder: type to filter,
move with the arrow keys and press Enter to choose. The preview shows the
focused entry's facts and Markdown. If the fuzzy finder cannot start, the line
menu lists ten entries per page; type `/text` to filter, `n` and `p` to page,
and a displayed number to choose. `KNOWLEDGEBASE_PICKER=line` or `=fuzzy`
forces one picker. `q` or EOF cancels; no subsequent chain step runs. The UI
is on stderr and the selected record is on stdout, so redirection does not
hide the prompt. See [ADR 0021](adr/0021-entry-picker-and-report-tui-chains.md)
for the selection contract and `entry pick --help` for its filters and emit
options.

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
