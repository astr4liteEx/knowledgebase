// knowledgebase live updates. When something a page shows may have changed elsewhere,
// the server sends a live invalidation on the page's stream, and this script
// reads that view again with an ordinary GET. An invalidation carries no
// record, and the server's own checks, such as an edit's base revision, stay
// decisive. Everything here is optional: without JavaScript, or while no
// stream is open, the page works as before, with polling and manual refresh.
// Like app.js, it is first-party and uses no eval, inline handlers or inline
// styles; a reread view is parsed, compared and swapped in through htmx.
//
// A view is an element with an id and data-live naming the invalidations it
// shows (sync, change, backup). Optional attributes:
//   data-live-change  only that change's invalidations
//   data-live-entry   check this entry's revision against data-live-rev first
//   data-live-stale   do not reread: reveal this warning when the entry moved
//   data-live-fragment  ask for the htmx fragment rather than the whole page
//   data-live-notice  the text shown when the view cannot refresh by itself
// Polling elements marked data-live-poll skip their requests while a stream
// is open, and resume when it is not.
(function () {
  "use strict";

  var meta = document.querySelector('meta[name="kb-live"]');
  if (!meta || !window.EventSource || !window.fetch || !window.DOMParser) {
    return;
  }

  var position = meta.content;
  var state = "";
  var signedOut = false;
  var labels = {
    connecting: ["pending", "connecting", "Connecting to live updates."],
    live: ["ready", "live", "This page updates when the knowledge base changes."],
    offline: ["blocked", "offline", "Live updates are paused. The page retries; reload to see changes now."],
    "signed-out": ["failed", "signed out", "This session has ended. Reload the page to sign in again."]
  };

  function setState(next) {
    if (state === next) {
      return;
    }
    state = next;
    var element = document.getElementById("live-status");
    if (element) {
      element.className = "live-status status status-" + labels[next][0];
      element.textContent = labels[next][1];
      element.title = labels[next][2];
      element.hidden = false;
    }
    broadcast({ type: "state", state: next });
  }

  function announce(text) {
    var element = document.getElementById("live-announce");
    if (element) {
      element.textContent = text;
    }
  }

  // ---- views ---------------------------------------------------------------

  var tracked = {};
  var generations = {};

  // An htmx swap of a view (a search, a poll) makes a reread that started
  // before it stale.
  document.addEventListener("htmx:afterSwap", function (event) {
    var target = event.detail && event.detail.target;
    if (target && target.id) {
      generations[target.id] = (generations[target.id] || 0) + 1;
    }
  });

  function invalidate(kind, changeID) {
    document.querySelectorAll("[data-live][id]").forEach(function (element) {
      var kinds = element.getAttribute("data-live").split(/\s+/);
      if (kind !== "*" && kinds.indexOf(kind) < 0) {
        return;
      }
      var only = element.getAttribute("data-live-change");
      if (kind === "change" && changeID && only && only !== changeID) {
        return;
      }
      schedule(element.id);
    });
  }

  // schedule rereads one view at a time; an invalidation during a reread
  // runs one more, and a hidden page waits until it is shown.
  function schedule(id) {
    if (signedOut) {
      return;
    }
    var entry = tracked[id] || (tracked[id] = {});
    if (document.hidden) {
      entry.dirty = true;
      return;
    }
    if (entry.busy) {
      entry.again = true;
      return;
    }
    entry.busy = true;
    refresh(id, false).catch(function () {}).then(function () {
      entry.busy = false;
      if (entry.again) {
        entry.again = false;
        schedule(id);
      }
    });
  }

  document.addEventListener("visibilitychange", function () {
    if (document.hidden) {
      return;
    }
    Object.keys(tracked).forEach(function (id) {
      if (tracked[id].dirty) {
        tracked[id].dirty = false;
        schedule(id);
      }
    });
  });

  function refresh(id, force) {
    var element = document.getElementById(id);
    if (!element) {
      return Promise.resolve();
    }
    var entryID = element.getAttribute("data-live-entry");
    if (!entryID) {
      return reread(id, force);
    }
    return currentRevision(entryID).then(function (rev) {
      var current = document.getElementById(id);
      if (!current) {
        return undefined;
      }
      var stale = current.hasAttribute("data-live-stale");
      if (rev === current.getAttribute("data-live-rev") || (stale && rev === undefined)) {
        return undefined;
      }
      if (stale) {
        // Never touch an editor's form; say the entry moved.
        if (current.hidden) {
          current.hidden = false;
          announce("This entry has changed since you opened it.");
        }
        return undefined;
      }
      return reread(id, force);
    });
  }

  // currentRevision answers the entry's revision, "" when it is gone, or
  // undefined when it cannot tell.
  function currentRevision(entryID) {
    return fetch("/admin/entries/" + encodeURIComponent(entryID) + "/rev", {
      credentials: "same-origin", cache: "no-store", redirect: "manual",
      headers: { "X-KNOWLEDGEBASE-Live": "1" }
    }).then(function (response) {
      if (response.status === 404) {
        return "";
      }
      if (!response.ok) {
        return undefined;
      }
      return response.json().then(function (body) {
        return body.status === "published" ? body.rev : "";
      });
    }, function () {
      return undefined;
    });
  }

  function reread(id, force) {
    var element = document.getElementById(id);
    if (!element) {
      return Promise.resolve();
    }
    var url = element.getAttribute("data-live-src") || window.location.href;
    var headers = { "X-KNOWLEDGEBASE-Live": "1" };
    if (element.hasAttribute("data-live-fragment")) {
      headers["HX-Request"] = "true";
    }
    var generation = generations[id] || 0;
    var page = window.location.href;
    return fetch(url, {
      credentials: "same-origin", cache: "no-store", redirect: "manual", headers: headers
    }).then(function (response) {
      if (!response.ok) {
        // Removed, forbidden or signed out: only a reload can say which.
        notice(id, "This view has changed. Reload the page to see it.", true);
        return undefined;
      }
      return response.text().then(function (html) {
        var current = document.getElementById(id);
        if (!current || (generations[id] || 0) !== generation || window.location.href !== page) {
          return;
        }
        var fresh = new DOMParser().parseFromString(html, "text/html").getElementById(id);
        if (!fresh) {
          notice(id, "This view has changed. Reload the page to see it.", true);
          return;
        }
        if (sameView(current, fresh)) {
          clearNotice(current);
          return;
        }
        if (!force && !safe(current)) {
          notice(id);
          return;
        }
        swapIn(current, html);
        announce("Updated.");
      });
    });
  }

  // sameView compares a view with the server's, ignoring what scripts
  // changed: the notice, revealed copy buttons and script-only controls.
  function sameView(current, fresh) {
    var copy = current.cloneNode(true);
    copy.querySelectorAll(".live-notice").forEach(function (bar) { bar.remove(); });
    copy.querySelectorAll("[data-copy], [data-js-only]").forEach(function (control) {
      control.hidden = true;
      control.removeAttribute("data-copy-ready");
    });
    return copy.isEqualNode(fresh);
  }

  // safe says whether replacing a view would lose nothing: no focus or
  // selection inside it, no edited field and no disclosure opened.
  function safe(element) {
    var active = document.activeElement;
    if (active && active !== document.body && element.contains(active)) {
      return false;
    }
    var selection = window.getSelection ? window.getSelection() : null;
    if (selection && !selection.isCollapsed && selection.anchorNode && element.contains(selection.anchorNode)) {
      return false;
    }
    if (element.querySelector("details[open]")) {
      return false;
    }
    var fields = element.querySelectorAll("input, textarea, select");
    for (var i = 0; i < fields.length; i++) {
      if (edited(fields[i])) {
        return false;
      }
    }
    return true;
  }

  function edited(field) {
    if (field.type === "checkbox" || field.type === "radio") {
      return field.checked !== field.defaultChecked;
    }
    if (field.tagName === "SELECT") {
      for (var i = 0; i < field.options.length; i++) {
        if (field.options[i].selected !== field.options[i].defaultSelected) {
          return true;
        }
      }
      return false;
    }
    return field.value !== field.defaultValue;
  }

  // notice offers a refresh in a view that should not change under the
  // reader. It says the view changed, never how much: invalidations are
  // coalesced and do not count changes.
  function notice(id, text, reload) {
    var element = document.getElementById(id);
    if (!element) {
      return;
    }
    var bar = element.querySelector(":scope > .live-notice");
    if (!bar) {
      bar = document.createElement("div");
      bar.className = "alert alert-info small live-notice";
      bar.setAttribute("role", "status");
      var label = document.createElement("span");
      var button = document.createElement("button");
      button.type = "button";
      button.className = "small";
      button.textContent = "Refresh";
      button.addEventListener("click", function () {
        if (bar.hasAttribute("data-reload")) {
          window.location.reload();
          return;
        }
        refresh(id, true).catch(function () { window.location.reload(); });
      });
      bar.appendChild(label);
      bar.appendChild(button);
      element.insertBefore(bar, element.firstChild);
    }
    bar.firstChild.textContent = text || element.getAttribute("data-live-notice") || "This view has changed.";
    if (reload) {
      bar.setAttribute("data-reload", "");
    } else {
      bar.removeAttribute("data-reload");
    }
  }

  function clearNotice(element) {
    var bar = element.querySelector(":scope > .live-notice");
    if (bar) {
      bar.remove();
    }
  }

  function swapIn(element, html) {
    var id = element.id;
    var x = window.scrollX;
    var y = window.scrollY;
    var fresh = new DOMParser().parseFromString(html, "text/html").getElementById(id);
    if (!fresh) {
      return;
    }
    element.replaceWith(document.adoptNode(fresh));
    var swapped = document.getElementById(id);
    if (swapped) {
      // What htmx's own swaps announce, so app.js wires the new copy buttons.
      swapped.dispatchEvent(new CustomEvent("htmx:load", { bubbles: true }));
    }
    if (window.scrollX !== x || window.scrollY !== y) {
      window.scrollTo(x, y);
    }
  }

  // While a stream is open, polls it makes redundant are skipped; they run
  // again as soon as it is not.
  document.addEventListener("htmx:beforeRequest", function (event) {
    var source = event.detail && event.detail.elt;
    if (state === "live" && source && source.hasAttribute && source.hasAttribute("data-live-poll")) {
      event.preventDefault();
    }
  });

  // ---- the stream ------------------------------------------------------------

  function changeIDOf(data) {
    try {
      return JSON.parse(data).id || "";
    } catch (err) {
      return "";
    }
  }

  function handle(name, id, data) {
    if (id) {
      position = id;
    }
    switch (name) {
    case "ready":
      delay = 1000;
      setState("live");
      break;
    case "reset":
      invalidate("*");
      break;
    case "sync":
      invalidate("sync");
      break;
    case "change":
      invalidate("change", changeIDOf(data));
      break;
    case "backup":
      invalidate("backup");
      break;
    case "auth":
      signOut();
      break;
    }
  }

  // One tab per browser holds the stream and passes what it hears to the
  // others, so many open tabs do not use up the browser's connections.
  var channel = null;
  try {
    channel = window.BroadcastChannel ? new BroadcastChannel("kb-live") : null;
  } catch (err) {
    channel = null;
  }
  var leading = false;
  var release = null;
  var source = null;
  var timer = 0;
  var delay = 1000;

  function broadcast(message) {
    if (channel && leading) {
      try {
        channel.postMessage(message);
      } catch (err) {
        // A peer that cannot hear us falls back to its own refresh.
      }
    }
  }

  function lead(done) {
    if (signedOut) {
      done();
      return;
    }
    leading = true;
    release = done;
    connect();
  }

  function connect() {
    if (!leading || signedOut) {
      return;
    }
    window.clearTimeout(timer);
    setState("connecting");
    var stream = new EventSource("/admin/live?since=" + encodeURIComponent(position));
    source = stream;
    ["ready", "reset", "sync", "change", "backup", "auth"].forEach(function (name) {
      stream.addEventListener(name, function (event) {
        broadcast({ type: "event", name: name, id: event.lastEventId, data: event.data });
        handle(name, event.lastEventId, event.data);
      });
    });
    stream.onerror = function () {
      if (source !== stream) {
        return;
      }
      if (stream.readyState === EventSource.CLOSED) {
        // Refused or not a stream: retry later, backing off, from the
        // position last seen so the gap is replayed.
        stream.close();
        source = null;
        setState("offline");
        timer = window.setTimeout(connect, delay / 2 + Math.random() * delay / 2);
        delay = Math.min(delay * 2, 60000);
      } else {
        // The browser reconnects by itself, sending Last-Event-ID.
        setState("connecting");
      }
    };
  }

  function signOut() {
    signedOut = true;
    window.clearTimeout(timer);
    if (source) {
      source.close();
      source = null;
    }
    setState("signed-out");
    if (leading) {
      leading = false;
      if (release) {
        release();
        release = null;
      }
    }
  }

  // newer reports whether position a is past b, or from another server
  // instance, whose positions say nothing about this one's.
  function newer(a, b) {
    var pa = String(a).split("-");
    var pb = String(b).split("-");
    return pa[0] !== pb[0] || Number(pa[1]) > Number(pb[1]);
  }

  function onPeer(message) {
    if (!message) {
      return;
    }
    if (leading) {
      if (message.type === "hello") {
        broadcast({ type: "position", position: position, state: state });
      }
      return;
    }
    switch (message.type) {
    case "event":
      handle(message.name, message.id, message.data);
      break;
    case "state":
      if (!signedOut && labels[message.state]) {
        setState(message.state);
      }
      break;
    case "position":
      // What the stream heard before this tab was listening.
      if (message.position && newer(message.position, position)) {
        position = message.position;
        invalidate("*");
      }
      if (!signedOut && labels[message.state]) {
        setState(message.state);
      }
      break;
    }
  }

  if (channel && navigator.locks && typeof navigator.locks.request === "function") {
    channel.onmessage = function (event) { onPeer(event.data); };
    setState("connecting");
    navigator.locks.request("kb-live", function () {
      return new Promise(function (resolve) { lead(resolve); });
    }).catch(function () {});
    channel.postMessage({ type: "hello" });
  } else {
    lead(function () {});
  }
})();
