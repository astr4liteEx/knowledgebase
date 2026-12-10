# 16 — Prototypes

These are feel prototypes: CLI transcripts and wireframes to argue about
before the implementation hardens. They are not pixel or byte contracts. The
contracts are in [09 — API](09-api.md) and [10 — CLI](10-cli.md).

## CLI feel

### First run

```text
$ knowledgebase-server init --data /srv/knowledgebase --admin-name admin
knowledgebase-server 0.1.0-dev
created /srv/knowledgebase/knowledgebase.sqlite
admin token (shown once; store it now):
<token printed by init, 48 characters>
```

```text
$ KNOWLEDGEBASE_ADMIN_TOKEN='<token printed by init>' knowledgebase-server serve --data /srv/knowledgebase
knowledgebase-server 0.1.0-dev listening on 127.0.0.1:8080
database /srv/knowledgebase/knowledgebase.sqlite (wal)
checks: 2 workers, prosecheck 0.1.0
backups: /backups every 24h, keep 14
```

```text
$ knowledgebase server login --url http://127.0.0.1:8080
token: ********
logged in to knowledgebase.example.test as admin (admin, all scopes)
```

```text
$ knowledgebase status
server    http://127.0.0.1:8080  ok  0.1.0  api 1  schema 1
cache     ~/.local/share/knowledgebase/cache.sqlite  cursor 0  empty
pending   0 changes
```

### A table

```text
$ knowledgebase entry get --type report-finding
TYPE             SLUG                       TITLE                              TAGS           UPDATED
report-finding   reflected-xss              Reflected cross-site scripting     web, xss       2026-11-28
report-finding   smb-signing-disabled       SMB signing not required           windows, smb   2026-11-27
report-finding   tls-weak-protocols         Weak TLS protocol versions         tls            2026-11-27
3 entries
```

### A detail

```text
$ knowledgebase entry get reflected-xss
Reflected cross-site scripting
report-finding · reflected-xss · high
tags: web, xss
keys: nessus.plugin_id 11219, 10231; cve CVE-2024-0001
links: related → sql-injection-login

# Reflected cross-site scripting

User-controlled input is reflected in the response without encoding...

## Remediation

Encode output and validate input on the server...

## Proof of concept

Send the following request...
```

### A proposal

```text
$ knowledgebase entry set reflected-xss content.remediation \
    "Encode all output in the response context and validate input on the server."
submitted chg_01j9x2k7c4m3n8p1q6r5s4t3u2 as pending
run `knowledgebase change get chg_01j9x2k7c4m3n8p1q6r5s4t3u2` to follow it
```

```text
$ knowledgebase change get
ID       STATUS   TYPE             SLUG             MESSAGE
chg_...  ready    report-finding   reflected-xss    Fix remediation wording

$ knowledgebase change get chg_01j9x2k7c4m3n8p1q6r5s4t3u2
Change chg_01j9x2k7c4m3n8p1q6r5s4t3u2
ready · laptop · 2026-11-28T12:04:11Z
"Fix remediation wording"

report-finding reflected-xss
  content.remediation
  - Validate input on the server...
  + Encode all output in the response context and validate input on the server...

checks
  spell     passed   1.2s
  style     passed   0.9s
  lint      passed   0.4s
  secrets   passed   0.7s
```

```text
$ knowledgebase change approve chg_01j9x2k7c4m3n8p1q6r5s4t3u2 --note "clearer"
applied chg_01j9x2k7c4m3n8p1q6r5s4t3u2
report-finding reflected-xss rev sha256:9c1f… now published
```

### The scanner pipeline

Given hand-written `nessus-result` records for two hosts and one plugin:

```text
$ cat scan.jsonl | knowledgebase match --key nessus.plugin_id --type report-finding --emit finding
{"kind":"finding","title":"Reflected cross-site scripting","severity":"high","sections":{"description":"...","remediation":"..."},"targets":[{"host":"app.example.test","port":443,"protocol":"tcp"}],"x-kb":{"id":"kb_01j...","slug":"reflected-xss"}}
{"kind":"finding","title":"SMB signing not required","severity":"medium","sections":{"description":"...","remediation":"..."},"targets":[{"host":"dc.example.test","port":445,"protocol":"tcp"}],"x-kb":{"id":"kb_01j...","slug":"smb-signing-disabled"}}
knowledgebase: 3 values had no entry
```

The full pipeline:

```text
$ nessie results --min-severity low scan.nessus \
    | knowledgebase match --key nessus.plugin_id --type report-finding --emit finding \
    | report scope match --drop-out-of-scope \
    | report finding add
F-001  Reflected cross-site scripting  high    app.example.test:443
F-002  SMB signing not required         medium  dc.example.test:445
2 findings added
```

### Missing entries are quiet unless asked

```text
$ cat plugin-ids.txt | knowledgebase match --key nessus.plugin_id --type report-finding
...records...
knowledgebase: 3 values had no entry

$ cat plugin-ids.txt | knowledgebase match ... --report-missing
...records...
{"kind":"problem","command":"match","rule":"no-entry","level":"warning","message":"no report-finding for nessus.plugin_id 19506"}
...
```

### Command cheatsheets

```text
$ knowledgebase entry add --type command --title "Show the current branch" \
    --tag git --tag version-control \
    --field command='git branch --show-current' \
    --field description='Print the checked-out branch.' \
    --message "Add a git branch cheat"
submitted chg_01j... as pending
```

```text
$ knowledgebase render --type command --tag git --format navi
% git, version-control
# Show the current branch
git branch --show-current
```

```text
$ knowledgebase render --type command --format arsenal
- name: Show the current branch
  description: Print the checked-out branch.
  command: git branch --show-current
  tags: [git, version-control]
```

### Offline

```text
$ knowledgebase entry get --offline --type report-finding
...table from cache...

$ knowledgebase entry get --offline --type report-finding --json | head -1
{"kind":"kb-entry", ..., "rev":"sha256:..."}
```

```text
$ knowledgebase match --offline ... < ids.txt
knowledgebase: cache is 2h old; run `knowledgebase sync` for the latest entries
...records...
```

### Changelog

```text
$ knowledgebase log --since 7d
SEQ   WHEN                   AUTHOR   ACTION   ENTRY                    MESSAGE
4812  2026-11-28T12:04:11Z   admin    set      reflected-xss            Fix remediation wording
4811  2026-11-28T10:22:03Z   laptop   add      git-branch-show          Add a git branch cheat
4809  2026-11-27T16:01:44Z   admin    set      smb-signing-disabled     Clarify SMBv1
```

## Admin UI wireframes

### Dashboard

```text
┌ knowledgebase ────────────────────────────────────────────────────────────── admin ▾ ┐
│ Dashboard   Entries   Review 3   Types   Keys   Checks   Changelog        │
│ Admin · knowledgebase.example.test ───────────────────────────────────────────────────│
│                                                                           │
│  Entries 1,284        Pending 3       Ready 2       Blocked 1             │
│  Last backup 2h ago   DB 48 MiB       Checks ok     Forced with problems 1│
│                                                                           │
│  Review queue                                        Recent changes       │
│  ┌──────────────────────────────────────────┐        ┌──────────────────┐ │
│  │ chg_…  ready    report-finding  4m      │        │ 4812 set reflect…│ │
│  │ chg_…  blocked  command          9m     │        │ 4811 add git-br… │ │
│  │ chg_…  ready    command         12m     │        │ 4809 set smb-si… │ │
│  └──────────────────────────────────────────┘        └──────────────────┘ │
│                                                                           │
│  Warnings: 1 forced change has secrets problems → review                  │
└───────────────────────────────────────────────────────────────────────────┘
```

### Entries

