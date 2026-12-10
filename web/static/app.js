// knowledgebase admin UI enhancements. Everything here is optional: every page works
// as plain forms and links without JavaScript. This file is first-party,
// served from 'self', and uses no eval, inline handlers or inline styles.
(function () {
  "use strict";

  // Warn before leaving a form with unsaved edits. Forms opt in with
  // data-dirty-warn; submitting the form clears the flag.
  var dirty = new Set();
  function markDirty(event) {
    var form = event.target && event.target.form;
    if (form && form.hasAttribute("data-dirty-warn")) {
      dirty.add(form);
    }
  }
  document.addEventListener("input", markDirty, true);
  document.addEventListener("change", markDirty, true);
  document.addEventListener("submit", function (event) {
    dirty.delete(event.target);
  }, true);
  window.addEventListener("beforeunload", function (event) {
    if (dirty.size > 0) {
      event.preventDefault();
      event.returnValue = "";
    }
  });

  // Copy buttons are rendered hidden and shown only when this script runs.
  // data-copy names the element whose value or text is copied.
  function copyFrom(target) {
    var text = "value" in target ? target.value : target.textContent;
    if (navigator.clipboard && window.isSecureContext) {
      return navigator.clipboard.writeText(text);
    }
    // Plain HTTP on a tailnet has no async clipboard; fall back to a
    // selection copy, which still needs the user's click.
    if (typeof target.select === "function") {
      target.select();
    }
    return document.execCommand("copy") ? Promise.resolve() : Promise.reject(new Error("copy failed"));
  }
  function setupCopyButtons(root) {
    root.querySelectorAll("button[data-copy]").forEach(function (button) {
      if (button.dataset.copyReady) {
        return;
      }
      button.dataset.copyReady = "1";
      button.hidden = false;
      var label = button.textContent;
      button.addEventListener("click", function () {
        var target = document.querySelector(button.getAttribute("data-copy"));
        if (!target) {
          return;
        }
        copyFrom(target).then(function () {
          button.textContent = "Copied";
        }, function () {
          button.textContent = "Select and copy manually";
        }).finally(function () {
          window.setTimeout(function () { button.textContent = label; }, 2000);
        });
      });
    });
  }
  // Controls that only work with JavaScript are rendered hidden.
  function showScriptControls(root) {
    root.querySelectorAll("[data-js-only]").forEach(function (element) { element.hidden = false; });
  }

  // The header's theme toggle switches between the dark default and the
  // light palette. theme.js applies the saved choice before the first paint.
  function currentTheme() {
    return document.documentElement.getAttribute("data-theme") === "light" ? "light" : "dark";
  }
  function labelThemeToggle(button) {
    var next = currentTheme() === "light" ? "dark" : "light";
    button.setAttribute("aria-label", "Switch to the " + next + " theme");
    button.setAttribute("title", "Switch to the " + next + " theme");
  }
  function setupThemeToggle() {
    var button = document.querySelector("button[data-theme-toggle]");
    if (!button) {
      return;
    }
    labelThemeToggle(button);
    button.addEventListener("click", function () {
      var next = currentTheme() === "light" ? "dark" : "light";
      document.documentElement.setAttribute("data-theme", next);
      try {
        window.localStorage.setItem("kb-theme", next);
      } catch (err) {
        // Not saved; the choice lasts for this page only.
      }
      labelThemeToggle(button);
    });
  }

  document.addEventListener("DOMContentLoaded", function () {
    setupCopyButtons(document);
    showScriptControls(document);
    setupThemeToggle();
  });
  document.addEventListener("htmx:load", function (event) { setupCopyButtons(event.target); });
})();
