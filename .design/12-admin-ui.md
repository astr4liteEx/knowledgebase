# 12 — Admin UI

The admin UI is served by `kb-server` at `/admin`, rendered with Go
`html/template` and enhanced with vendored htmx. No SPA, no Node build chain,
no external assets. See ADR 0005.

## Principles

- **Server-rendered and complete without JavaScript.** Every action is a form
  or link; htmx only makes search, previews and check polling feel immediate.
- **Show the data and the decision.** A reviewer sees the diff, the checks and
  the force risks on one page.
- **One visual language.** System fonts, a restrained palette, clear status
  colours, generous whitespace, no decorative dashboards.
- **Safe by default.** Markdown is sanitized, all user text is escaped, forms
  carry CSRF tokens, and no third-party script or font is loaded.
- **Fast on a small host.** Server-rendered pages, small CSS, no image assets
  except a wordmark and icons drawn as SVG.

## Authentication and layout

- `/admin/login`: token paste form. A successful login creates a session
  cookie and redirects to the dashboard. Failed attempts are rate-limited and
  audited.
- Every page shows the server name, the logged-in token name, and a logout
  action.
- Navigation: Dashboard, Entries, Review, Types, Keys, Checks, Changelog,
  Audit, Tokens, Settings.
- A global search box queries entries from any page.
- A banner appears when the DB is read-only, the last backup failed, or a
  migration is pending.

### Permission matrix

| Area | Client | Review scope | Admin |
| --- | --- | --- | --- |
| Dashboard | no | yes | yes |
| Entries read | no (CLI only) | yes | yes |
| Entry edit | no | no | yes |
| Review queue | no | yes | yes |
| Types/keys | no | no | yes |
| Checks | read-only | read-only | yes |
| Changelog | no | yes | yes |
| Audit | no | no | yes |
| Tokens/settings/backups | no | no | yes |

v1 has no browser experience for client tokens. A client uses the CLI. A
token with `review` but not `admin` can log in to review but not configure;
that is a custom token, not a third role.

## Pages

### Dashboard

- Counts: entries by type, pending/ready/blocked changes, failed check runs,
  last backup age, DB size, server version.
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

- **Rendered**: the type's Markdown renderer, sanitized.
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

### Review queue and change detail

Queue: status (ready, blocked, failed), type, author, age, check summary.

Change detail:

- Header: ID, status, author, message, timestamps, forced badge/reason.
- Diff: per entry, per field; Markdown line diffs; added/removed entries;
  links and keys separately. A rendered Markdown preview toggle.
- Structural result.
- Checks: each run with status, duration, problems, truncated logs, and a
  runner link. While checking, htmx polls every 2 seconds until a terminal
  state.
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
  links to entry history and change. This is what `kb log` shows.
- Audit: admin-only, filterable by actor, action, subject and time. Shows token
  events, reviews, force reasons, type/key/check/settings changes, backups and
  restores. Append-only; no delete.

### Tokens

List: name, role, scopes, prefix, created, last used, disabled. Create:
name, role or custom scopes; the token is shown once with a copy button and a
warning. Revoke asks for confirmation and kills matching sessions. The admin
cannot recover an old token.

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
- A running backup shows on the settings page, which polls every 2 seconds
  and reloads when it finishes. Without JavaScript, reload by hand.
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
  page polls or offers a refresh.
- Empty states explain how to create the first type/entry/check.

## Visual design

- One stylesheet, CSS custom properties, light and dark via
  `prefers-color-scheme`.
- System font stack; 14–16 px body; max content width for prose.
- Colours: neutral surfaces, one accent, status colours for
  pending/checking/ready/blocked/failed/applied/forced. Do not use colour
  alone; pair with text or an icon.
- Tables: sticky header on long lists, horizontal scroll rather than clipped
  columns.
- Diff: red/green backgrounds with `+`/`-` markers, line numbers, and a
  no-colour fallback.
- Forms: labels above inputs, help text, 44 px touch targets, keyboard focus
  rings.
- Responsive down to a tablet; the review page stacks the diff and checks.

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
  check status changes.
- Contrast checked for both themes; no colour-only status.
- `prefers-reduced-motion` respected.

## Testing

- Golden/HTML tests for each page's key states: empty, list, detail, error,
  checking, forced.
- Form validation tests for every field kind and type editor section.
- Permission tests: client, reviewer and admin on each route.
- CSRF and session tests.
- Markdown XSS fixtures.
- A manual checklist for htmx polling, previews, dialogs and keyboard use.
