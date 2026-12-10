# 12 — Admin UI

The admin UI is served by `knowledgebase-server` at `/admin`, rendered with Go
`html/template` and enhanced with vendored htmx. No SPA, no Node build chain,
no external assets. See ADR 0005. It looks like the Glance dashboard: see
ADR 0013 and [Visual design](#visual-design).

## Principles

- **Server-rendered and complete without JavaScript.** Every action is a form
  or link; htmx only makes search, previews and check polling feel immediate,
  and `static/live.js` reads open views again when the knowledge base changes
  ([Live updates](#live-updates)).
- **Show the data and the decision.** A reviewer sees the diff, the checks and
  the force risks on one page.
- **One visual language.** Glance's dashboard look (ADR 0013): JetBrains
  Mono, a dark blue-grey page, titled widgets, one sand accent and clear
  status colours. Nothing decorative beyond that.
- **Safe by default.** Markdown is sanitized, all user text is escaped, forms
  carry CSRF tokens, and no third-party script or font is loaded.
- **Fast on a small host.** Server-rendered pages, one stylesheet, two
  vendored font files, no image assets except the favicon and icons drawn as
  inline SVG.

## Authentication and layout

- `/admin/login`: token paste form and, when configured, GitHub sign-in.
  A new GitHub identity gets a pending page with logout until an admin
  approves it; approval requires a fresh sign-in. Failed attempts are
  rate-limited and audited.
- Every page shows the signed-in account or token name, its role and a logout
  action in the header, and the server name and version in the footer.
- Navigation: Dashboard, Entries, Review, Types, Keys, Checks, Changelog,
  Audit, Tokens, Settings.
- A global search box queries entries from any page.
- A banner appears when the DB is read-only, the last backup failed, or a
  migration is pending.

### Permission matrix

| Area | Viewer | Contributor | Reviewer | Admin |
| --- | --- | --- | --- | --- |
| Dashboard, published entries, changelog | yes | yes | yes | yes |
| Submit/withdraw own changes | no | yes | yes | yes |
| Review queue and decisions | no | no | yes | yes |
| Checks | no | no | read-only | yes |
| Types/keys configuration, audit | no | no | no | yes |
| Accounts, service tokens, settings, backups | no | no | no | yes |
| Personal tokens and sessions | own | own | own | own |

`force` is a separate account grant. Token sessions retain their effective
scopes, and existing client service tokens continue to use the CLI rather
than the UI. A personal-token session does not manage the owner's account.
Only reviewers or admins can see other principals' pending changes.

## Pages

### Dashboard

- Three widget columns, as Glance lays out a page: a 300 px column with the
  knowledge base (entry total, types, DB size, server version), the change
  counts (pending, ready, blocked, failed, forced with problems) and entries
  by type; a flexible column with the review queue and recent changes; and a
  300 px column with shortcuts, the last backup and recent audit events.
- Counts: entries by type and pending/ready/blocked/failed changes among the
  latest 500 visible changes, not authoritative totals; non-reviewers see
  only their own changes. The dashboard also shows the main DB file size
  (excluding WAL), server version and, for admins, the last backup's age.
- Review queue summary with the oldest ready/blocked changes.
- Recent applied changes (changelog) and recent audit events.
- Warnings: missing checkers, last backup failed, pending migration, forced
  changes with problems.
- Quick actions: new entry, back up now, open review queue.

### Entries

- Table: slug, title, type, tags, keys (summary), updated, pending badge.
- Filters: type, tag (multi), key/value, full-text query, include archived?
  (no archive in v1), pending (own? admin sees all pending in review only).
- Sort: title, type, updated; pagination.
- Bulk selection is v1.1; v1 edits one entry.
- "New entry" picks a type and opens the editor.

### Entry detail

Tabs or sections:

- **Rendered**: the type's Markdown renderer, sanitized; the type's other
  formats are tabs in the widget title.
- **Fields**: every field with its label and value, raw.
- **Keys**: key names and values, with a warning if a value collides.
- **Links**: outgoing grouped by relation, incoming computed, missing targets
  highlighted (should not occur in published data).
- **History**: revisions with change, author, time and diff links.
- **Changes**: open and past changes touching this entry.

Actions: Edit, Remove, Render as…, Copy record, Copy a format.

### Entry editor

- Type is fixed after creation (shown, not editable).
- Title, slug (on add, with a suggestion), summary, tags, keys, links.
- Fields in type order, with widgets by kind: text, textarea, Markdown
  textarea with preview, number, checkbox, select, list editor.
- Markdown preview uses the type's `markdown` render, not just the field, so
  the author sees the whole document.
- Validation errors are inline, from the shared domain validator, before
  submission.
- "Save and review" submits a change. Admin can choose "Apply if checks
  pass"; otherwise the change goes to the review queue.
- Delete submits a remove change and offers "remove incoming links too"
  (`--cleanup` equivalent) when referenced.
- A dirty form warns before leaving.
- An approved account's new-entry editor offers optional AI-assisted drafting
  only when configured. It discloses the provider, model, prompt, type schema
  and explicitly supplied excerpts before consent. A separate local
  best-effort secret scan can run before sending. Suggestions fill empty
  fields and stay editable; boolean controls are left unchanged. A draft
  receipt binds the suggestion to its account session and can be renewed
  there. Generation creates neither an entry nor a change.

### Review queue and change detail

Queue: status (ready, blocked, failed), type, author, age, check summary.
Status tabs in the widget title (queue, ready, blocked, failed, checking,
pending, applied, all) are plain links, so the filter works without
JavaScript.

Change detail:

- Header: ID, status, author, message, timestamps, forced badge/reason.
- Assisted changes show minimal provenance and require an explicit account
  web-session decision. Force and apply-when-ready are unavailable.
- Diff: per entry, per field; Markdown line diffs; added/removed entries;
  links and keys separately. A rendered Markdown preview toggle.
- Structural result.
- Checks: each run with status, duration, problems, truncated logs, and a
  runner link. While checking, the page follows its live stream; htmx polls
  every 2 seconds only while it has none, until a terminal state.
- Decision bar: Approve (note), Reject (reason required). Blocked changes
  cannot be approved; the force action is separate.
- Force dialog: explains that policy checks will not gate, that secrets may
  publish, requires a reason, shows known problems, and records the action.
- Recheck button for failed infrastructure checks.
- Withdraw is the author's action; an admin can reject instead.

Approve is disabled while `checking` or `failed`; force is available to a
`force` token. After approval, the page shows `applying`, then `applied`, with
links to entries and the changelog.

### Types

List: name, title, group, entry count, check set, updated. Detail shows the
definition and affected entries.

Editor sections:

1. **Basics**: name (immutable after create), title, group, description.
2. **Fields**: reorderable rows; each with name, label, kind, required,
   constraints, description, format.
3. **Keys**: checkbox list from the registry with required flags.
4. **Relations**: name, label, target types, multiple, required.
5. **Renderers**: tabs for markdown, text and custom formats; template editor,
   scope, preview against a sample entry.
6. **Emits**: name, kind, template, sample inputs, parsed preview.
7. **Checks**: inherit toggle and set selector.
8. **Advanced**: the YAML definition, import/export, validation report.

Saving validates the definition and every existing entry. A breaking change
is refused with the affected entries; the UI links to them. A type delete is
disabled while entries use it.

### Keys

List and editor: name, title, input path, normalize, pattern, usage count.
Editing a key validates existing values; a pattern change that invalidates
entries is refused. A key in use cannot be deleted.

### Checks

- **Checks** list: name, kind, required, enabled, timeout, usage in sets,
  last run.
- **Check editor**: kind-specific form; command path/args/format/env_from,
  HTTP URL/headers_from, builtin options; test action against a selected
  entry.
- **Check sets**: stage editor (add stage, add check, reorder, remove),
  strict and stop-on-error; preview of the order.
- **Bindings**: global set and per-type inheritance/set, with a warning for
  types whose set does not exist.
- **Runs**: recent runs across changes, filterable; per-change logs.

### Changelog and audit

- Changelog: applied changes with sequence, time, author, entry and message;
  links to entry history and change. This is what `knowledgebase log` shows.
- Audit: admin-only, filterable by actor, action, subject and time. Shows token
  events, reviews, force reasons, type/key/check/settings changes, backups and
  restores. Append-only; no delete.

### Tokens

List: name, role, scopes, prefix, created, last used, disabled. Create:
name, role or custom scopes; the token is shown once with a copy button and a
warning. Revoke asks for confirmation and kills matching sessions. The admin
cannot recover an old token.

### Accounts

The admin lists GitHub account requests and approves a role, denies, disables
or changes access, with an optional explicit force grant. A signed-in account
can register a locally generated personal token with a subset of its grants,
revoke its own personal tokens and end its own GitHub sessions. Personal
tokens and sessions lose removed privileges on their next request. Account,
personal-token and session lists are paginated, so older credentials remain
visible and revocable; each query is bounded.

### Settings and backups

- Server info (read-only): version, API/schema, data dir, DB size, base URL,
  and every process setting with the layer that set it.
- Backups: enabled, directory, every, keep, on-start, last status; "Back up
  now"; list with size/time/download; post-backup hook (command from config,
  shown read-only; it is never editable in the UI because it runs a command).
- Checks defaults: parallel workers, per-check timeout, change budget. The
  global check set is shown here and edited on the Checks page.
- Each editable setting shows its source and, when the database sets it, a
  reset to the value underneath. Saving stores only changed values.
- Limits (read-only defaults in v1).
- Export: a page with the counts and a JSONL download.
- Import: upload an export for a dry run, read the report (what would be
  created, what is unchanged, every problem with its line), then confirm. The
  upload waits in memory for 30 minutes and only its uploader can confirm it.
- A running backup shows on the settings page, which follows its live
  stream, or polls every 2 seconds without one, and shows the result when it
  finishes. Without JavaScript, reload by hand.
- Backup warnings (a failed backup, a failed hook, a last success older than
  two intervals) are banners on every page for admins; the dashboard shows
  the last backup's age and a "Back up now" action.
- No editing of process settings (listen, data dir) in the UI; those are file
  configuration and require a restart.

## Interaction and feedback

- Every action returns a result page or an htmx fragment with a visible
  success/error message.
- Validation errors appear next to fields and in a summary; no alert dialogs.
- Destructive actions need a confirmation page or dialog with the exact
  object named; force needs its own dialog and reason.
- Long operations (checks, backup, import) show progress and can be left; the
  page follows its live stream, polls without one, or offers a refresh.
- Empty states explain how to create the first type/entry/check.

### Live updates

A signed-in page opens the admin UI's live stream
([09 — API](09-api.md#live-updates), ADR 0015) from the position it took
before it read anything, so a change that raced the page is replayed.
Views that can change elsewhere are marked with `data-live`: the dashboard,
the entries table with its current query, filters and page, the review
queue, a change (its own invalidations, and published changes that move its
structure result), an entry (only when its revision moved, checked with
`GET /admin/entries/{id}/rev`) and the backups widget.

- An invalidation makes the page read the view again with an ordinary GET,
  as a reload would. Nothing changes if the view is the same. Otherwise it
  is swapped in place, keeping the scroll position, when it is safe: no
  focus or selection inside it, no edited field and no opened disclosure.
  When it is not, a notice in the view says it changed and offers Refresh;
  the notice never says how many changes, as invalidations are coalesced.
- The entry editor never changes under its author. When the entry moves on
  the server, a warning says so and links to the current version; the text
  stays, and saving it is still refused as stale by the server.
- A hidden tab reads its views when shown again. One tab per browser holds
  the stream and passes what it hears to the others (where the browser has
  Web Locks and BroadcastChannel), so many tabs do not use up a browser's
  connections; a tab that takes over resumes from the last position.
- The header shows the stream's state: live, connecting, offline (retrying
  with a doubling pause up to a minute) or signed out (the session ended:
  reload to sign in). While the stream is live, check and backup polls skip
  their requests; when it is not, they poll as before. Without JavaScript,
  pages are unchanged and reload by hand.

## Visual design

The look is Glance's (ADR 0013), written for knowledgebase; no Glance code is copied.

- One stylesheet, `web/static/app.css`, built on CSS custom properties.
- **Type**: JetBrains Mono everywhere, vendored as Regular and Bold woff2
  under `web/static/fonts/` with its licence. Body text 13 px; list titles
  15 px; navigation 15 px; widget titles 14 px upper case.
- **Palette**: dark by default. Page `hsl(240 8% 9%)`; widget boxes one step
  lighter with a border four steps lighter and a 3 px base shadow; text at
  85 % (highlight), 73 % (paragraph), 58 % (base) and 35 % (separators and
  placeholders only) lightness; a `hsl(43 50% 70%)` sand accent for links,
  the current tab and primary buttons. Status colours: green ready and
  passed, blue pending and checking, orange blocked and warned, red failed,
  rejected and forced. A status is a dot plus its word, never colour alone.
- **Light theme**: the same structure on `hsl(240 8% 94%)` with dark text
  and a darker amber accent. The header toggle switches themes and the
  browser remembers the choice; `static/theme.js` applies it before the first
  paint. Without JavaScript the page is dark.
- **Header**: one bordered bar: the `knowledgebase` mark behind a divider, the
  navigation as tabs with an accent underline on the current page, then the
  entry search, the live updates status, the theme toggle, the user and log
  out. Below 1340 px the
  tools move to a second row of the bar; the navigation scrolls sideways
  rather than wrapping.
- **Widgets**: an upper-case title (with an optional count, link, tabs or
  small button) above a bordered box with 15 × 17 px padding. Lists inside
  use a title line and a meta line of items separated by `·`; tables use
  small upper-case headers and separator lines; name-and-value rows use the
  markets layout (name left, value right).
- **Columns**: the dashboard is 300 px / flexible / 300 px; detail and editor
  pages are flexible / 340 px; widgets stack 23 px apart and columns sit 25 px
  apart. Below 1300 px the dashboard has two columns, below 1100 px detail
  pages have one, below 900 px everything is one column.
- Tables: sticky header on long lists, horizontal scroll rather than clipped
  columns.
- Diff: tinted green and red rows with `+`/`-` markers, monospace; the
  markers keep the meaning without colour.
- Forms: labels above inputs, help text, inputs darker than their widget, an
  accent focus ring; 36 px controls on a mouse and 44 px on a touch screen.
- Responsive down to a phone; the review page stacks the diff and checks.

## Security

- Session cookie `HttpOnly`, `SameSite=Lax`, `Secure` when the base URL is
  HTTPS.
- CSRF token on every unsafe form and htmx request; reject a missing token.
- All strings escaped by `html/template`; Markdown rendered with raw HTML off
  and dangerous schemes blocked.
- CSP: `default-src 'self'; img-src 'self' data:; style-src 'self'; script-src
  'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'`.
  htmx is served from the binary, not a CDN.
- No secrets in pages, logs or HTML comments. Tokens shown once on creation.
- Uploads: none in v1 (no attachments). Import is a file picker with a size
  cap and dry-run.
- Admin actions are audited; failures do not reveal whether a token exists.

## Accessibility

- Semantic landmarks, headings in order, labels tied to inputs.
- Keyboard operable: navigation, filters, diff toggles, dialogs.
- Focus moved to the main heading after htmx navigation; live regions for
  check status changes. A view refreshed by live updates is announced
  politely, and its notice is a status, not an alert.
- Contrast checked for both themes: body and meta text at least 5:1, the
  accent at least 5:1 on light widgets; the 35 % grey is for separators and
  placeholders only. No colour-only status.
- `prefers-reduced-motion` respected.

## Testing

- Golden/HTML tests for each page's key states: empty, list, detail, error,
  checking, forced.
- Form validation tests for every field kind and type editor section.
- Permission tests: client, reviewer and admin on each route.
- CSRF and session tests.
- Markdown XSS fixtures.
- A manual checklist for htmx polling, previews, dialogs and keyboard use,
  and for live updates across two browsers.
- Stream tests on a real listener: what each viewer receives, rollback,
  replay and reset, revocation, limits, timeouts and shutdown.
