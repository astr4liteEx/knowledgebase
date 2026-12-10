// browser.mjs drives real Chromium pages for the live update tests. It is
// run by TestLiveTwoBrowsers with the system's Chromium, Google Chrome or
// Chromium binary; it needs Node 20 or later and no packages.
//
// It opens two browsers, as two people would: one shows an entries search,
// the other the dashboard, which later navigates to an entry editor. It
// waits until their live streams are open, then prints READY for each
// mutation the test should make on the server. After each, it waits for the
// pages to converge without reloading, and finally prints PASS, or an ERROR
// line and exit status 1.
//
//   node --experimental-websocket browser.mjs <base-url> <session-cookie>
//
// The cookie is a session credential; it is never printed.

import { spawn } from "node:child_process";
import { accessSync, constants, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join as joinPath } from "node:path";
import { join } from "node:path";
import { createInterface } from "node:readline";

const [base, cookie] = process.argv.slice(2);
if (!base || !cookie) {
  console.error("usage: browser.mjs <base-url> <session-cookie>");
  process.exit(2);
}
const browserPath = process.env.KNOWLEDGEBASE_BROWSER || "chromium";
const timeout = Number(process.env.KNOWLEDGEBASE_BROWSER_TIMEOUT_MS || 30000);
// A browser starting beside a full test run needs longer than a page does.
const startTimeout = Number(process.env.KNOWLEDGEBASE_BROWSER_START_TIMEOUT_MS || 90000);
const children = [];

// Chromium puts its process-singleton socket under TMPDIR, and a UNIX
// socket path is short, so a long TMPDIR aborts the browser. Give it the
// shortest writable one.
function tempRoot() {
  for (const root of ["/tmp", tmpdir()]) {
    try {
      accessSync(root, constants.W_OK);
      return root;
    } catch (err) {
      // Try the next root.
    }
  }
  return tmpdir();
}
const shortTmp = tempRoot();

function profileDir() {
  return mkdtempSync(joinPath(shortTmp, "kb-live-browser-"));
}

function fail(message) {
  console.log("ERROR " + String(message).replace(/\s+/g, " ").slice(0, 1000));
  process.exitCode = 1;
  throw new Error(message);
}

function cleanup() {
  for (const { child, profile } of children) {
    try { child.kill("SIGKILL"); } catch (err) { /* already gone */ }
    try { rmSync(profile, { recursive: true, force: true }); } catch (err) { /* best effort */ }
  }
}
process.on("exit", cleanup);

function sleep(ms) {
  return new Promise((resolve) => setTimeout(resolve, ms));
}

