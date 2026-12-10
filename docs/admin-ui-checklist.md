# Admin UI manual checklist

The admin UI has no browser test suite in v1 (ADR 0005). The `httptest`
page, permission, CSRF, session and golden tests in `internal/server`
(`ui_*_test.go`) cover behaviour. This checklist covers what only a browser
and a person can judge: keyboard use, focus, colour schemes, layout, dialogs
and the clipboard. Run it before a release and after a large UI change.

## Setup

```sh
go build -o /tmp/knowledgebase-server ./cmd/knowledgebase-server
(umask 077; /tmp/knowledgebase-server init --data /tmp/knowledgebase-ui > /tmp/knowledgebase-ui.token)   # admin token, shown once
/tmp/knowledgebase-server serve --data /tmp/knowledgebase-ui --listen 127.0.0.1:8080
```

Open `http://127.0.0.1:8080/admin`, paste the token from `/tmp/knowledgebase-ui.token`
and keep the browser's developer console open throughout. Create a
review-only token on the Tokens page (custom role, scope `review`) for the
permission items. Remove `/tmp/knowledgebase-ui` and the token file afterwards.

## Checklist

### Security headers and scripts

- [ ] The console shows no Content Security Policy violation on any page.
- [ ] The only scripts are `/admin/static/theme.js`, `/admin/static/htmx.min.js`
      and `/admin/static/app.js`; no inline `<script>`, `style` or `on*`
      attribute.
- [ ] JetBrains Mono loads from `/admin/static/fonts/`; the network panel shows
      no font or stylesheet request to another host.
- [ ] With JavaScript disabled: log in, search, filter and paginate entries,
      submit an entry, preview a type, approve and reject. Every flow still
      works as plain forms and links.

### Keyboard and focus

- [ ] The first Tab shows "Skip to content", which moves focus to the page.
- [ ] Tab order follows the visual order on the dashboard, entry editor,
      type editor and change page; every control shows a focus ring.
- [ ] The type editor's section links (Basics … Advanced) scroll the section
      heading into view below the sticky section tabs.
- [ ] The force disclosure and the Constraints disclosures open and close with
      Enter or Space.

### Colour schemes and layout

- [ ] Dark (the default) and light (the header toggle) keep text, statuses
      and diff colours readable; status is never shown by colour alone.
- [ ] The theme toggle switches at once, survives a reload and a new tab, and
      is hidden with JavaScript off (the page stays dark).
- [ ] The dashboard shows three columns at 1440 px, two at 1280 px and one at
      a phone width; the header tools move to a second row below 1340 px.
- [ ] The change page stacks diff, structure, decision and checks at tablet
      and phone widths without horizontal page scrolling.
- [ ] Long tables scroll horizontally inside their card.

### Dialogs, polling and feedback

- [ ] Force needs a reason and the acknowledgement box; the dialog states that
      a forced change can publish a secret.
- [ ] Delete pages for types, keys and checks name the object, and their
      button is disabled while the object is in use.
- [ ] A submitted change's checks panel updates as the checks finish, or
      every two seconds without a live stream, then the page reloads once to
      show the decision bar.
- [ ] Editing an entry, then leaving the page, asks for confirmation; saving
      does not.
- [ ] The entry editor preview and validation update shortly after typing.

### Live updates

- [ ] The header shows "live" once the page's stream opens. Stop the server:
      it changes to "offline", the checks and backup panels poll again, and
      the page says so; start the server and it returns to "live" by itself.
- [ ] In two browsers, a new dashboard, a filtered entries search and the
      review queue each update when an entry is added, edited and removed in
      the other browser, keeping the query, filters and page.
- [ ] An entry page updates when its entry changes; an open editor never
      reloads under the author, but warns that the entry moved and keeps the
      typed text. Submitting it is refused as stale.
- [ ] Unsaved filter text, a text selection or an opened section is not
      replaced; the page offers a Refresh notice instead, and the notice says
      only that the view changed.
- [ ] With two tabs of one browser open, both update, and the browser opens
      one stream for them (not one each); a background tab updates when it is
      shown again.
- [ ] Log out in one tab: the other tab's stream ends and says the session
      ended.
- [ ] With JavaScript off, none of this appears and every page still works.

### AI-assisted drafting

