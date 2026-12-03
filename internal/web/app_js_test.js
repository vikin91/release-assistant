const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const test = require("node:test");
const vm = require("node:vm");

const appSource = fs.readFileSync(path.join(__dirname, "static/app.js"), "utf8");
const storageKey = "release-assistant:sections";

function emitter(properties = {}) {
  const listeners = new Map();
  return Object.assign(properties, {
    addEventListener(type, callback) {
      const callbacks = listeners.get(type) || [];
      callbacks.push(callback);
      listeners.set(type, callbacks);
    },
    emit(type, event = {}) {
      for (const callback of listeners.get(type) || []) callback(event);
    },
  });
}

function makeDetails({ id = "", foldKey = "", open = false } = {}) {
  return emitter({ id, dataset: foldKey ? { foldKey } : {}, open, tagName: "DETAILS" });
}

function makePage({ sections = [], storage = new Map(), session = "session:1", hash = "", search, storageFails = false, activityLog, fetchActivity, livePage, fetchDashboard, fetchQueue, parseDashboard, clipboard, jumpToLatest, now = Date.now } = {}) {
  const byId = new Map(sections.filter((section) => section.id).map((section) => [section.id, section]));
  if (activityLog) {
    byId.set("activity-log", activityLog);
    byId.set("activity-refresh-error", { hidden: true, textContent: "" });
    if (jumpToLatest) byId.set("activity-jump-latest", jumpToLatest);
  }
  if (livePage) {
    byId.set("live-dashboard", livePage.dashboard);
    byId.set("dashboard-refresh-status", livePage.status);
  }
  const links = [];
  const intervals = [];
  const timeouts = [];
  let reloads = 0;
  const sessionStorage = {
    getItem(key) {
      if (storageFails) throw new Error("storage unavailable");
      return storage.get(key) ?? null;
    },
    setItem(key, value) {
      if (storageFails) throw new Error("storage unavailable");
      storage.set(key, value);
    },
  };
  const document = emitter({
    body: { dataset: { loading: "false", session } },
    activeElement: null,
    querySelectorAll(selector) {
      if (selector === "details") return livePage ? livePage.dashboard.querySelectorAll("details") : sections;
      if (selector === "[data-open-section]") return links;
      return livePage ? livePage.dashboard.querySelectorAll(selector) : [];
    },
    querySelector(selector) {
      if (selector === "header" && livePage) return livePage.header;
      return null;
    },
    getElementById(id) {
      return byId.get(id) || (livePage ? livePage.dashboard.querySelectorAll("[id]").find((node) => node.id === id) : null) || null;
    },
  });
  for (const section of sections) section.addEventListener("toggle", () => document.emit("toggle", { target: section }));
  if (livePage) document.body.dataset = { ...livePage.body.dataset };
  const window = emitter({
    sessionStorage,
    navigator: { clipboard },
    location: { hash, search: search ?? (livePage?.body.dataset.activeTab ? `?tab=${livePage.body.dataset.activeTab}` : ""), reload() { reloads += 1; } },
    setInterval(callback) { intervals.push(callback); },
    setTimeout(callback, delay) { callback.delay = delay; timeouts.push(callback); return callback; },
    clearTimeout(callback) { const index = timeouts.indexOf(callback); if (index >= 0) timeouts.splice(index, 1); },
    scrollX: 0, scrollY: 0,
    scrollTo(x, y) { this.scrollX = x; this.scrollY = y; },
  });
  window.history = {
    pushState(_state, _title, target) { this.replaceState(_state, _title, target); },
    replaceState(_state, _title, target) { const parsed = new URL(target, "http://localhost"); window.location.search = parsed.search; window.location.hash = parsed.hash; },
  };
  return {
    document,
    window,
    links,
    intervals,
    timeouts,
    reloads: () => reloads,
    start() {
      vm.runInNewContext(appSource, {
        document, window, AbortSignal, URLSearchParams,
        Date: class extends Date { static now() { return now(); } },
        FormData: class {
          constructor(form) {
            return [...form.querySelectorAll('input[type="hidden"]'), ...form.querySelectorAll("select")]
              .map(({ name, value }) => [name, value]);
          }
        },
        fetch: (url, options) => (
          url === "/activity" ? fetchActivity : options.method === "POST" ? fetchQueue : fetchDashboard
        )(url, options),
        DOMParser: class { parseFromString(text) { return parseDashboard(text); } },
      });
      document.emit("DOMContentLoaded");
    },
    stored() {
      return JSON.parse(storage.get(storageKey))?.sections || {};
    },
  };
}

function savedState(sections, session = "session") {
  return new Map([[storageKey, JSON.stringify({ session, sections })]]);
}

test("copies the exact command text and reports clipboard failures", async () => {
  const command = "cdrox\ngit status\n";
  const writes = [];
  const clipboard = { writeText: async (text) => writes.push(text) };
  const page = makePage({ clipboard });
  const status = { textContent: "" };
  const block = { querySelector: (selector) => ({ "pre code": { textContent: command }, "[data-copy-status]": status })[selector] };
  const button = { dataset: { copyText: "" }, closest: () => block };
  const click = () => page.document.emit("click", {
    target: { closest: (selector) => selector === "[data-copy-text]" ? button : null },
  });
  page.start();
  click();
  await new Promise(setImmediate);
  assert.deepEqual(writes, [command]);
  assert.equal(status.textContent, "Copied");
  page.timeouts.shift()();
  assert.equal(status.textContent, "");

  clipboard.writeText = async () => { throw new Error("clipboard denied"); };
  click();
  await new Promise(setImmediate);
  assert.equal(status.textContent, "Select and copy the text manually.");
});

