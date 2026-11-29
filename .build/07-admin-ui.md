# 07 — Admin UI

Status: done
Depends on: 06
Owner: agent

## Goal

The complete server-rendered admin: login, dashboard, entry browse/search/
edit, review with diff and checks, type and key editors, check configuration,
tokens and audit. Backups/settings pages are finished in step 08.

## Suggested order

1. Layout, login, dashboard, entries list/detail/editor, review diff and
   decision bar.
2. Types and keys editors.
3. Checks configuration and test runner, tokens, audit.

## Work

- [x] `web/` embedded assets:
  - `html/template` layout, partials, pages; htmx vendored with version and
    licence; one hand-written CSS file with light/dark and status colours;
  - CSP, security headers, no external assets; Markdown via goldmark with
    raw HTML off and safe link schemes.
- [x] Login/logout, sessions, CSRF for all unsafe forms and htmx requests;
  rate-limit feedback; permission-aware navigation.
- [x] Dashboard: counts, review summary, recent changes, backup/check
  warnings, quick actions. (Backup warnings and "back up now" arrive with
  step 08.)
- [x] Entries: list with filters/search/pagination; detail with rendered,
  fields, keys, links, history, changes; editor with type-driven widgets,
  preview, inline validation, save-as-change, remove with cleanup, dirty
  warning.
- [x] Review: queue; change detail with diff (per field, Markdown, link/key
  changes), structural result, check runs/logs/problems, polling while
  checking, approve/reject, force dialog (reason, warnings, secrets), recheck.
- [x] Types: list; editor sections basics/fields/keys/relations/renderers/
  emits/checks/advanced YAML; previews; save with revalidation of existing
  entries; delete guard.
- [x] Keys: list/editor; usage counts; validation against entries.
- [x] Checks: list/editor/test; check sets stage editor; bindings; recent runs.
- [x] Tokens: list/create (show once)/revoke; audit list.
- [x] Error/empty/loading states; 404/403/500 pages.
- [x] Tests:
  - page rendering for empty/list/detail/error states;
  - permission matrix for client/reviewer/admin;
  - CSRF/session expiry;
  - form validation and preserved input;
  - Markdown XSS fixtures;
  - htmx fragment responses for search, previews and check polling.
- [x] Manual checklist: keyboard navigation, focus, dark mode, responsive
      review page, dialogs, copy buttons. Written in
      `docs/admin-ui-checklist.md`; its human-only items are open there.

## Acceptance

- [x] An admin can log in, create a type, create an entry, submit it as a
      change, review the diff, approve it and see it published.
      (`TestUIAcceptanceTypeToPublishedEntry`)
- [x] A token with `review` but not `admin` can see the queue and
      approve/reject but cannot edit types or tokens; a client token gets 403
      on `/admin`. (`TestUIPermissions`, `TestUIReviewerCanDecide`,
      `TestUIReviewerRejects`; a client token's login is refused with 403, so
      it never holds a session)
- [x] A blocking check shows its problems and prevents approval; a warning
      does not. (`TestUIBlockedAndForce`, `TestUIWarningDoesNotBlock`)
- [x] Force requires a reason, shows the secrets warning, and the result is
      visibly forced with post-apply problems. (`TestUIBlockedAndForce`,
      golden `change-forced.html`)
- [x] Search, filters, pagination and type previews work without JavaScript;
      htmx improves them, and the core flows still submit as normal forms.
      (`TestUIEntriesWorkWithoutJavaScript`, `TestUITypeEditorSections`)
- [x] No inline script except the vendored htmx file; CSP has no violations
      in the manual check. (`TestUICSPHygiene`; Chromium pass of 2026-11-28 in
      `docs/admin-ui-checklist.md`)
- [x] All forms carry CSRF; a missing token is 403. (`TestUIFormsCarryCSRF`,
      `TestUIFormsRequireCSRF`, `TestUICSPHygiene`)
- [x] `scripts/check.sh` green; template/page goldens stable.

## Notes

- Use the same service layer as the API; do not call the API over HTTP from
  page handlers.
- The type editor is the largest page. Keep sections addressable by hash/tab
  and save the whole definition in one submit.
- Backups and settings are stubs here; step 08 wires them.

### Implementation notes