These need GitHub sign-in and drafting configured (see
[deployment](deployment.md#optional-ai-assisted-drafting)); use a test model
and non-sensitive text.

- [ ] A token session's new-entry editor shows no drafting widget. An approved
      contributor's shows the provider, model and the data that will be sent,
      and **Generate suggestion** sends nothing until the consent box is ticked.
- [ ] **Run local scan** reports whether it ran and what it found, and says it
      is not a guarantee; generating without it still works.
- [ ] A suggestion fills only empty fields, renders markup as text, leaves the
      author's typed values and checkboxes alone, and keeps the prompt and
      excerpts.
- [ ] A provider error, an exceeded rate limit and an expired receipt each keep
      every typed field; **Renew draft receipt** recovers the receipt.
- [ ] The submitted change shows the assisted-proposal notice, offers no force
      dialog and refuses approval from a token session; an approved reviewer's
      account session can approve or reject it.

### Settings, backups, export and import

- [ ] Settings: each editable field shows its source; a reset box appears only
      for database values; saving with nothing changed says so; an invalid
      value keeps the typed text, marks the field and saves nothing.
- [ ] "Back up now" shows the running notice, the status updates as the
      backup runs (or every two seconds without a live stream), and the page
      shows the finished backup.
- [ ] A backup link downloads the file with its name; `sha256sum -c` in the
      backup directory agrees with the list.
- [ ] A failed backup (point the directory at a file) shows a banner on every
      admin page, and not for a review-only token.
- [ ] Export downloads a `.jsonl` file; import's dry run of that file into a
      server that has the entries lists every conflict with its line, and
      offers no confirm button.
- [ ] Import into an empty server: the dry run offers "Import N entries", the
      confirm imports them and links the changes.

### Clipboard

- [ ] "Copy record", "Copy Markdown" and the copy button on a newly created
      token copy the exact text, over `http://127.0.0.1` and over an HTTPS
      base URL.
- [ ] A new token is shown once; reloading the page does not show it again.

## Runs

| Date | Who | Result |
| --- | --- | --- |
| 2026-11-28 | build agent (automated Chromium pass) | Partial; see below. |
| 2026-11-29 | build agent (automated Chromium pass, step 08 pages) | Partial; see below. |
| 2026-11-30 | build agent (automated Chromium pass, Glance redesign) | Partial; see below. |

The 2026-11-28 pass drove headless Chromium through the DevTools protocol
against a real `knowledgebase-server` with seeded data and the CSP on. It covered 25
page loads with no CSP violation, console error or JavaScript exception. The
only messages were the expected 404 on the not-found page and two automation
artefacts. Chrome blocked the dirty-form `beforeunload` prompt because no
person had interacted with the page, which shows the warning fires. A history
entry pushed after a scripted keystroke was marked skippable for the same
reason.

It verified that htmx loads without injecting styles. The live entry search
swaps the table and pushes the URL. The editor preview renders, sends the
CSRF header and validates as the title changes. `app.js` shows the copy and
refresh controls. The change page has no horizontal overflow at 390 px.
Screenshots of light, dark and narrow layouts were reviewed.

It could not judge keyboard order, focus visibility, screen reader output, a
real clipboard copy or a person's `beforeunload` prompt. Those items remain
open for the first human run.

The 2026-11-29 pass drove headless Chromium 156 through the DevTools protocol
against a real `knowledgebase-server` with backups, a post-backup command and imported
entries. The dashboard, settings (at 1280 px and 390 px), export, import and
audit pages and an import upload loaded with no CSP violation, console error
or JavaScript exception; the only message was the refused import's intended
422. Screenshots of the settings page and the import refusal report were
reviewed. The same limits as the first pass apply: keyboard order, focus,
screen readers and a person's judgement of the new items above remain open.

The 2026-11-30 pass followed the Glance redesign (ADR 0013). Headless
Chromium loaded fourteen admin pages through the DevTools protocol against a
real `knowledgebase-server` with demo entries, a forced change, check runs and a backup,
with the CSP on: no CSP violation, console error or exception, and JetBrains
Mono loaded on every page. The theme toggle switched to light, stored the
choice, kept it across a navigation and switched back. Screenshots of every
page in dark, the dashboard, change and entries pages in light, and the
dashboard at 1280, 1024 and 390 px, the change page at 768 px and the entries
page at 390 px were reviewed against Glance's own screenshots. Keyboard
order, focus visibility, screen readers and a person's judgement remain open.
