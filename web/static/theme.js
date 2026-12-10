// knowledgebase admin UI theme. Loaded without defer in <head>, so the saved palette is
// applied before the page paints. Dark is the default; the header toggle in
// app.js stores "light" or "dark" in localStorage under kb-theme. First-party,
// served from 'self'; no eval, inline handlers or inline styles.
(function () {
  "use strict";
  try {
    var theme = window.localStorage.getItem("kb-theme");
    if (theme === "light" || theme === "dark") {
      document.documentElement.setAttribute("data-theme", theme);
    }
  } catch (err) {
    // Storage can be off (private windows, policies); the default applies.
  }
})();
