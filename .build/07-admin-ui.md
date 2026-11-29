# 07 — Admin UI

Status: in-progress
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

- [ ] `web/` embedded assets:
  - `html/template` layout, partials, pages; htmx vendored with version and
    licence; one hand-written CSS file with light/dark and status colours;
  - CSP, security headers, no external assets; Markdown via goldmark with
    raw HTML off and safe link schemes.
- [ ] Login/logout, sessions, CSRF for all unsafe forms and htmx requests;
  rate-limit feedback; permission-aware navigation.
- [ ] Dashboard: counts, review summary, recent changes, backup/check
  warnings, quick actions.
- [ ] Entries: list with filters/search/pagination; detail with rendered,
  fields, keys, links, history, changes; editor with type-driven widgets,
  preview, inline validation, save-as-change, remove with cleanup, dirty
  warning.
- [ ] Review: queue; change detail with diff (per field, Markdown, link/key
  changes), structural result, check runs/logs/problems, polling while
  checking, approve/reject, force dialog (reason, warnings, secrets), recheck.
- [ ] Types: list; editor sections basics/fields/keys/relations/renderers/
  emits/checks/advanced YAML; previews; save with revalidation of existing
  entries; delete guard.
- [ ] Keys: list/editor; usage counts; validation against entries.
- [ ] Checks: list/editor/test; check sets stage editor; bindings; recent runs.
- [ ] Tokens: list/create (show once)/revoke; audit list.
- [ ] Error/empty/loading states; 404/403/500 pages.
- [ ] Tests:
  - page rendering for empty/list/detail/error states;
  - permission matrix for client/reviewer/admin;
  - CSRF/session expiry;
  - form validation and preserved input;
  - Markdown XSS fixtures;
  - htmx fragment responses for search, previews and check polling.
- [ ] Manual checklist: keyboard navigation, focus, dark mode, responsive
      review page, dialogs, copy buttons.

## Acceptance

- [ ] An admin can log in, create a type, create an entry, submit it as a
      change, review the diff, approve it and see it published.
- [ ] A token with `review` but not `admin` can see the queue and
      approve/reject but cannot edit types or tokens; a client token gets 403
      on `/admin`.
- [ ] A blocking check shows its problems and prevents approval; a warning
      does not.
- [ ] Force requires a reason, shows the secrets warning, and the result is
      visibly forced with post-apply problems.
- [ ] Search, filters, pagination and type previews work without JavaScript;
      htmx improves them, and the core flows still submit as normal forms.
- [ ] No inline script except the vendored htmx file; CSP has no violations
      in the manual check.
- [ ] All forms carry CSRF; a missing token is 403.
- [ ] `scripts/check.sh` green; template/page goldens stable.

## Notes

- Use the same service layer as the API; do not call the API over HTTP from
  page handlers.
- The type editor is the largest page. Keep sections addressable by hash/tab
  and save the whole definition in one submit.
- Backups and settings are stubs here; step 08 wires them.

## References

- `.design/12-admin-ui.md`
- `.design/16-prototypes.md`
- `.design/14-security.md`
- `docs/adr/0005-admin-ui-is-server-rendered.md`