test("copies CVE summary groups and links in both clipboard formats and falls back to plain text", async () => {
  const url = "https://www.cve.org/CVERecord?id=CVE-2026-119373";
  const secondURL = "https://www.cve.org/CVERecord?id=CVE-2026-119374";
  const plain = "RC summary\n\nrelease-collector + release-fact (2 CVEs)\n\n" +
    "1. sqlite-libs → 2 (2 CVEs)\n   CVSS 7.8 · CVE-2026-119373, CVE-2026-119374";
  const html = "RC summary\n\n<strong>release-collector + release-fact (2 CVEs)</strong>\n\n" +
    "<strong>1. sqlite-libs → 2</strong> (2 CVEs)\n   CVSS 7.8 · " +
    `<a href="${url}">CVE-2026-119373</a>, <a href="${secondURL}">CVE-2026-119374</a>`;
  const expected = "RC summary\n\nrelease-collector + release-fact (2 CVEs)\n\n" +
    `1. sqlite-libs → 2 (2 CVEs)\n   CVSS 7.8 · CVE-2026-119373 (${url}), CVE-2026-119374 (${secondURL})`;
  const writes = [];
  const clipboard = { write: async ([item]) => writes.push(item), writeText: async (text) => writes.push(text) };
  const page = makePage({ clipboard });
  page.window.ClipboardItem = class { constructor(formats) { this.formats = formats; } };
  page.window.Blob = Blob;
  const value = {
    innerHTML: html,
    cloneNode() {
      const copy = { textContent: plain };
      copy.querySelectorAll = () => [[url, "CVE-2026-119373"], [secondURL, "CVE-2026-119374"]]
        .map(([href, id]) => ({ href, after: (suffix) => {
          copy.textContent = copy.textContent.replace(id, id + suffix);
        } }));
      return copy;
    },
  };
  const status = { textContent: "" };
  const block = { querySelector: (selector) => ({ "pre code": value, "[data-copy-status]": status })[selector] };
  const button = { dataset: { copyText: "", copyLinks: "" }, closest: () => block };
  const click = () => page.document.emit("click", {
    target: { closest: (selector) => selector === "[data-copy-text]" ? button : null },
  });
  page.start();
  click();
  await new Promise(setImmediate);
  assert.equal(await writes[0].formats["text/plain"].text(), expected);
  assert.equal(await writes[0].formats["text/html"].text(), html.replaceAll("\n", "<br>"));
  assert.equal(status.textContent, "Copied");

  clipboard.write = async () => { throw new Error("rich clipboard unavailable"); };
  click();
  await new Promise(setImmediate);
  assert.equal(writes[1], expected);
  assert.equal(status.textContent, "Copied");
});

test("opens topic panels on a new app run even when the browser tab has saved folds", () => {
  const storage = savedState({ "previous-cycles": false, "release-images": false });
  const sections = ["previous-cycles", "release-images"].map((id) => makeDetails({ id, open: true }));
  const page = makePage({ storage, sections, session: "restarted:1" });
  page.start();
  assert.ok(sections.every(({ open }) => open));
});

test("starts a fresh tag choice collapsed even when revisiting the same selected tag", () => {
  const foldKey = "tag-switch:fact:acme/fact@1.0";
  const chooser = makeDetails({ foldKey, open: false });
  chooser.dataset.transient = "";
  const page = makePage({ storage: savedState({ [foldKey]: true }), sections: [chooser] });
  page.start();
  assert.equal(chooser.open, false);
});

test("restores exact open and closed choices across changed markup defaults", () => {
  const storage = savedState({ configuration: false, "repo:one": true });
  const first = makePage({
    storage,
    sections: [makeDetails({ id: "configuration", open: true }), makeDetails({ foldKey: "repo:one", open: false })],
  });
  first.start();
  assert.equal(first.document.querySelectorAll("details")[0].open, false);
  assert.equal(first.document.querySelectorAll("details")[1].open, true);

  const next = makePage({
    storage,
    session: "session:2",
    sections: [makeDetails({ foldKey: "repo:one", open: true }), makeDetails({ id: "configuration", open: true })],
  });
  next.start();
  assert.equal(next.document.querySelectorAll("details")[0].open, true);
  assert.equal(next.document.querySelectorAll("details")[1].open, false);
});

test("uses stable nested identities and leaves new panels at their markup defaults", () => {
  const storage = savedState({ "repo:alpha/pr:17": false, "repo:beta/tag:v2": true });
  const page = makePage({
    storage,
    sections: [
      makeDetails({ foldKey: "repo:beta/tag:v2", open: false }),
      makeDetails({ foldKey: "repo:gamma/pr:21", open: true }),
      makeDetails({ foldKey: "repo:alpha/pr:17", open: true }),
    ],
  });
  page.start();
  const sections = page.document.querySelectorAll("details");
  assert.deepEqual(sections.map(({ open }) => open), [true, true, false]);
  assert.deepEqual(page.stored(), { "repo:alpha/pr:17": false, "repo:beta/tag:v2": true });
});

test("captures section changes without reloading the page", () => {
  const section = makeDetails({ id: "component-images", open: true });
  const page = makePage({ storage: savedState({ "component-images": false }), sections: [section] });
  page.start();
  section.open = true;
  section.emit("toggle");
  assert.deepEqual(page.stored(), { "component-images": true });
  assert.equal(page.reloads(), 0);
  assert.equal(page.intervals.length, 0);
});

test("saves section state on form submission and pagehide", () => {
  const section = makeDetails({ id: "repo-panel", open: false });
  const page = makePage({ sections: [section] });
  page.start();
  section.open = true;
  page.document.emit("submit", { target: { matches: () => false } });
  assert.deepEqual(page.stored(), { "repo-panel": true });
  section.open = false;
  page.window.emit("pagehide");
  assert.deepEqual(page.stored(), { "repo-panel": false });
});

test("explicit navigation opens and stores a section; same-hash reload preserves later manual close", () => {
  const target = makeDetails({ id: "repo-target", open: false });
  const page = makePage({ sections: [target], storage: savedState({ "repo-target": false }) });
  page.links.push(emitter({ hash: "#repo-target" }));
  page.start();
  page.document.emit("click", { target: { closest: (selector) => selector === "[data-open-section]" ? page.links[0] : null }, preventDefault() {} });
  assert.equal(target.open, true);
  assert.deepEqual(page.stored(), { "repo-target": true });

  target.open = false;
  target.emit("toggle");
  page.window.location.hash = "#repo-target";
  page.window.emit("hashchange");
  assert.equal(target.open, true);
  assert.deepEqual(page.stored(), { "repo-target": true });

  target.open = false;
  target.emit("toggle");
  assert.deepEqual(page.stored(), { "repo-target": false });
  const reloaded = makePage({ storage: savedState({ "repo-target": false }), sections: [makeDetails({ id: "repo-target", open: true })], hash: "#repo-target" });
  reloaded.start();
  assert.equal(reloaded.document.querySelectorAll("details")[0].open, false);
});

