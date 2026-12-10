# 11 — The admin UI should look like Glance

Type: design
Status: done
Found in: 13

The owner asked for the admin UI to look like the Glance dashboard
(https://github.com/glanceapp/glance) instead of the step 07 system-font
look. That changes the visual design in `.design/12-admin-ui.md`, which is
locked, so it needs an ADR before the stylesheet changes.

## Resolution

Done between steps 13 and 14, at the owner's request:

- ADR 0013 records the decision; `.design/12-admin-ui.md` (principles,
  layout, dashboard, review queue and visual design), the decision register,
  `web/README.md`, the admin UI checklist and the glossary (**Widget**)
  follow it.
- `web/static/app.css` is a new stylesheet in Glance's look, written for knowledgebase:
  Glance is AGPL-3.0, so no Glance code, markup or asset is copied. The
  palette was measured from Glance's own screenshots.
- JetBrains Mono 2.304 (Regular and Bold woff2, SIL OFL 1.1) is vendored
  under `web/static/fonts/` with its licence and version files, and served as
  `font/woff2`.
- Dark is the default; a header toggle switches to light and
  `web/static/theme.js` applies the saved choice before the first paint.
- Every template is restructured into widgets and columns: the dashboard
  has Glance's three columns, the review queue has status tabs, the entry
  page has format tabs. Forms, field names, CSRF fields, htmx attributes and
  ids are unchanged.
- Tests: the UI page goldens are regenerated; `TestUICSPHygiene` also covers
  `theme.js` and checks it loads before the stylesheet; the static asset test
  covers the script and both fonts.
- A headless Chromium pass loaded fourteen pages with the CSP on and found no
  violation or console error; the theme toggle round trip and screenshots at
  1440, 1280, 1024, 768 and 390 px were checked (see the checklist's runs).

Step 14's admin UI review and licence attribution cover the new look and the
font.

## Comments
