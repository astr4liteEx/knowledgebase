# 0013 — The admin UI follows Glance's look

Status: accepted (2026-11-30)

## Context

The first admin UI (step 07) used system fonts, a light and dark palette that
followed the operating system, and conventional cards. The owner asked for the
admin UI to look like [Glance](https://github.com/glanceapp/glance), the
self-hosted dashboard: a monospace face, a near-black blue-grey page, titled
widgets in bordered boxes, a tabbed header and a sand accent. knowledgebase's admin users
already live in terminals and dashboards like it, and the review pages are
dense lists of IDs, statuses and timestamps that a monospace grid reads well.

Glance is licensed under the GNU AGPL 3.0 and knowledgebase under MIT, so its CSS,
templates and icons cannot be copied into knowledgebase.

## Decision

The admin UI adopts Glance's visual language, written for knowledgebase from scratch:

- **Type**: JetBrains Mono, the face Glance uses, vendored under
  `web/static/fonts/` (Regular and Bold woff2 from release 2.304) with its SIL
  Open Font License and version file, and served by the binary like htmx.
- **Palette**: dark by default, measured from Glance's default theme: page
  `hsl(240 8% 9%)`, widgets one step lighter with a border four steps lighter
  and a 3 px base shadow, text at 85/73/58/35 % lightness and a
  `hsl(43 50% 70%)` accent. A light palette uses the same structure.
- **Theme choice**: a header toggle switches dark and light and stores the
  choice in `localStorage`. `static/theme.js` is a blocking first-party
  script in `<head>` that applies it before the first paint; without
  JavaScript the page is dark and the toggle is hidden.
- **Layout**: a bordered header bar with the `knowledgebase` mark, the navigation as
  tabs with an accent underline, then the search, theme toggle and user. Pages
  are columns of widgets: an uppercase title above a bordered box. The
  dashboard has Glance's three columns (300 px, flexible, 300 px); detail
  pages put the object in the main column and context in a 340 px side
  column. Status is a coloured dot plus its word.
- Every rule is new CSS in `web/static/app.css`; no Glance code, markup or
  asset is copied.

The server-rendered model, htmx, the CSP and the no-external-assets rule of
ADR 0005 are unchanged.

## Alternatives

- **Keep the system-font look.** Lighter and already tested, but not what the
  owner wants the tool to feel like.
- **Copy Glance's stylesheet.** The quickest exact match, but AGPL code would
  change the licence terms of an MIT project. Rejected.
- **Use the system monospace font.** No vendored files, but the look then
  depends on what each machine has installed (DejaVu Sans Mono on most
  Linux hosts), and the font is most of Glance's character.
- **Follow `prefers-color-scheme` by default.** Respects the system setting,
  but a light-mode machine would never show the requested look first. The
  toggle is one click and is remembered.

## Consequences

- The binary grows by about 190 KNOWLEDGEBASE of fonts. Their licence is embedded beside
  them and served at `/admin/static/fonts/JetBrainsMono.LICENSE`; release
  notes and attribution must name it with htmx.
- The theme follows the browser, not the account: another browser starts
  dark.
- `theme.js` is a second first-party script and is covered by the CSP hygiene
  test like `app.js`.
- Body text is 13 px monospace, as in Glance. Buttons and inputs are 36 px
  high on a mouse and 44 px on a touch screen.
- Light mode is no longer automatic for an operating system set to light.