test("section changes tolerate unavailable session storage", () => {
  const page = makePage({ sections: [makeDetails({ id: "repo-panel", open: true })], storageFails: true });
  page.start();
  page.document.emit("toggle");
  assert.equal(page.reloads(), 0);
});

function makeActivityLog() {
  let text = "entry\n".repeat(40);
  let top = 0;
  return emitter({
    hidden: false,
    get clientHeight() { return this.hidden ? 0 : 100; },
    get scrollHeight() { return this.hidden ? 0 : text.split("\n").length * 20; },
    get scrollTop() { return this.hidden ? 0 : top; },
    set scrollTop(value) { top = Math.max(0, Math.min(value, this.scrollHeight - this.clientHeight)); },
    get textContent() { return text; },
    set textContent(value) {
      text = value;
      top = 0;
    },
  });
}

function activityResponse(text) {
  return { ok: true, text: async () => text };
}

test("keeps a reader's scroll position on activity updates and page reloads", async () => {
  const storage = new Map();
  const activityLog = makeActivityLog();
  let text = activityLog.textContent;
  const fetchActivity = async () => activityResponse(text);
  const page = makePage({ storage, activityLog, fetchActivity });
  page.start();
  await new Promise(setImmediate);

  activityLog.scrollTop = 300;
  activityLog.emit("scroll");
  text += "new entry\n";
  await page.timeouts.shift()();
  assert.equal(activityLog.textContent, text);
  assert.equal(activityLog.scrollTop, 300);

  activityLog.scrollTop = 200;
  page.window.emit("pagehide");
  const reloadedLog = makeActivityLog();
  const reloaded = makePage({ storage, activityLog: reloadedLog, fetchActivity });
  reloaded.start();
  await new Promise(setImmediate);
  assert.equal(reloadedLog.scrollTop, 200);
});

test("jumps to the latest activity and resumes following", async () => {
  const storage = new Map();
  const activityLog = makeActivityLog();
  const jumpToLatest = emitter({ hidden: true });
  let logFocused = false;
  activityLog.focus = () => { logFocused = true; };
  let text = activityLog.textContent;
  const fetchActivity = async () => activityResponse(text);
  const page = makePage({ storage, activityLog, fetchActivity, jumpToLatest });
  page.start();
  await new Promise(setImmediate);
  assert.equal(activityLog.scrollTop, activityLog.scrollHeight - activityLog.clientHeight);
  assert.equal(jumpToLatest.hidden, true);

  activityLog.scrollTop -= 10;
  activityLog.emit("scroll");
  assert.equal(jumpToLatest.hidden, false);
  const pausedTop = activityLog.scrollTop;
  text += "new entry\n";
  await page.timeouts.shift()();
  assert.equal(activityLog.scrollTop, pausedTop);

  jumpToLatest.emit("click");
  assert.equal(jumpToLatest.hidden, true);
  assert.equal(logFocused, true);
  text += "another entry\n";
  await page.timeouts.shift()();
  assert.equal(activityLog.scrollTop, activityLog.scrollHeight - activityLog.clientHeight);

  page.window.emit("pagehide");
  const reloadedLog = makeActivityLog();
  const reloaded = makePage({ storage, activityLog: reloadedLog, fetchActivity });
  reloaded.start();
  await new Promise(setImmediate);
  assert.equal(reloadedLog.scrollTop, reloadedLog.scrollHeight - reloadedLog.clientHeight);
});

test("honors scrolling while an activity request is in flight", async () => {
  const activityLog = makeActivityLog();
  let respond;
  const page = makePage({ activityLog, fetchActivity: () => new Promise((resolve) => { respond = resolve; }) });
  page.start();
  activityLog.scrollTop = 200;
  activityLog.emit("scroll");
  respond(activityResponse(activityLog.textContent + "new entry\n"));
  await new Promise(setImmediate);
  assert.equal(activityLog.scrollTop, 200);
});

test("activity updates preserve scrolling when session storage is unavailable", async () => {
  const activityLog = makeActivityLog();
  let text = activityLog.textContent;
  const page = makePage({ activityLog, storageFails: true, fetchActivity: async () => activityResponse(text) });
  page.start();
  await new Promise(setImmediate);
  activityLog.scrollTop = 200;
  activityLog.emit("scroll");
  text += "new entry\n";
  await page.timeouts.shift()();
  assert.equal(activityLog.scrollTop, 200);
});

function matches(node, selector) {
  if (selector === "details" || selector === "button" || selector === "select") return node.tagName.toLowerCase() === selector;
  if (selector.startsWith("#")) return node.id === selector.slice(1);
  if (selector === "[hidden]") return node.hidden;
  if (selector === "button:not(:disabled)") return node.tagName === "BUTTON" && !node.disabled;
  if (selector === 'input[name="queue_id"]') return node.tagName === "INPUT" && node.name === "queue_id";
  if (selector === 'input[type="hidden"]') return node.tagName === "INPUT" && node.type === "hidden";
  if (selector === "form[data-check-review] select[name=review]") {
    return node.tagName === "SELECT" && node.name === "review" && node.parentNode?.hasAttribute("data-check-review");
  }
  if (/^\[[^\]]+\]$/.test(selector)) return node.hasAttribute(selector.slice(1, -1));
  return false;
}