- Layout: templates and static assets live in the top-level `web/` package
  (`web.Files`, embedded), the handlers in `internal/server/ui*.go` and the
  tests in `internal/server/ui_*_test.go`. `.design/15` named
  `internal/server/web`; its table now names the real locations.
- Read pages accept a review or an admin token (`scopeUIView`); decisions keep
  the API's exact scopes (`review` to approve, reject and recheck, `force` to
  force, `admin` for configuration). Expired sessions redirect to the login
  page with `next`; htmx requests get `401` with `HX-Redirect` instead, so a
  fragment never swaps in the login page.
- CSRF: every unsafe form posts `_csrf`; `<body hx-headers>` sends
  `X-CSRF-Token` with every htmx request. A template scan test fails on a
  POST form without the token.
- htmx 2.0.4 is vendored with its licence and version (`web/README.md`) and
  configured through `<meta name="htmx-config">`. It injects no indicator
  `<style>` (the CSP would block it), runs no eval and executes no swapped
  scripts. The history cache is off, because it would copy page HTML,
  including CSRF fields, into localStorage. A history miss reloads the page.
- `web/static/app.js` is a small first-party script for the dirty-form
  warning, copy buttons and controls that only work with JavaScript. It is
  served from `'self'` and uses no eval, inline handlers or styles, so there
  is no inline script anywhere and the acceptance line holds. Every flow
  works without it.
- "Apply if checks pass" records the approval on the change as the
  `x-kb-apply-when-ready` member, which the change schema allows. The UI sets
  it only for review-scope tokens; the client API never does. The worker
  approves the change when its checks make it ready; a blocked or failed
  change still waits for a decision. Checks no longer run inside the HTTP
  request, where a timeout or client disconnect would have marked the change
  failed. The glossary has the term "Apply when ready".
- Type editor: one form with hash-addressable sections. Its form model keeps
  raw strings, so invalid input survives a re-render. "Add another" buttons
  re-render with a blank row (no JavaScript). An order number sorts fields and
  a checkbox removes rows. Previews render every renderer and emit against
  the type's latest entry or a generated sample, with optional emit sample
  inputs. YAML import (Save from YAML) and export sit under Advanced. Saving
  goes through `PutType`, which revalidates existing entries; a refusal links
  each affected entry. Key bindings keep the type's order. A test re-saves
  every seeded type through the rendered HTML form and requires an unchanged
  revision.
- Textareas: browsers submit CRLF and drop one leading newline. The server
  normalizes line breaks and every textarea starts with a newline, so a form
  round trip never rewrites stored text.
- Check editor: kind-specific inputs (command, HTTP, builtin). Config members
  the form does not cover stay in an "Other settings (JSON)" box. The checks
  page adds type bindings, warnings for missing sets and recent runs. The
  dashboard warns when an enabled command check in a set names a program
  that is not on `PATH`.
- Review page: per-member diffs, with an LCS line diff (`change.LineDiff`)
  for multi-line text and set diffs for tags, keys and links. A structure card
  revalidates open changes against the live store, so a moved base revision
  shows before approval. It also has a rendered preview, withdraw for the
  author and links to the applied entries. Polling stops with `HX-Refresh`
  when the checks finish, so the decision bar appears. The API's text diff
  now lists members for add and remove ops; set ops and the API goldens are
  unchanged.
- Determinism: relative ages use the server's clock (`Server.WithClock`), and
  check runs are stamped with the runner's clock, so page goldens do not move
  with wall time.
- A pagination bug was caught by tests: html/template query-escaped a
  prebuilt query string in `href`. Prebuilt queries are now `template.URL`.
- A one-off headless Chromium pass over the DevTools protocol checked 25
  page loads with the CSP on. It found and fixed a favicon 404, Chrome
  autofill warnings on `name` inputs, cramped editor rows and section
  headings hidden under the sticky header. Per ADR 0005 the script is not a
  committed test suite; the results are in `docs/admin-ui-checklist.md`.
- Not in this step: the backups and settings pages beyond read-only server
  information, and the read-only database, backup and migration banners.
  Step 08 adds them.

## References

- `.design/12-admin-ui.md`
- `.design/16-prototypes.md`
- `.design/14-security.md`
- `docs/adr/0005-admin-ui-is-server-rendered.md`
