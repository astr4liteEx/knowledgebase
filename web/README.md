# Embedded admin assets

`kb-server` embeds this directory (`web.Files`). The admin UI loads no
external assets and uses no Node build chain (ADR 0005).

- `templates/`: `html/template` pages and partials, parsed when the server
  starts. Output is escaped by default; Markdown goes through goldmark with
  raw HTML off and a link-scheme filter.
- `static/app.css`: one hand-written stylesheet with light and dark custom
  properties. Templates use no inline styles, so the CSP keeps
  `style-src 'self'`.
- `static/app.js`: a small first-party script for the dirty-form warning,
  copy buttons and controls that only work with JavaScript. It is optional;
  every page works without it. No eval, inline handlers or inline styles.
- `static/favicon.svg`: the icon, drawn as SVG.
- `static/htmx.min.js`: htmx 2.0.4, vendored from
  `https://unpkg.com/htmx.org@2.0.4/dist/htmx.min.js`. See
  `static/htmx.LICENSE` (Zero-Clause BSD) and `static/htmx.VERSION`. Pages
  configure it with `<meta name="htmx-config">`: no injected indicator style,
  no eval, no swapped scripts and no history cache.

To update htmx, replace the three htmx files together, record the new version
and licence, then run `scripts/check.sh`. `TestUICSPHygiene` fails on inline
styles, inline scripts, event handler attributes or eval-dependent htmx
attributes in the templates.