function domNode(tag, attrs = {}, children = []) {
  const attributes = new Map(Object.entries(attrs));
  const node = {
    nodeType: 1, nodeName: tag, tagName: tag, childNodes: [], parentNode: null,
    dataset: Object.fromEntries(Object.entries(attrs).filter(([key]) => key.startsWith("data-")).map(([key, value]) => [key.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase()), value])),
    id: attrs.id || "", type: attrs.type || "text", name: attrs.name || "", value: attrs.value || "",
    checked: "checked" in attrs, disabled: "disabled" in attrs, open: "open" in attrs, hidden: "hidden" in attrs, isConnected: true,
    focus() { this.focused = true; },
    matches(selector) { return matches(this, selector); },
    closest(selector) { for (let current = this; current; current = current.parentNode) if (matches(current, selector)) return current; return null; },
    get attributes() { return Array.from(attributes, ([name, value]) => ({ name, value })); },
    get firstChild() { return this.childNodes[0] || null; },
    get nextSibling() { return this.parentNode?.childNodes[this.parentNode.childNodes.indexOf(this) + 1] || null; },
    hasAttribute(name) { return attributes.has(name); },
    getAttribute(name) { return attributes.get(name) ?? null; },
    setAttribute(name, value) { attributes.set(name, value); },
    removeAttribute(name) { attributes.delete(name); },
    insertBefore(child, before) {
      child.remove();
      const index = before ? this.childNodes.indexOf(before) : this.childNodes.length;
      this.childNodes.splice(index, 0, child);
      child.parentNode = this;
    },
    remove() {
      if (this.parentNode) this.parentNode.childNodes.splice(this.parentNode.childNodes.indexOf(this), 1);
      this.parentNode = null;
    },
    querySelectorAll(selector) {
      return this.childNodes.flatMap((child) => [...(matches(child, selector) ? [child] : []), ...child.querySelectorAll(selector)]);
    },
    querySelector(selector) { return this.querySelectorAll(selector)[0] || null; },
    cloneNode() { return domNode(tag, Object.fromEntries(attributes), this.childNodes.map((child) => child.cloneNode(true))); },
    classList: { add() {}, remove() {} },
  };
  for (const child of children) node.insertBefore(child, null);
  return node;
}

function livePage({ loading = "false", session = "session:1", activeTab = "component-prs", children = [] } = {}) {
  const status = domNode("P", { id: "dashboard-refresh-status", "data-live-preserve": "" });
  const dashboard = domNode("MAIN", { id: "live-dashboard" }, [status, ...children]);
  const header = domNode("HEADER");
  return {
    status, dashboard, header, body: { dataset: { loading, session, activeTab } },
    getElementById(id) { return id === "live-dashboard" ? dashboard : null; },
    querySelector(selector) { return selector === "header" ? header : null; },
  };
}

function dashboardPage(initial, options = {}) {
  let next = initial;
  const page = makePage({
    livePage: initial,
    fetchDashboard: async () => activityResponse("dashboard"),
    parseDashboard: () => next,
    ...options,
  });
  return Object.assign(page, { updateTo(value) { next = value; } });
}

test("updates keyed rows in place, preserves drafts and focus, and applies saved choices to new details", async () => {
  const original = domNode("ARTICLE", { "data-live-key": "pr:17", class: "pending" });
  const draft = domNode("INPUT", { name: "version", value: "unsaved" });
  const config = domNode("SECTION", { id: "configuration-panel", "data-live-preserve": "" }, [draft]);
  const details = domNode("DETAILS", { id: "pr-selection" }, [original]);
  const initial = livePage({ loading: "true", children: [config, details] });
  const page = dashboardPage(initial, { storage: savedState({ "new-evidence": true }), storageFails: false });
  page.start();
  await new Promise(setImmediate);
  page.document.activeElement = draft;
  details.open = true;
  page.document.emit("toggle", { target: details });
  page.updateTo(livePage({ children: [
    domNode("SECTION", { id: "configuration-panel", "data-live-preserve": "" }),
    domNode("DETAILS", { id: "pr-selection" }, [
      domNode("ARTICLE", { "data-live-key": "pr:18" }),
      domNode("ARTICLE", { "data-live-key": "pr:17", class: "passed" }),
      domNode("DETAILS", { id: "new-evidence" }),
    ]),
  ] }));
  await page.timeouts.shift()();
  assert.equal(details.childNodes[1], original);
  assert.equal(original.getAttribute("class"), "passed");
  assert.equal(details.open, true);
  assert.equal(details.childNodes[2].open, true);
  assert.equal(config.firstChild, draft);
  assert.equal(draft.value, "unsaved");
  assert.equal(page.document.activeElement, draft);
  assert.equal(page.reloads(), 0);
  assert.equal(page.timeouts[0].delay, 60_000);
});

test("saves final check decisions on selection and resets a replacement run", async () => {
  const row = (id, value) => domNode("TR", { "data-live-key": `check:${id}` }, [
    domNode("FORM", { "data-check-review": "" }, [
      domNode("INPUT", { type: "hidden", name: "id", value: String(id) }),
      domNode("SELECT", { name: "review", value, "data-saved-review": value }),
      domNode("SMALL", { "data-check-review-feedback": "" }),
    ]),
  ]);
  const initialRow = row(11, "to-do");
  const form = initialRow.firstChild;
  const select = form.querySelector("select");
  const feedback = form.querySelector("[data-check-review-feedback]");
  const requests = [];
  let finishSave;
  const page = dashboardPage(livePage({ children: [initialRow] }), {
    fetchQueue: (url, options) => {
      requests.push({ url, options });
      return new Promise((resolve) => { finishSave = resolve; });
    },
  });
  form.action = "/action?release=profile";
  form.elements = { namedItem: () => select };
  select.form = form;
  form.requestSubmit = () => page.document.emit("submit", { target: form, preventDefault() {} });
  const choose = (value) => {
    select.value = value;
    page.document.emit("change", { target: select });
  };
  page.start();
  await new Promise(setImmediate);
  choose("infrastructure");
  assert.equal(select.disabled, true);
  assert.equal(requests[0].url, form.action);
  assert.equal(requests[0].options.body.get("id"), "11");
  assert.equal(requests[0].options.body.get("review"), "infrastructure");
  finishSave({ ok: true });
  await new Promise(setImmediate);
  assert.equal(select.disabled, false);
  assert.equal(feedback.textContent, "Saved");

  choose("flake");
  finishSave({ ok: false });
  await new Promise(setImmediate);
  assert.equal(select.value, "infrastructure");
  assert.match(feedback.textContent, /Could not save/);

  page.updateTo(livePage({ children: [row(12, "to-do")] }));
  await page.timeouts.shift()();
  const dashboard = page.document.getElementById("live-dashboard");
  assert.equal(dashboard.querySelector("select").value, "to-do");
  assert.notEqual(dashboard.querySelector("select"), select);
});

