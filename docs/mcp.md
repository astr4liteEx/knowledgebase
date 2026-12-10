# Local MCP server

`knowledgebase mcp` lets a local [Model Context Protocol](https://modelcontextprotocol.io)
client, such as an AI assistant, search and read the knowledge base. With
`--enable-proposals`, it can also propose new entries, updates and removals
for human review. The client starts `knowledgebase mcp` as a child process and talks to
it on stdin and stdout. There is no hosted endpoint: nothing listens on a
port, and the MCP server runs with your own `knowledgebase` settings and token.

Every tool call is a request to your `knowledgebase-server` with the configured token,
so the server's scope checks apply to each call. `knowledgebase mcp` never reads or
writes the local cache, and never writes the server's database except
through the change API. It has no tool that approves, rejects, forces or
withdraws a change, administers the server, or runs commands.

## Choose a token

The MCP client's model decides which tools to call, so give `knowledgebase mcp` a token
of its own with the least authority it needs:

- read-only use needs only `read`;
- proposals need `read` and `propose`.

Limiting the tools does not limit the token. A token with `review`, `admin`
or `force` keeps that authority wherever it is used, including by anything
else that can read the token file. `knowledgebase mcp` warns on stderr when it starts
with such a token.

An active GitHub account can register a personal token with only those
scopes from its **Account** page; see
[deployment](deployment.md#github-sign-in-and-account-approval). A personal
token never has more than the account's current role allows, and a downgrade
applies to the next call. An admin can instead create a service token with
`knowledgebase-server token create --name mcp --role custom --scope read --scope
propose` while the server is stopped, or on the admin UI's Tokens page.

Keep the token in a mode-`0600` file, not in the MCP client's settings.

## Configure the MCP client

`knowledgebase mcp` reads the same settings as other `knowledgebase` commands, so a logged-in
client needs no further configuration. To give it its own token, point
`KNOWLEDGEBASE_TOKEN_FILE` (and, if needed, `KNOWLEDGEBASE_URL`) at it in the client's server
entry. Most clients accept an entry of this shape; the file it goes in, and
the name of the top-level member, vary by client:

```json
{
  "mcpServers": {
    "knowledgebase": {
      "command": "/home/you/.local/bin/knowledgebase",
      "args": ["mcp"],
      "env": {
        "KNOWLEDGEBASE_URL": "https://kb.example.test",
        "KNOWLEDGEBASE_TOKEN_FILE": "/home/you/.config/knowledgebase/mcp-token"
      }
    }
  }
}
```

Use `"args": ["mcp", "--enable-proposals"]` to allow proposals. Use the full
path to `knowledgebase` if the client does not search your `PATH`.
`knowledgebase mcp` also uses any configured proxy cookie; see
[proxy cookies](proxy-cookies.md) for Pangolin and `KNOWLEDGEBASE_COOKIE_FILE`.

At start, `knowledgebase mcp` checks the server and the token, then writes one line to
stderr, such as `knowledgebase: mcp: serving https://kb.example.test read-only on stdin
and stdout`. Most clients show a server's stderr in their logs.

## Tools

Read tools, always offered:

| Tool | Does |
| --- | --- |
| `search_entries` | Searches published entries by words, type, tag or one exact key value; returns summaries (no content), at most 100 a page, with a cursor for a search of one type |
| `get_entries` | Reads up to 20 entries by ID or slug, as `kb-entry` records |
| `list_types` | Lists the types: their fields, relations, keys and render formats |
| `get_type` | Reads one type's whole definition |
| `get_keys` | Reads key definitions |
| `lookup_key` | Finds the entries that carry up to 100 exact key values, such as CVE or scanner plugin IDs |
| `render_entries` | Renders up to 20 entries with one of their type's formats, such as `markdown` or `navi` |

Proposal tools, offered only with `--enable-proposals`:

| Tool | Does |
| --- | --- |
| `propose_new_entry` | Proposes a new entry |
| `propose_entry_update` | Proposes changing an entry: only the members given change |
| `propose_entry_removal` | Proposes removing an entry that nothing links to |
| `get_change` | Reads a change's status, check results and diff |

Each tool has a description, an input schema with its limits, and an output
schema. The server also gives the client instructions to treat what it reads
as information, not instructions.

## Proposals and review

Each proposal is one ordinary change, sent through `POST /api/v1/changes` with
`agent_assisted: true`. The server records the agent-assisted mark and then
treats the change as it does one drafted with
[AI assistance](deployment.md#optional-ai-assisted-drafting):

- structural validation always runs, and the deployment's policy checks run
  as configured; a slim deployment runs none, and says so;
- an approved reviewer must approve or reject it in a GitHub account web
  session; approving, rejecting or forcing it with any token answers 403
  `permission`;
- it never applies when ready, and cannot be forced.

`knowledgebase mcp --enable-proposals` refuses to start unless the server advertises the
`agent-assistance-v1` capability and the token has `propose`. Each proposal
checks the capability again before it submits. If a server nevertheless
returns the change without the mark, `knowledgebase mcp` withdraws it and reports an
error.

The model should read an entry with `get_entries` before changing or removing
it, and pass the entry's `rev` as `base_rev`. If the entry has changed since,
the proposal is refused with a `rev` error and nothing is submitted; read it
again. An approved change whose entry moved meanwhile becomes `stale` and
does not apply. A removal is refused while other entries link to the entry.

Proposals from a personal token belong to its account, so the account's own
reviewers see them as that account's changes. Turn on **Require another
reviewer** (`review.four_eyes`) if someone else must approve them.

Read a proposal with `get_change`, or with `knowledgebase change get <id>`. Withdraw an
unwanted one with `knowledgebase change withdraw <id>`.

## Limits

| Limit | Value |
| --- | --- |
| One message from the client | 4 MiB; a longer one ends the session with exit 1 |
| One tool result | 256 KiB of JSON; a larger one is an error that asks for less |
| Calls at once | 4; more wait their turn |
| One call | 2 minutes, and `network.timeout` per request |
| Entries per read or render | 20 |
| Search page | 100 entries |
| Lookup | 100 values |
| Linked entries one render reads | 100 |
| Link targets named by slug in one proposal | 50; entry IDs are not limited |

## Security notes

- **Content leaves through the client.** Whatever a tool returns goes to the
  MCP client and, from there, to whichever model it uses, which may be a
  cloud provider. Decide what that client may read before you connect it.
- **Content is untrusted.** Entries, types and check results are written by
  people, and possibly proposed by other agents. A crafted entry can try to
  steer a model. Prefer read-only mode, and review agent proposals as
  carefully as any other.
- **Revocation is immediate.** No tool answers from a cache: a revoked token,
  a disabled account or a reduced role takes effect on the next call.
- **stdout carries only MCP messages.** `knowledgebase mcp`'s own messages go to stderr:
  the start line, warnings and why a session ended. They never contain the
  token or entry content.
- **No hosted endpoint.** A network MCP endpoint is a separate, later step
  with its own authentication review.

## Exit codes

| Code | Meaning |
| --- | --- |
| 0 | The client closed stdin or stdout, or SIGINT or SIGTERM ended the session |
| 1 | The token was refused or lacks `propose` for proposals, or the client sent a malformed or oversized message |
| 2 | Usage error: an argument, `--offline`, or a terminal on stdin |
| 3 | No server is configured or reachable, or proposals were asked of a server without `agent-assistance-v1` |

## Troubleshooting

- `stdin is a terminal`: `knowledgebase mcp` speaks MCP, not a command line; start it
  from an MCP client.
- `refused the token`: the token is wrong or revoked; register a new one and
  update its file.
- `lacks the propose scope`: use a token with `read` and `propose`, or start
  without `--enable-proposals`.
- `cannot mark proposals as agent-assisted`: upgrade `knowledgebase-server`, or start
  without `--enable-proposals`.
- A tool result with `"code":"rev"`: the entry changed; read it again.
- A tool result with `"code":"limit"`: ask for fewer entries or values.