// launch starts one headless browser and attaches to a fresh target in it.
async function launch(name) {
  const profile = profileDir();
  const child = spawn(browserPath, [
    "--headless=new",
    "--no-sandbox",
    "--disable-gpu",
    "--disable-dev-shm-usage",
    "--disable-extensions",
    "--no-first-run",
    "--no-default-browser-check",
    "--disable-background-networking",
    // One tab per browser, kept active: a background tab is hidden, and a
    // hidden tab defers its refresh until it is shown again.
    "--disable-backgrounding-occluded-windows",
    "--disable-renderer-backgrounding",
    "--remote-debugging-port=0",
    "--user-data-dir=" + profile,
    "about:blank",
  ], { stdio: ["ignore", "ignore", "pipe"], env: { ...process.env, TMPDIR: shortTmp } });
  children.push({ child, profile });
  const said = [];
  const endpoint = await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(name + ": the browser did not start: " +
      said.slice(-3).join(" / ").slice(0, 600))), startTimeout);
    createInterface({ input: child.stderr }).on("line", (line) => {
      const match = /DevTools listening on (ws:\/\/\S+)/.exec(line);
      if (match) {
        clearTimeout(timer);
        resolve(match[1]);
        return;
      }
      if (!/dbus|Fontconfig|Failed to connect to the bus/.test(line)) {
        said.push(line.trim());
      }
    });
    child.on("exit", (code, signal) => {
      clearTimeout(timer);
      reject(new Error(name + ": the browser exited (" + code + " " + signal + "): " + said.join(" / ").slice(0, 600)));
    });
  });

  const socket = new WebSocket(endpoint);
  await new Promise((resolve, reject) => {
    socket.addEventListener("open", resolve, { once: true });
    socket.addEventListener("error", () => reject(new Error(name + ": cannot reach the browser")), { once: true });
  });
  let nextID = 0;
  const pending = new Map();
  const listeners = new Map();
  socket.addEventListener("message", (event) => {
    const message = JSON.parse(event.data);
    if (message.id && pending.has(message.id)) {
      const { resolve, reject } = pending.get(message.id);
      pending.delete(message.id);
      if (message.error) {
        reject(new Error(message.method + ": " + message.error.message));
      } else {
        resolve(message.result || {});
      }
      return;
    }
    if (message.method) {
      const key = (message.sessionId || "") + " " + message.method;
      for (const listener of listeners.get(key) || []) {
        listener(message.params || {});
      }
    }
  });
  function send(method, params = {}, sessionId) {
    const id = ++nextID;
    const payload = { id, method, params };
    if (sessionId) {
      payload.sessionId = sessionId;
    }
    socket.send(JSON.stringify(payload));
    return new Promise((resolve, reject) => {
      pending.set(id, { resolve, reject });
      setTimeout(() => {
        if (pending.has(id)) {
          pending.delete(id);
          reject(new Error(method + " timed out"));
        }
      }, timeout);
    });
  }
  function on(sessionId, method, listener) {
    const key = sessionId + " " + method;
    if (!listeners.has(key)) {
      listeners.set(key, []);
    }
    listeners.get(key).push(listener);
  }
  const { targetId } = await send("Target.createTarget", { url: "about:blank" });
  const { sessionId } = await send("Target.attachToTarget", { targetId, flatten: true });
  await send("Page.enable", {}, sessionId);
  await send("Runtime.enable", {}, sessionId);
  await send("Network.enable", {}, sessionId);
  on(sessionId, "Runtime.exceptionThrown", (params) => {
    const details = params.exceptionDetails || {};
    const text = details.exception && details.exception.description ? details.exception.description : details.text;
    console.log("JSERROR " + name + ": " + text);
  });
  await send("Network.setCookie", {
    name: "kb_session", value: cookie, url: base, path: "/admin",
    httpOnly: true, sameSite: "Lax",
  }, sessionId);
  return {
    name, socket, sessionId, send, on,
    close() { try { socket.close(); } catch (err) { /* closed */ } },
  };
}

async function openPage(browser, path) {
  const { sessionId, send, on } = browser;
  // Listen before navigating, so a fast load is never missed.
  let loaded = false;
  const loadWait = new Promise((resolve) => {
    on(sessionId, "Page.loadEventFired", () => {
      if (!loaded) {
        loaded = true;
        resolve();
      }
    });
  });
  const loadTimer = setTimeout(() => {
    if (!loaded) {
      fail(browser.name + ": " + path + " did not load");
    }
  }, timeout);
  await send("Page.navigate", { url: base + path }, sessionId);
  await loadWait;
  clearTimeout(loadTimer);
  const page = {
    browser, path,
    async eval(expression) {
      const result = await browser.send("Runtime.evaluate", {
        expression, returnByValue: true, awaitPromise: true,
      }, sessionId);
      if (result.exceptionDetails) {
        fail("evaluate " + expression + ": " + result.exceptionDetails.text);
      }
      return result.result.value;
    },
    async until(expression, what) {
      const deadline = Date.now() + timeout;
      while (Date.now() < deadline) {
        if (await page.eval(expression)) {
          return;
        }
        await sleep(100);
      }
      const state = await page.eval(`(async function () {
        var status = document.getElementById('live-status');
        var table = document.getElementById('entries-table');
        var fresh = '';
        try {
          var response = await fetch(window.location.href, {
            credentials: 'same-origin', cache: 'no-store',
            headers: window.location.pathname === '/admin/entries' ? { 'HX-Request': 'true' } : {}
          });
          var text = await response.text();
          fresh = response.status + ': ' + (text.indexOf('live-browser-added') >= 0 ? 'has' : 'lacks') + ' the added note';
        } catch (err) {
          fresh = 'failed: ' + err;
        }
        var regions = Array.from(document.querySelectorAll('[data-live][id]')).map(function (el) {
          return el.id + '[' + el.getAttribute('data-live') + ']';
        }).join(', ');
        return 'live status: ' + (status ? status.textContent : 'none') +
          '\\nnotices: ' + document.querySelectorAll('.live-notice').length +
          '\\nrows: ' + Array.from(document.querySelectorAll('#entries-table tbody tr')).map(function (r) {
            return r.textContent.replace(/\\s+/g, ' ').slice(0, 100);
          }).join(' | ').slice(0, 400) +
          '\\ntable: ' + (table ? table.innerText.replace(/\\s+/g, ' ').slice(0, 400) : 'none') +
          '\\nkbs: ' + (document.getElementById('w-kb') ? document.getElementById('w-kb').textContent.replace(/\\s+/g, ' ').slice(0, 200) : 'none') +
          '\\nregions: ' + regions +
          '\\nfresh: ' + fresh;
      })()`);
      fail(browser.name + " " + page.path + ": timed out waiting for " + what + ": " + state);
    },
  };
  await page.eval("window.__kbNoReload = 'kept'");
  await page.until("document.getElementById('live-status') && !document.getElementById('live-status').hidden && " +
    "document.getElementById('live-status').textContent === 'live'", "the live stream to open");
  return page;
}