test("updates final check sync age as time passes and after a new observation", async () => {
  const lastSync = Date.parse("2026-12-03T11:00:00Z");
  let now = lastSync + 1000;
  const pageAt = (at) => livePage({ activeTab: "acs-release", children: [
    domNode("TIME", { id: "final-check-sync-age", datetime: new Date(at).toISOString() }),
  ] });
  const page = dashboardPage(pageAt(lastSync), { now: () => now });
  page.start();
  await new Promise(setImmediate);
  const time = page.document.getElementById("final-check-sync-age");
  assert.equal(time.textContent, "1 second ago");

  now = lastSync + 60_000;
  page.intervals[0]();
  assert.equal(time.textContent, "1 minute ago");
  now = lastSync + 7_200_000;
  page.intervals[0]();
  assert.equal(time.textContent, "2 hours ago");

  page.updateTo(pageAt(now - 1000));
  await page.timeouts.shift()();
  assert.equal(time.textContent, "1 second ago");
});

test("keeps the queue search and row identities across a live refresh", async () => {
  const row = (id, job) => domNode("TR", { "data-live-key": `retest:${id}`, "data-retest-row": `${id} ${job}` });
  const queue = (reverse = false) => {
    const search = emitter(domNode("INPUT", { id: "retest-search", type: "search" }));
    const integration = row(7, "integration");
    const upgrade = row(8, "Upgrade");
    return livePage({ activeTab: "retest-queue", children: [
      domNode("DIV", { id: "retest-filter" }, [search]),
      domNode("P", { id: "retest-no-matches", hidden: "" }),
      domNode("SECTION", { "data-retest-bucket": "", "data-live-key": "bucket" }, [
        domNode("TABLE", {}, [
          domNode("TBODY", { "data-retest-group": "PR #42 backport", "data-live-key": "target" },
            reverse ? [upgrade, integration] : [integration, upgrade]),
          domNode("TBODY", { "data-retest-empty": "", hidden: "" }),
        ]),
      ]),
      domNode("SECTION", { "data-retest-bucket": "", "data-live-key": "empty-bucket" }, [
        domNode("TABLE", {}, [domNode("TBODY", { "data-retest-empty": "" })]),
      ]),
    ] });
  };
  const storage = new Map([["release-assistant:retest-search:session:1", "uPgRaDe"]]);
  const initial = queue();
  const page = dashboardPage(initial, { storage });
  page.start();
  await new Promise(setImmediate);
  const search = page.document.getElementById("retest-search");
  const [integration, upgrade] = page.document.querySelectorAll("[data-retest-row]");
  assert.equal(search.value, "uPgRaDe");
  assert.equal(integration.hidden, true);
  assert.equal(upgrade.hidden, false);
  assert.equal(page.document.querySelectorAll("[data-retest-bucket]")[1].hidden, true);
  assert.equal(page.timeouts[0].delay, 5_000);

  page.updateTo(queue(true));
  await page.timeouts.shift()();
  assert.deepEqual(page.document.querySelectorAll("[data-retest-row]"), [upgrade, integration]);
  assert.equal(search.value, "uPgRaDe");
  assert.equal(integration.hidden, true);
  assert.equal(upgrade.hidden, false);

  search.value = "#42";
  search.emit("input");
  assert.equal(integration.hidden, false);
  assert.equal(upgrade.hidden, false);

  search.value = "missing";
  search.emit("input");
  assert.equal(page.document.getElementById("retest-no-matches").hidden, false);
  assert.equal(page.document.querySelectorAll("[data-retest-bucket]")[0].hidden, true);
  assert.equal(storage.get("release-assistant:retest-search:session:1"), "missing");

  search.value = "";
  search.emit("input");
  const [queued, empty] = page.document.querySelectorAll("[data-retest-bucket]");
  assert.equal(queued.querySelector("[data-retest-empty]").hidden, true);
  assert.equal(empty.hidden, false);
  assert.equal(empty.querySelector("[data-retest-empty]").hidden, false);
  assert.equal(page.document.getElementById("retest-no-matches").hidden, true);
});

function retestRow(id, title, disabled = false) {
  return domNode("TR", {
    "data-live-key": `retest:${id}`, "data-retest-row": `${id} ${title}`,
  }, [
    domNode("SMALL", { "data-retest-sending": "", hidden: "" }),
    domNode("SMALL", { "data-retest-result": "", "data-live-preserve": "" }),
    domNode("FORM", { action: "/action", "data-retest-send": "" }, [
      domNode("INPUT", { type: "hidden", name: "queue_id", value: id }),
      domNode("BUTTON", disabled ? { disabled: "", "data-retest-unavailable": "" } : {}),
    ]),
  ]);
}

test("shows pinning search progress until the result is ready and allows a retry after failure", async () => {
  const message = "Searching open PRs for version-file changes…";
  const progress = domNode("DIV", { id: "pinning-search-progress", "data-pending-text": message });
  const button = domNode("BUTTON", { type: "submit" });
  const action = domNode("INPUT", { type: "hidden", name: "kind", value: "find-pinning-pr" });
  const form = domNode("FORM", { "data-pinning-search": "", action: "/action?release=profile" }, [action, button]);
  const requests = [];
  let respond;
  const page = dashboardPage(livePage({ activeTab: "create-pinning-pr", children: [form, progress] }), {
    fetchQueue(url, request) {
      requests.push([url, request.method, request.body.toString(), request.redirect]);
      return new Promise((resolve) => { respond = resolve; });
    },
  });
  page.start();

  const submit = () => {
    let prevented = false;
    page.document.emit("submit", { target: form, preventDefault() { prevented = true; } });
    return prevented;
  };
  assert.equal(submit(), true);
  assert.equal(button.disabled, true);
  assert.equal(progress.textContent, message);
  assert.equal(submit(), true);
  assert.deepEqual(requests, [["/action?release=profile", "POST", "kind=find-pinning-pr", "manual"]]);
  assert.equal(page.reloads(), 0);

  respond({ type: "basic" });
  await new Promise(setImmediate);
  assert.equal(button.disabled, false);
  assert.match(progress.textContent, /Could not complete the pinning PR search/);
  assert.equal(submit(), true);
  assert.equal(requests.length, 2);
  respond({ type: "opaqueredirect" });
  await new Promise(setImmediate);
  assert.equal(page.reloads(), 1);
});