```text
Entries                                             [+ New entry]
[ search entries… ]  Type: all ▾  Tags: [web ×] [git ×]  Sort: updated ▾

SLUG                     TITLE                          TYPE             TAGS        UPDATED
reflected-xss            Reflected cross-site scripting report-finding   web, xss    2d
smb-signing-disabled     SMB signing not required       report-finding   windows     3d
git-branch-show          Show the current branch        command          git         4d
...
```

### Entry editor

```text
Edit entry · report-finding · reflected-xss                         [Cancel] [Save]
┌───────────────────────────────────────┬──────────────────────────────────┐
│ Title  [Reflected cross-site…      ]  │ Preview                          │
│ Slug   reflected-xss (immutable)      │ # Reflected cross-site scripting │
│ Tags   [web ×] [xss ×] [+ tag]        │                                  │
│ Keys   nessus.plugin_id [11219 ×]…    │ User input is reflected…         │
│ Links  related → [sql-injection… ×]   │                                  │
│                                       │ ## Remediation                   │
│ Severity [high ▾]                     │ Encode output…                   │
│ Description                           │                                  │
│ ┌───────────────────────────────────┐ │                                  │
│ │ User-controlled input is…         │ │                                  │
│ └───────────────────────────────────┘ │                                  │
│ Remediation                           │                                  │
│ ┌───────────────────────────────────┐ │                                  │
│ │ Encode all output…                │ │                                  │
│ └───────────────────────────────────┘ │                                  │
│ [ ] Apply when checks pass            │                                  │
└───────────────────────────────────────┴──────────────────────────────────┘
```

### Review

```text
Change chg_01j… · ready · laptop · 4m ago
"Fix remediation wording"
[Approve] [Reject] [Recheck] [Force…]

┌ Diff ─────────────────────────────────────┬ Checks ──────────────────────┐
│ report-finding reflected-xss              │ spell     passed  1.2s       │
│ content.remediation                       │ style     passed  0.9s       │
│ - Validate input on the server…           │ lint      passed  0.4s       │
│ + Encode all output in the response…      │ secrets   passed  0.7s       │
│                                           │                              │
│ [ ] Show rendered preview                 │ 0 errors, 0 warnings         │
└───────────────────────────────────────────┴──────────────────────────────┘
```

### Type editor

```text
Type report-finding                                     [Cancel] [Save type]
Basics  Fields  Keys  Relations  Renderers  Emits  Checks  Advanced

Fields                                                 [+ Add field]
┌──────────────┬───────────┬──────────┬──────────┬────────────────────────┐
│ Name         │ Label     │ Kind     │ Required │ Options                │
├──────────────┼───────────┼──────────┼──────────┼────────────────────────┤
│ severity     │ Severity  │ enum     │ yes      │ critical, high, …      │
│ description  │ Descript… │ markdown │ yes      │                        │
│ remediation  │ Remediat… │ markdown │ yes      │                        │
│ poc          │ Proof of… │ markdown │ no       │                        │
│ references   │ Reference │ list     │ no       │ max 50                 │
└──────────────┴───────────┴──────────┴──────────┴────────────────────────┘
Entry count 412 · breaking change check: 0 entries affected
```

### Checks

```text
Checks                                              [+ New check]
NAME       KIND      REQUIRED  ENABLED  TIMEOUT  USED IN
secrets    command   yes       yes      120s     baseline
spell      command   yes       yes      120s     full, commands
style      command   yes       yes      120s     full
lint       command   no        yes      120s     full
key-collisions builtin no      yes      30s      baseline

Check sets
full       stages: [spell style] → [lint] → [secrets]   stop on error
baseline   stages: [secrets] [key-collisions]           strict
```

## Design notes from the prototypes

- The CLI table is compact; detail views are for reading and copying.
- Pending/ready/blocked are always words plus colour, never colour alone.
- The review page is one screen: diff, checks, decision.
- The entry editor preview uses the type's Markdown render, so what checks
  see is what the author sees.
- Force is never adjacent to Approve; it has its own dialog and a reason
  field. The dialog says secrets may publish.
- The admin UI uses no icons where a word is clearer; no charts in v1.
