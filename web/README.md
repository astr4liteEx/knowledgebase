# Embedded admin assets

`knowledgebase-server` embeds this directory (`web.Files`). The admin UI loads no
external assets and uses no Node build chain (ADR 0005).

- `templates/`: `html/template` pages and partials, parsed when the server
  starts. Output is escaped by default; Markdown goes through goldmark with
  raw HTML off and a link-scheme filter.
- `static/app.css`: one hand-written stylesheet in Glance's look (ADR 0013):
  dark custom properties by default and a light set under
  `[data-theme="light"]`. It is knowledgebase's own CSS; Glance is AGPL-3.0 and none of
  its code is copied. Templates use no inline styles, so the CSP keeps
  `style-src 'self'`.
- `static/theme.js`: a tiny blocking script loaded in `<head>` before the
  stylesheet. It applies the theme saved in `localStorage` (`kb-theme`) so a
  light page never flashes dark. Without it the page is dark.
- `static/app.js`: a small first-party script for the dirty-form warning,
  copy buttons, the header theme toggle and controls that only work with
  JavaScript. It is optional; every page works without it. No eval, inline
  handlers or inline styles.
- `static/fonts/`: JetBrains Mono 2.304, Regular and Bold woff2, from
  `https://github.com/JetBrains/JetBrainsMono/releases/tag/v2.304`. See
  `fonts/JetBrainsMono.LICENSE` (SIL Open Font License 1.1) and
  `fonts/JetBrainsMono.VERSION`. Pages preload the Regular face.
- `static/favicon.svg`: the icon, drawn as SVG in the dark palette.
- `static/htmx.min.js`: htmx 2.0.4, vendored from
  `https://unpkg.com/htmx.org@2.0.4/dist/htmx.min.js`. See
  `static/htmx.LICENSE` (Zero-Clause BSD) and `static/htmx.VERSION`. Pages
  configure it with `<meta name="htmx-config">`: no injected indicator style,
  no eval, no swapped scripts and no history cache.

To update htmx, replace the three htmx files together, record the new version
and licence, then run `scripts/check.sh`. To update the font, replace both
woff2 files and the licence and version files together. `TestUICSPHygiene`
fails on inline styles, inline scripts, event handler attributes or
eval-dependent htmx attributes in the templates, and on `eval`, `innerHTML`
or style writes in `app.js` and `theme.js`.