test("Send all in one comment submits every retry ID after refresh and locks Send for that PR", async () => {
  const ids = ["3", "4", "5"];
  const queue = ({ showBatch = true, included = ids, extra = [] } = {}) => livePage({ activeTab: "retest-queue", children: [
    domNode("DIV", { id: "retest-filter", hidden: "" }, [
      emitter(domNode("INPUT", { id: "retest-search", type: "search" })),
      domNode("BUTTON", { id: "retest-send-all", hidden: "" }),
    ]),
    domNode("SECTION", { "data-retest-bucket": "" }, [
      domNode("TBODY", { id: "batch-pr", "data-retest-group": "stackrox/stackrox PR #42", "data-live-key": "target:stackrox/stackrox#42" }, [
        domNode("TR", { "data-retest-header": "", "data-live-key": "retest-header:stackrox/stackrox#42" }, [
          ...(showBatch ? [domNode("FORM", { action: "/action?release=profile", "data-retest-send-batch": "" }, [
            domNode("INPUT", { type: "hidden", name: "kind", value: "queue-send-batch" }),
            ...ids.map((id) => domNode("INPUT", {
              type: "hidden", name: "queue_id", value: id, "data-live-key": `batch-queue-id:${id}`,
            })),
            domNode("BUTTON", { type: "submit" }, [
              domNode("SPAN", { "data-retest-batch-label": "" }),
              domNode("SPAN", { "data-retest-batch-sending": "", hidden: "" }),
            ]),
          ])] : []),
          domNode("SMALL", { "data-retest-batch-result": "", "data-live-preserve": "" }),
        ]),
        ...included.map((id) => retestRow(id, "included")),
        retestRow("6", "standalone"), retestRow("7", "blocked", true), ...extra,
      ]),
      domNode("TBODY", { "data-retest-group": "stackrox/fact PR #42", "data-live-key": "target:stackrox/fact#42" }, [
        retestRow("8", "another PR"),
      ]),
    ]),
  ] });
  const requests = [];
  const page = dashboardPage(queue(), {
    fetchQueue: (url, { body }) => new Promise((resolve) => {
      requests.push({ url, kind: body.get("kind"), ids: body.getAll("queue_id"), resolve });
    }),
  });
  page.updateTo(queue());
  page.start();
  await new Promise(setImmediate);

  const [form] = page.document.querySelectorAll("[data-retest-send-batch]");
  const row = (id) => page.document.querySelectorAll("[data-retest-row]").find((row) => row.dataset.liveKey === `retest:${id}`);
  const submit = (target) => {
    let prevented = false;
    page.document.emit("submit", { target, preventDefault() { prevented = true; } });
    assert.equal(prevented, true);
  };
  const button = form.querySelector("button");
  const sending = form.querySelector("[data-retest-batch-sending]");
  const batchResult = page.document.getElementById("batch-pr").querySelector("[data-retest-batch-result]");
  submit(form);
  assert.deepEqual(requests.map(({ url, kind, ids }) => ({ url, kind, ids })), [
    { url: "/action?release=profile", kind: "queue-send-batch", ids },
  ]);
  assert.equal(button.disabled, true);
  assert.equal(sending.hidden, false);
  for (const id of ids) {
    assert.equal(row(id).querySelector("button").disabled, true);
    assert.equal(row(id).querySelector("[data-retest-sending]").hidden, false);
  }
  assert.equal(row("6").querySelector("button").disabled, true);
  assert.equal(row("6").querySelector("[data-retest-sending]").hidden, true);
  assert.equal(row("8").querySelector("button").disabled, false);
  submit(form);
  submit(row("6").querySelector("[data-retest-send]"));
  assert.equal(requests.length, 1);
  page.document.emit("click", { target: page.document.getElementById("retest-send-all") });
  assert.deepEqual(requests[1].ids, ["8"]);

  page.updateTo(queue({ showBatch: false, extra: [retestRow("9", "new job")] }));
  await page.timeouts.shift()();
  assert.equal(form, page.document.querySelectorAll("[data-retest-send-batch]")[0]);
  assert.equal(button.disabled, true);
  assert.equal(sending.hidden, false);
  assert.equal(row("9").querySelector("button").disabled, true);

  page.updateTo(queue());
  requests[0].resolve({ ok: true, json: async () => ({ "3": "PR no longer eligible", "4": "PR no longer eligible", "5": "PR no longer eligible" }) });
  await new Promise(setImmediate);
  assert.equal(batchResult.textContent, "PR no longer eligible");
  assert.equal(button.disabled, false);
  assert.equal(sending.hidden, true);
  assert.equal(row("3").querySelector("[data-retest-sending]").hidden, true);
  assert.equal(row("6").querySelector("button").disabled, false);
  assert.equal(row("7").querySelector("button").disabled, true);
  assert.equal(row("8").querySelector("button").disabled, true);

  submit(form);
  page.updateTo(queue({ showBatch: false, included: [] }));
  requests[2].resolve({ ok: true, json: async () => ({ "3": "", "4": "", "5": "" }) });
  await new Promise(setImmediate);
  assert.ok(ids.every((id) => !row(id)));
  assert.equal(row("6").querySelector("button").disabled, false);
  requests[1].resolve({ ok: false });
  await new Promise(setImmediate);
});