function say(step) {
  console.log("READY " + step);
}

function row(selector, text) {
  return "Array.from(document.querySelectorAll(" + JSON.stringify(selector) + ")).some(function (el) { return el.textContent.indexOf(" +
    JSON.stringify(text) + ") >= 0; })";
}

try {
  const [first, second] = await Promise.all([launch("search"), launch("dashboard")]);
  const search = await openPage(first, "/admin/entries?q=live-check&type=note");
  const dashboard = await openPage(second, "/admin");
  const totalExpression = "document.querySelector('#live-dashboard .headline-value').textContent";
  const dashboardTotal = await dashboard.eval(totalExpression);

  // The add: the new note appears in the search, and the dashboard count
  // changes.
  say("add");
  await search.until(row("#entries-table tbody tr", "live-browser-added"), "the added note in the search");
  await dashboard.until(totalExpression + " !== " + JSON.stringify(dashboardTotal),
    "the dashboard total to change");
  if (await search.eval("document.getElementById('q').value") !== "live-check" ||
    await search.eval("document.getElementById('type').value") !== "note") {
    fail("the search query or filter was replaced");
  }

  // The edit: the search shows the new title, the dashboard its recent change.
  say("edit");
  await search.until(row("#entries-table tbody tr", "Live note edited"), "the edited title");
  await dashboard.until("document.querySelector('[aria-labelledby=\"w-recent\"]').textContent.indexOf('live-note') >= 0",
    "the dashboard's recent changes");

  // The editor, in the second browser, holds a draft while another edit
  // lands: the draft stays and the stale warning appears.
  const editor = await openPage(second, "/admin/entries/live-note/edit");
  await editor.eval(`(function () {
    var input = document.querySelector('#title');
    input.value = 'A draft title';
    input.dispatchEvent(new Event('input', { bubbles: true }));
    return true;
  })()`);
  say("editor");
  await editor.until("document.getElementById('live-stale') && !document.getElementById('live-stale').hidden",
    "the stale warning");
  if (await editor.eval("document.querySelector('#title').value") !== "A draft title") {
    fail("the editor's typed text was replaced");
  }

  // The removal: the row leaves the search.
  say("remove");
  await search.until("!" + row("#entries-table tbody tr", "live-note"), "the removed note to leave the search");

  if (await search.eval("window.__kbNoReload") !== "kept") {
    fail("the search page was reloaded instead of updated in place");
  }
  console.log("PASS");
} catch (err) {
  if (!process.exitCode) {
    console.log("ERROR " + String(err && err.message ? err.message : err).replace(/\s+/g, " ").slice(0, 1000));
    process.exitCode = 1;
  }
} finally {
  for (const { child } of children) {
    try { child.kill("SIGKILL"); } catch (err) { /* gone */ }
  }
}