test("Send all captures visible eligible rows and leaves independent sends running", async () => {
  const search = emitter(domNode("INPUT", { id: "retest-search", type: "search" }));
  const button = domNode("BUTTON", { id: "retest-send-all", hidden: "" });
  const rows = [
    retestRow("1", "included"), retestRow("2", "included"), retestRow("3", "included"),
    retestRow("4", "filtered"), retestRow("5", "included", true),
  ];
  const group = domNode("SECTION", { "data-retest-group": "PR #42" }, rows);
  const initial = livePage({ activeTab: "retest-queue", children: [
    domNode("DIV", { id: "retest-filter" }, [search, button]),
    domNode("SECTION", { "data-retest-bucket": "" }, [group]),
  ] });
  const requests = [];
  const page = dashboardPage(initial, {
    fetchQueue: (_url, { body }) => new Promise((resolve) => {
      requests.push({ ids: body.getAll("queue_id"), resolve });
    }),
  });
  page.start();
  await new Promise(setImmediate);
  search.value = "included";
  search.emit("input");
  const send = (item) => {
    let prevented = false;
    page.document.emit("submit", {
      target: item.querySelector("[data-retest-send]"),
      preventDefault() { prevented = true; },
    });
    assert.equal(prevented, true);
  };
  send(rows[0]);
  page.document.emit("click", { target: button });
  send(rows[1]);
  assert.deepEqual(requests.map(({ ids }) => ids), [["1"], ["2", "3"]]);
  assert.equal(button.disabled, true);
  assert.equal(rows[0].querySelector("[data-retest-sending]").hidden, false);

  search.value = "";
  search.emit("input");
  assert.equal(button.disabled, false);
  assert.deepEqual(requests.map(({ ids }) => ids), [["1"], ["2", "3"]]);
  requests[1].resolve({ ok: true, json: async () => ({ "2": "", "3": "PR no longer eligible" }) });
  await new Promise(setImmediate);
  assert.equal(rows[1].parentNode, null);
  assert.equal(rows[2].querySelector("[data-retest-result]").textContent, "PR no longer eligible");
  assert.equal(rows[0].querySelector("button").disabled, true);
  requests[0].resolve({ ok: true, json: async () => ({ "1": "" }) });
  await new Promise(setImmediate);
  assert.equal(rows[0].parentNode, null);
});

test("refreshes the dashboard promptly while Konflux health is unverified", async () => {
  const initial = livePage();
  initial.body.dataset.konfluxHealth = "pending";
  const page = dashboardPage(initial);
  page.start();
  await new Promise(setImmediate);
  assert.equal(page.timeouts[0].delay, 1_000);

  const reached = livePage();
  reached.body.dataset.konfluxHealth = "unverified";
  page.updateTo(reached);
  await page.timeouts.shift()();
  assert.equal(page.timeouts[0].delay, 30_000);

  const healthy = livePage();
  healthy.body.dataset.konfluxHealth = "healthy";
  page.updateTo(healthy);
  await page.timeouts.shift()();
  assert.equal(page.timeouts[0].delay, 60_000);
});

test("refreshes component releases on open and follows an in-progress lookup", async () => {
  const initial = workflowPage();
  const page = dashboardPage(initial);
  page.start();
  await new Promise(setImmediate);
  assert.equal(page.timeouts[0].delay, 60_000);

  const loading = workflowPage("component-releases");
  loading.body.dataset.loading = "true";
  page.updateTo(loading);
  page.document.emit("click", { target: initial.tabs[1], preventDefault() {} });
  await new Promise(setImmediate);
  assert.equal(page.timeouts.at(-1).delay, 1_000);

  page.updateTo(workflowPage("component-releases"));
  await page.timeouts.pop()();
  assert.equal(page.timeouts.at(-1).delay, 5_000);
});

test("serializes requests, pauses while hidden, and discards a response after form submission", async () => {
  let respond;
  let requests = 0;
  const initial = livePage({ loading: "true" });
  const page = dashboardPage(initial, { fetchDashboard: () => { requests++; return new Promise((resolve) => { respond = resolve; }); } });
  page.start();
  page.document.emit("visibilitychange");
  assert.equal(requests, 1);
  page.document.hidden = true;
  respond(activityResponse("dashboard"));
  await new Promise(setImmediate);
  assert.equal(initial.status.textContent, undefined);
  assert.equal(page.timeouts[0].delay, 1_000);
  await page.timeouts.shift()();
  assert.equal(requests, 1);
  page.document.hidden = false;
  page.document.emit("visibilitychange");
  assert.equal(requests, 2);
  page.document.emit("submit", { target: { matches: () => false } });
  respond(activityResponse("dashboard"));
  await new Promise(setImmediate);
  assert.equal(initial.status.textContent, undefined);
  assert.equal(page.reloads(), 0);
});

test("retains the last results on failure, recovers, and rejects a different server session", async () => {
  const row = domNode("ARTICLE", { id: "result", class: "last-success" });
  const initial = livePage({ children: [row] });
  let fail = true;
  const page = dashboardPage(initial, { storageFails: true, fetchDashboard: async () => {
    if (fail) throw new Error("network unavailable");
    return activityResponse("dashboard");
  } });
  page.start();
  await new Promise(setImmediate);
  assert.match(initial.status.textContent, /Cannot refresh release data/);
  assert.equal(initial.dashboard.childNodes[1], row);
  fail = false;
  await page.timeouts.shift()();
  assert.match(initial.status.textContent, /Last updated/);
  page.updateTo(livePage({ session: "another-server:1" }));
  await page.timeouts.shift()();
  assert.match(initial.status.textContent, /Release configuration changed/);
  assert.equal(initial.dashboard.childNodes[1], row);
});

function workflowPage(activeTab = "component-prs", vulnerabilities = false) {
  const names = ["component-prs", "component-releases", "acs-prs", "acs-rcs"];
  if (vulnerabilities) names.push("rc-vulnerabilities");
  const tabs = names.map((name) => domNode("A", { id: `tab-${name}`, "data-workflow-tab": name, "aria-selected": name === activeTab ? "true" : "false", tabindex: name === activeTab ? "0" : "-1" }));
  const panels = names.map((name) => domNode("SECTION", { id: `panel-${name}`, "data-workflow-panel": name, ...(name === activeTab ? {} : { hidden: "" }) }, [domNode("DETAILS", { id: `${name}-details` })]));
  return Object.assign(livePage({ activeTab, children: [...tabs, ...panels] }), { tabs, panels });
}

test("keeps independently selected tabs across live updates and form navigation", async () => {
  const initial = workflowPage();
  const page = dashboardPage(initial);
  page.start();
  await new Promise(setImmediate);
  let prevented = false;
  page.document.emit("click", { target: initial.tabs[2], preventDefault() { prevented = true; } });
  assert.equal(prevented, true);
  assert.equal(page.window.location.search, "?tab=acs-prs");
  assert.equal(initial.tabs[2].getAttribute("aria-selected"), "true");
  assert.deepEqual(initial.panels.map((panel) => panel.hidden), [true, true, false, true]);
  const refreshed = workflowPage();
  const statusLabel = "3. ACS PRs · Action needed · Decide whether to include 1 PR.";
  refreshed.tabs[2].setAttribute("aria-label", statusLabel);
  refreshed.tabs[2].insertBefore(domNode("SPAN", { class: "tab-status action-needed", "aria-hidden": "true" }), null);
  page.updateTo(refreshed);
  await page.timeouts.shift()();
  assert.equal(initial.tabs[2].getAttribute("aria-selected"), "true");
  assert.equal(initial.tabs[2].getAttribute("tabindex"), "0");
  assert.equal(initial.tabs[2].getAttribute("aria-label"), statusLabel);
  assert.equal(initial.tabs[2].firstChild.getAttribute("class"), "tab-status action-needed");
  assert.deepEqual(initial.panels.map((panel) => panel.hidden), [true, true, false, true]);
  page.document.emit("submit", { target: { matches: () => false } });
  assert.equal(page.window.location.search, "?tab=acs-prs");
});

test("opens vulnerability review independently and returns to ACS RCs when the review disappears", async () => {
  const initial = workflowPage("acs-rcs", true);
  const page = dashboardPage(initial);
  page.start();
  await new Promise(setImmediate);
  page.document.emit("click", { target: initial.tabs[4], preventDefault() {} });
  assert.equal(page.window.location.search, "?tab=rc-vulnerabilities");
  assert.deepEqual(initial.panels.map((panel) => panel.hidden), [true, true, true, true, false]);
  page.document.emit("click", { target: initial.tabs[3], preventDefault() {} });
  assert.equal(page.window.location.search, "?tab=acs-rcs");
  assert.deepEqual(initial.panels.map((panel) => panel.hidden), [true, true, true, false, true]);
  page.document.emit("click", { target: initial.tabs[4], preventDefault() {} });
  page.updateTo(workflowPage("acs-rcs"));
  await page.timeouts.shift()();
  assert.equal(page.window.location.search, "?tab=acs-rcs");
  assert.equal(initial.panels[3].hidden, false);
  assert.equal(page.document.getElementById("panel-rc-vulnerabilities"), null);
});

test("tab keyboard navigation wraps, supports Home and End, and browser history restores selection", () => {
  const initial = workflowPage();
  const page = dashboardPage(initial);
  page.start();
  const key = (index, value) => page.document.emit("keydown", { target: initial.tabs[index], key: value, preventDefault() {} });
  key(0, "ArrowLeft");
  assert.equal(initial.tabs[3].getAttribute("aria-selected"), "true");
  assert.equal(initial.tabs[3].focused, true);
  key(3, "Home");
  assert.equal(initial.tabs[0].getAttribute("aria-selected"), "true");
  key(0, "End");
  assert.equal(initial.tabs[3].getAttribute("aria-selected"), "true");
  page.window.location.search = "?tab=component-releases";
  page.window.emit("popstate");
  assert.equal(initial.tabs[1].getAttribute("aria-selected"), "true");
});

test("a deep section link reveals its activity and retains section choices", () => {
  const initial = workflowPage();
  const page = dashboardPage(initial, { storage: savedState({ "acs-prs-details": false }) });
  page.start();
  const details = initial.panels[2].childNodes[0];
  const link = { hash: "#acs-prs-details", closest(selector) { return selector === "[data-open-section]" ? this : null; } };
  page.document.emit("click", { target: link, preventDefault() {} });
  assert.equal(details.open, true);
  assert.equal(initial.panels[2].hidden, false);
  assert.equal(page.window.location.search, "?tab=acs-prs");
  assert.equal(page.window.location.hash, "#acs-prs-details");
  assert.equal(page.stored()["acs-prs-details"], true);
});


test("restores the selected release's last screen and refreshes that profile", () => {
  const active = workflowPage();
  active.body.dataset.profile = "profile-a";
  const storage = new Map([
    ["release-assistant:tab:session:profile-a", "acs-rcs"],
    ["release-assistant:tab:session:profile-b", "settings"],
  ]);
  const requests = [];
  const page = makePage({
    storage, search: "?release=profile-a", livePage: active,
    fetchDashboard: (url) => { requests.push(url); return new Promise(() => {}); },
  });
  page.start();
  assert.equal(page.document.body.dataset.activeTab, "acs-rcs");
  assert.equal(page.window.location.search, "?release=profile-a&tab=acs-rcs");
  assert.deepEqual(requests, ["/?release=profile-a&tab=acs-rcs"]);
});

test("Remove opens the matching release confirmation dialog", () => {
  const first = emitter({ id: "remove-first", dataset: {}, showModal() { assert.fail("opened the wrong release"); } });
  const second = emitter({ id: "remove-second", dataset: {}, showModal() { this.open = true; } });
  const remove = { getAttribute: (name) => name === "aria-controls" ? second.id : null };
  const page = makePage({ sections: [first, second] });
  page.start();
  page.document.emit("click", { target: { closest: (selector) => selector === "[data-confirm-remove]" ? remove : null } });
  assert.equal(second.open, true);
});
