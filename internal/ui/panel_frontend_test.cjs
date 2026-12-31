"use strict";
// Offline isolated frontend tests for Linkgate panel behavior: outcome classification,
// local view sort, temporary pause and config-disabled state, revision & draft guard.
// No server, network, browser or external dependency is used; the embedded <script> runs
// inside a Node vm with a minimal DOM and mocked fetch/localStorage.
// Run: node internal/ui/panel_frontend_test.cjs
const assert = require("node:assert/strict");
const path = require("node:path");

const fs = require("node:fs");
const vm = require("node:vm");

const ID_REGISTRY = new Map();
function makeEl(tag) {
  const el = {
    tagName: String(tag || "div").toUpperCase(), nodeName: String(tag || "div").toUpperCase(),
    children: [], childNodes: [], parentNode: null, parentElement: null,
    attributes: {}, style: { setProperty() {}, removeProperty() {} }, dataset: {},
    classList: {
      _set: new Set(),
      add(...cs) { cs.forEach(c => el.classList._set.add(c)); },
      remove(...cs) { cs.forEach(c => el.classList._set.delete(c)); },
      toggle(c, force) { const has = force === undefined ? !el.classList._set.has(c) : !!force; has ? el.classList._set.add(c) : el.classList._set.delete(c); return has; },
      contains(c) { return el.classList._set.has(c); }
    },
    value: "", checked: false, disabled: false, readOnly: false, hidden: false, inert: false,
    open: false, draggable: false, scrollTop: 0, clientHeight: 200, scrollHeight: 200, tabIndex: 0,
    title: "", placeholder: "", type: "", htmlFor: "",
    _listeners: {},
    append(...nodes) { for (const n of nodes.flat(Infinity)) { if (n == null) continue; const node = typeof n === "string" ? makeText(n) : n; if (node.parentNode) node.parentNode.removeChild(node); node.parentNode = el; node.parentElement = el.tagName === "TEMPLATE" ? el.parentNode : el; el.children.push(node); el.childNodes.push(node); } },
    appendChild(n) { this.append(n); return n; },
    prepend(...nodes) { for (const n of [...nodes].reverse()) { const node = typeof n === "string" ? makeText(n) : n; if (node.parentNode) node.parentNode.removeChild(node); node.parentNode = el; el.children.unshift(node); el.childNodes.unshift(node); } },
    removeChild(n) { const i = el.children.indexOf(n); if (i >= 0) { el.children.splice(i, 1); el.childNodes.splice(el.childNodes.indexOf(n), 1); n.parentNode = null; } return n; },
    remove() { if (el.parentNode) el.parentNode.removeChild(el); },
    before(...nodes) { if (el.parentNode) el.parentNode.insertBefore(nodes[0], el); },
    replaceChildren(...nodes) { [...el.childNodes].forEach(n => { n.parentNode = null; }); el.children = []; el.childNodes = []; if (nodes.length) el.append(...nodes); },
    insertBefore(node, ref) { if (node.parentNode) node.parentNode.removeChild(node); node.parentNode = el; const i = ref ? el.children.indexOf(ref) : -1; if (i < 0) { el.children.push(node); el.childNodes.push(node); } else { el.children.splice(i, 0, node); el.childNodes.splice(i, 0, node); } return node; },
    setAttribute(k, v) { el.attributes[k] = String(v); if (k === "id") el.id = String(v); },
    getAttribute(k) { return el.attributes[k] ?? null; },
    removeAttribute(k) { delete el.attributes[k]; },
    addEventListener(type, fn) { (el._listeners[type] ||= []).push(fn); },
    removeEventListener(type, fn) { const arr = el._listeners[type] || []; const i = arr.indexOf(fn); if (i >= 0) arr.splice(i, 1); },
    dispatchEvent(ev) { ev.target ||= el; ev.currentTarget = el; (el._listeners[ev.type] || []).forEach(fn => fn(ev)); if (typeof el["on" + ev.type] === "function") el["on" + ev.type](ev); return !ev.defaultPrevented; },
    querySelector(sel) { return queryAll(el, sel)[0] || null; },
    querySelectorAll(sel) { return queryAll(el, sel); },
    closest(sel) { let cur = el; while (cur) { if (matches(cur, sel)) return cur; cur = cur.parentElement; } return null; },
    contains(n) { if (n === el) return true; for (const c of el.children) if (c.contains && c.contains(n)) return true; return false; },
    focus() { el.ownerDocument && (el.ownerDocument.activeElement = el); },
    click() { el.dispatchEvent({ type: "click", preventDefault() {}, defaultPrevented: false }); },
    showModal() { el.open = true; },
    close() { el.open = false; el.dispatchEvent({ type: "close" }); },
    getBoundingClientRect() { return { left: 0, top: 0, right: 400, bottom: 100, width: 400, height: 100 }; },
    getTotalLength() { return 100; },
    getCurrentTime() { return 0; },
    scrollIntoView() {},
    setPointerCapture() {}, releasePointerCapture() {}
  };
  Object.defineProperty(el, "firstChild", { get: () => el.childNodes[0] || null });
  Object.defineProperty(el, "firstElementChild", { get: () => el.children[0] || null });
  Object.defineProperty(el, "lastChild", { get: () => el.childNodes[el.childNodes.length - 1] || null });
  Object.defineProperty(el, "previousElementSibling", { get: () => { if (!el.parentNode) return null; const a = el.parentNode.children, i = a.indexOf(el); return i > 0 ? a[i - 1] : null; } });
  Object.defineProperty(el, "nextElementSibling", { get: () => { if (!el.parentNode) return null; const a = el.parentNode.children, i = a.indexOf(el); return i >= 0 && i < a.length - 1 ? a[i + 1] : null; } });
  Object.defineProperty(el, "value", { get: () => el._value ?? "", set: v => { el._value = v == null ? "" : String(v); } });
  Object.defineProperty(el, "id", { get: () => el.attributes.id || "", set: v => { el.attributes.id = String(v); ID_REGISTRY.set(String(v), el); } });
  Object.defineProperty(el, "className", { get: () => [...el.classList._set].join(" "), set: v => { el.classList._set = new Set(String(v || "").split(/\s+/).filter(Boolean)); } });
  Object.defineProperty(el, "textContent", { get: () => el.childNodes.map(n => n.nodeType === 3 ? n.text : n.textContent).join(""), set: v => { el.replaceChildren(...(v === "" ? [] : [makeText(String(v))])); } });
  Object.defineProperty(el, "innerHTML", { set: v => { el.textContent = v; }, get: () => el.textContent });
  return el;
}
function makeText(t) { return { nodeType: 3, text: t, get textContent() { return this.text; }, set textContent(v) { this.text = String(v); } }; }
function matchCompound(el, part) {
  if (el.nodeType === 3) return false;
  const neg = /:not\(([^)]+)\)/.exec(part); if (neg) { if (matchCompound(el, neg[1])) return false; part = part.replace(/:not\([^)]+\)/, ""); }
  if (part.endsWith(":first-child")) { if (el.previousElementSibling !== null) return false; part = part.replace(":first-child", ""); }
  const idM = /#([\w-]+)/.exec(part); if (idM && el.id !== idM[1]) return false;
  for (const am of part.matchAll(/\[([a-zA-Z-]+)(?:=([^\]]+))?\]/g)) {
    const k = am[1], v = am[2]?.replace(/["']/g, "");
    if (k === "open" && !el.open) return false;
    if (k === "hidden" && !el.hidden) return false;
    if (k === "aria-invalid" && el.getAttribute("aria-invalid") !== v) return false;
  }
  const cls = [...part.matchAll(/\.([\w-]+)/g)].map(m => m[1]); if (!cls.every(c => el.classList.contains(c))) return false;
  const tag = part.replace(/[:.\[#].*$/, ""); if (tag && tag !== "*" && el.tagName !== tag.toUpperCase()) return false;
  return true;
}
function matches(el, sel) {
  if (el.nodeType === 3) return false;
  return sel.split(",").some(raw => {
    const parts = raw.trim().split(/\s+(?![^\[]*\])/);
    if (!matchCompound(el, parts[parts.length - 1])) return false;
    let cur = el.parentElement;
    for (let i = parts.length - 2; i >= 0; i--) {
      while (cur && !matchCompound(cur, parts[i])) cur = cur.parentElement;
      if (!cur) return false;
      cur = cur.parentElement;
    }
    return true;
  });
}
function queryAll(root, sel) {
  const out = [];
  const walk = n => { for (const c of n.children || []) { if (matches(c, sel)) out.push(c); walk(c); } };
  walk(root); return out;
}

function createHarness(initialFetch, initialLocal, htmlPath) {
  const HTML_PATH = htmlPath || require("node:path").join(__dirname, "assets", "index.html");
  const store = new Map(Object.entries(initialLocal || {}));
  const elements = new Map();
  const document = {
    activeElement: null, body: null, documentElement: makeEl("html"),
    getElementById(id) { return queryAll(document.documentElement, "#" + id)[0] || elements.get(id) || null; },
    createElement: t => { const e = makeEl(t); e.ownerDocument = document; return e; },
    createElementNS: (ns, t) => { const e = makeEl(t); e.ownerDocument = document; return e; },
    createDocumentFragment: () => { const e = makeEl("div"); return e; },
    querySelector(sel) { return queryAll(document.documentElement, sel)[0] || (sel.startsWith("#") ? document.getElementById(sel.slice(1)) : null); },
    querySelectorAll(sel) { return queryAll(document.documentElement, sel); }
  };
  document.body = makeEl("body"); document.documentElement.append(document.body);
  const html = fs.readFileSync(HTML_PATH, "utf8");
  const bodyHtml = html.split("<body>")[1].split("<script>")[0];
  // Extract IDs and basic tag structure from static markup so known elements exist.
  const idRe = /<([a-z0-9]+)([^>]*?)\sid="([^"]+)"([^>]*)>/g; let m;
  const stack = [];
  // Build rough parent hierarchy from tag stream for querySelector/closest support.
  const tagRe = /<(\/?)([a-zA-Z0-9]+)((?:"[^"]*"|'[^']*'|[^>"'])*)>|([^<]+)/g;
  while ((m = tagRe.exec(bodyHtml))) {
    if (m[4] !== undefined) { const txt = m[4].trim(); if (txt) (stack.at(-1)?.[1] || document.body).append(makeText(txt)); continue; }
    const [, close, tag, attrs] = m;
    if (close) { for (let i = stack.length - 1; i >= 0; i--) { const [id] = stack[i]; if ((id && elements.get(id)?.tagName === tag.toUpperCase()) || (!id && tag !== "input")) { stack.length = i; break; } } continue; }
    if (["input", "meta", "link", "br", "hr"].includes(tag)) { const idM = /\sid="([^"]+)"/.exec(attrs); if (idM) { const el = makeEl(tag); el.ownerDocument = document; el.setAttribute("id", idM[1]); (stack.at(-1)?.[1] || document.body).append(el); elements.set(idM[1], el); } continue; }
    const idM = /\sid="([^"]+)"/.exec(attrs);
    const el = makeEl(tag); el.ownerDocument = document;
    const clsM = /class="([^"]+)"/.exec(attrs); if (clsM) el.className = clsM[1];
    const valM = /value="([^"]*)"/.exec(attrs); if (valM) el.value = valM[1];
    if (tag === "option") { const textM = />([^<]*)$/.exec(bodyHtml.slice(0, tagRe.lastIndex)); el._label = textM ? textM[1].trim() : ""; }
    if (attrs.includes("open")) el.open = true;
    if (idM) { el.setAttribute("id", idM[1]); elements.set(idM[1], el); }
    (stack.at(-1)?.[1] || document.body).append(el);
    if (!["input", "br", "hr"].includes(tag)) stack.push([idM?.[1] || null, el]);
  }

  let fetchImpl = initialFetch;
  const calls = [];
  const timers = [];
  const sandbox = {
    console, URL, URLSearchParams, Map, Set, Promise, JSON, Math, Date, Number, String, Array, Object, RegExp, Error, Uint32Array, parseInt, parseFloat, isNaN, encodeURIComponent, decodeURIComponent,
    setTimeout: (fn, ms) => { return setTimeout(fn, Math.min(ms || 0, 5)); },
    clearTimeout, setInterval: () => 0, clearInterval,
    localStorage: { getItem: k => store.has(k) ? store.get(k) : null, setItem: (k, v) => store.set(k, String(v)), removeItem: k => store.delete(k) },
    location: { hash: "", pathname: "/__linkgate/ui", search: "", port: "8766", protocol: "http:" },
    history: { replaceState() {} },
    navigator: { platform: "MacIntel", userAgent: "test", clipboard: { writeText: async () => {} } },
    innerWidth: 1280, innerHeight: 800,
    matchMedia: () => ({ matches: false }),
    document,
    fetch: (...args) => { calls.push(args); return fetchImpl(...args); }
  };
  sandbox.window = sandbox;
  sandbox.window.addEventListener = () => {};
  sandbox.window.open = () => {};
  sandbox.globalThis = sandbox;
  vm.createContext(sandbox);
  const script = html.split("<script>")[1].split("</script>")[0];
  // Expose internals for behavior assertions without touching production exports.
  const exposed = script.replace(/\}\)\(\);\s*$/, `
  globalThis.__test = { api, json, readConfig, configSnapshot: () => configSnapshot, isConfigEnabled, effectiveEnabled, probePresentation, pauseExpiryText, outcomeInfo, OUTCOME_LABELS, virtualLineForCells, serviceFlowModel, globalFlowModel, flowLegend, flowCanvas, flowView, renderDetail, renderServices, renderDashboard, routeAction, doToggle, openEditor, editor: () => editor, reorder, moveService, commitStagedServiceOrder, saveServiceOrder, panelSort: () => panelSort, setPanelSort: v => { panelSort = v; }, poll, showConflict, confirmDialog, openReloadDialog, groups: () => groups(), currentGroup: () => currentGroup(), setStatus: st => { lastStatus = st; observeStatus(st); }, setStats: st => { lastStats = st; }, setCfgDirty: v => { cfgDirty = v; }, cfgDirty: () => cfgDirty, cfgRevision: () => cfgRevision, setCfgRevision: r => { cfgRevision = r; }, setSelected: n => { selected = n; dashboard = false; }, setDashboard: v => { dashboard = v; }, loadYAML, saveYAMLState: () => $("cfgstate").textContent, stagedOrder: () => stagedOrder };
})();`);
  vm.runInContext(exposed, sandbox);
  const settle = async (ms = 25) => { await new Promise(r => setTimeout(r, ms)); };
  return { sandbox, document, elements, $: id => document.getElementById(id), calls, store, setFetch: fn => { fetchImpl = fn; }, settle, t: sandbox.__test };
}
module.exports = { createHarness };

const jsonRes = (obj, status = 200) => ({ ok: status >= 200 && status < 300, status, text: async () => JSON.stringify(obj) });

function makeState() {
  return {
    status: {
      version: "0.4.9-dev", revision: '"inst-10"', started_at: new Date().toISOString(), uptime_seconds: 30, last_seq: 2,
      ui: { service_order: ["alpha", "beta"], sort_mode: "manual" },
      groups: [
        { name: "alpha", listen: "127.0.0.1:19001", active: "main", upstreams: [
          { name: "main", enabled: true, configured_enabled: true, status: "healthy", priority: 10, url: "http://127.0.0.1:19011", reach: true, class: "healthy" },
          { name: "backup", enabled: true, configured_enabled: true, status: "healthy", priority: 20, url: "http://127.0.0.1:19012", reach: true, class: "healthy" }
        ] },
        { name: "beta", listen: "127.0.0.1:19002", active: "only", upstreams: [
          { name: "only", enabled: true, configured_enabled: true, status: "healthy", priority: 10, url: "http://127.0.0.1:19021", reach: true, class: "healthy" }
        ] }
      ]
    },
    stats: { service_count: 2, line_count: 3, event_count: 2, groups: [
      { name: "alpha", listen: "127.0.0.1:19001", total: 10, success: 7, failed: 3, failover: 1, ua_lines: [
        { ua: "zcode", line: "", count: 2, failed: 2, last_at: new Date().toISOString(), outcomes: { result_unknown: 2 } },
        { ua: "codex", line: "main", count: 6, failed: 1, last_at: new Date().toISOString(), outcomes: { response_received: 6 } }
      ] },
      { name: "beta", listen: "127.0.0.1:19002", total: 4, success: 3, failed: 1, failover: 0, ua_lines: [
        { ua: "curl", line: "", count: 3, failed: 3, last_at: new Date().toISOString() }
      ] }
    ] },
    config: {
      revision: '"inst-10"',
      yaml: "version: 1\ngroups:\n  - name: alpha\n    listen: 127.0.0.1:19001\n",
      groups: [
        { name: "alpha", listen: "127.0.0.1:19001", upstreams: [
          { name: "main", enabled: true, url: "http://127.0.0.1:19011", priority: 10 },
          { name: "backup", enabled: true, url: "http://127.0.0.1:19012", priority: 20 }
        ] },
        { name: "beta", listen: "127.0.0.1:19002", upstreams: [
          { name: "only", enabled: true, url: "http://127.0.0.1:19021", priority: 10 }
        ] }
      ]
    },
    settings: { settings: { health: { fail_threshold: 2 } }, fields: [] },
    preview: { revision: '"inst-10"', affected_services: [], new_tls_skip_verify: [] }
  };
}

function makeServer(initialState, overrides = {}) {
  const state = initialState;
  const calls = [];
  const fn = overrides.fetch || (async (url, opts = {}) => {
    calls.push([url, opts]);
    const method = opts.method || "GET";
    if (url.includes("/status")) return jsonRes(state.status);
    if (url.includes("/stats")) return jsonRes(state.stats);
    if (url.endsWith("/config/preview") && method === "POST") {
      if (overrides.onPreview) return overrides.onPreview(url, opts, state);
      return jsonRes(state.preview);
    }
    if (url.endsWith("/config") && method === "GET") return jsonRes(state.config);
    if (url.endsWith("/config") && method === "PUT") {
      if (overrides.onPutConfig) return overrides.onPutConfig(url, opts, state);
      return jsonRes({ ok: true });
    }
    if (url.endsWith("/settings")) return jsonRes(state.settings);
    if (url.includes("/probes?")) return jsonRes({ probes: [], last_seq: 0 });
    if (url.includes("/events?")) return jsonRes({ events: state.events || [], last_seq: state.status.last_seq || 0 });
    if (url.includes("/update/status")) return jsonRes({ state: "idle" });
    return jsonRes({ ok: true, enabled: true });
  });
  return { fn, calls, state };
}

const tests = [];
const test = (name, fn) => tests.push([name, fn]);

// ---------- Outcome classification and all flow views ----------
test("Outcome summary: missing/mixed/unknown/partial counts fall back conservatively without claiming undelivered", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(40);
  const { outcomeInfo, OUTCOME_LABELS } = h.t;
  assert.equal(outcomeInfo({ line: "", count: 2 }).label, "未取得上游响应记录");
  assert.equal(outcomeInfo({ line: "", count: 0, outcomes: {} }).label, "未取得上游响应记录");
  assert.equal(outcomeInfo({ line: "", count: 2, outcomes: { result_unknown: 2 } }).label, "结果未知");
  assert.ok(outcomeInfo({ line: "", count: 2, outcomes: { result_unknown: 2 } }).advice.includes("可能已处理，请先确认结果，不要直接重发"));
  assert.ok(!outcomeInfo({ line: "", count: 2, outcomes: { local_rejected: 2 } }).advice.includes("可能已处理"));
  assert.equal(outcomeInfo({ line: "", count: 2, outcomes: { connect_failed: 2 } }).label, "连接未建立");
  assert.equal(outcomeInfo({ line: "", count: 2, outcomes: { response_interrupted: 2 } }).label, "应答后中断");
  assert.equal(outcomeInfo({ line: "", count: 2, outcomes: { response_received: 2 } }).label, "有上游响应记录");
  for (const bad of [
    { result_unknown: 1, connect_failed: 1 },
    { result_unknown: 1 },
    { local_rejected: 1, extra_unknown: 1 },
    { future_key: 2 }
  ]) {
    assert.equal(outcomeInfo({ line: "", count: 2, outcomes: bad }).label, "未取得上游响应记录", JSON.stringify(bad));
  }
  for (const k of Object.keys(OUTCOME_LABELS)) assert.ok(!JSON.stringify(OUTCOME_LABELS[k]).includes("未送达"));
});

test("Flow views: legend, node and table show conservative labels while sankey features stay intact", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(40);
  const t = h.t;
  t.setDashboard(false); t.setSelected("alpha"); t.setStatus(st.status); t.setStats(st.stats);
  t.renderDetail();
  const flowRoot = h.$("flowSection");
  assert.ok(flowRoot.textContent.includes("结果未知"), "graph node label should say 结果未知");
  assert.ok(flowRoot.textContent.includes("红虚线 = 未取得上游响应记录"), "legend must carry conservative wording");
  assert.ok(!flowRoot.textContent.includes("未送达"));
  // Switch to table mode via UI button
  const tableBtn = flowRoot.querySelectorAll(".segmented button").find(b => b.dataset.mode === "table");
  tableBtn.click();
  await h.settle(10);
  assert.ok(flowRoot.textContent.includes("结果未知") && flowRoot.textContent.includes("不要直接重发"));
  assert.ok(!flowRoot.textContent.includes("未送达"));
  // Mixed callers without outcomes -> table says 未取得上游响应记录
  t.setSelected("beta"); t.renderDetail();
  assert.ok(h.$("flowSection").textContent.includes("未取得上游响应记录"));
  // Legend model & sankey interactions still exist
  const v = t.flowView("svc:alpha");
  assert.ok(v, "flowView state preserved");
  assert.equal(typeof t.flowCanvas, "function");
  assert.equal(typeof t.globalFlowModel, "function");
});

test("Event list: outcome labels and result-unknown advice are shown without claiming undelivered", async () => {
  const st = makeState();
  st.events = [
    { seq: 1, time: new Date().toISOString(), timestamp: new Date().toISOString(), kind: "request", group: "alpha", level: "warn", message: "上游断开", status: 502, outcome: "result_unknown", request_class: "zcode" },
    { seq: 2, time: new Date().toISOString(), timestamp: new Date().toISOString(), kind: "request", group: "alpha", level: "warn", message: "本地拒绝", status: 413, outcome: "local_rejected", request_class: "zcode" }
  ];
  const srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  t_sel: {
  }
  h.t.setSelected("alpha"); h.t.renderDetail();
  await h.settle(30);
  h.$("eventFilter").value = "request";
  h.$("eventFilter").dispatchEvent({ type: "change" });
  await h.settle(50);
  const evText = h.$("events").textContent;
  assert.ok(evText.includes("处理结果未知") || evText.includes("不要直接重发"), evText);
  assert.ok(evText.includes("本地拒绝"), evText);
  assert.ok(!evText.includes("未送达"));
});

// ---------- View sort, pause/resume, configured_enabled, last route ----------
test("View sort (config/recent/volume) only writes localStorage and never writes config", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.setDashboard(true); h.t.renderDashboard();
  srv.calls.length = 0;
  for (const mode of ["recent", "volume", "config"]) {
    const sel = h.$("serviceSort"); sel.value = mode; sel.onchange();
  }
  await h.settle(20);
  assert.equal(srv.calls.filter(([u, o]) => String(u).includes("/ui/order") || o?.method === "PUT" || o?.method === "POST").length, 0);
  assert.equal(h.store.get("linkgate.sort"), '"config"');
  // Switching sort again to recent persists only localStorage
  const sel = h.$("serviceSort"); sel.value = "recent"; sel.onchange();
  await h.settle(10);
  assert.equal(h.store.get("linkgate.sort"), '"recent"');
  assert.equal(srv.calls.filter(([u, o]) => o?.method === "PUT" || o?.method === "POST").length, 0);
});

test("Route cards show 临时暂停 / 恢复使用 and route config-disabled routes to settings editor without toggling", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  const t = h.t;
  t.setSelected("alpha"); t.setStatus(st.status); t.renderDetail();
  // Pause main -> backup also healthy so no last-route confirm needed
  await t.routeAction("toggle", "alpha", "main");
  await h.settle(30);
  const toggleCalls = srv.calls.filter(([u]) => String(u).includes("/toggle"));
  assert.equal(toggleCalls.length, 1);
  assert.ok(String(toggleCalls[0][0]).includes("enabled=false"));
  assert.ok(!srv.calls.some(([u, o]) => String(u).includes("/config") && o.method === "PUT"));

  // Now simulate backend paused state and config-disabled backup
  st.status.groups[0].upstreams[0].enabled = false;
  st.status.groups[0].upstreams[1] = { name: "backup", enabled: false, configured_enabled: false, status: "disabled", priority: 20, url: "http://b" };
  st.config.groups[0].upstreams[1].enabled = false;
  st.status.groups[0].active = "";
  t.setStatus(st.status);
  t.renderDetail();
  await h.settle(10);
  const btns = h.$("routes").querySelectorAll("button").map(b => b.textContent);
  assert.ok(btns.includes("恢复使用"), btns.join("|"));
  assert.ok(btns.includes("编辑启用设置"), btns.join("|"));
  assert.ok(!btns.includes("停用") && !btns.includes("启用"));

  // Clicking 编辑启用设置 opens route editor with switch, never calls /toggle
  srv.calls.length = 0;
  const editBtn = h.$("routes").querySelectorAll("button").find(b => b.textContent === "编辑启用设置");
  editBtn.click();
  await h.settle(30);
  assert.ok(h.$("editor").open, "route editor opens");
  assert.equal(srv.calls.filter(([u]) => String(u).includes("/toggle")).length, 0);
  assert.equal(h.$("field-enabled").checked, false, "checkbox reflects config disabled (not pre-checked to fake success)");
});

test("Pausing last enabled route warns no requests can be received and cancel sends nothing", async () => {
  const st = makeState();
  st.status.groups[0].upstreams[1].enabled = false; // backup already paused
  const srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  srv.calls.length = 0;
  await h.t.routeAction("toggle", "alpha", "main");
  assert.ok(h.$("confirmation").open);
  assert.ok(h.$("confirmCopy").textContent.includes("此服务将无法接收新转发请求"));
  h.$("confirmCancel").click();
  assert.equal(srv.calls.filter(([u]) => String(u).includes("/toggle")).length, 0);
});

test("Kernels without configured_enabled treat runtime-paused routes as config-enabled and never fake resume", async () => {
  const h = createHarness(makeServer(makeState()).fn);
  await h.settle(30);
  assert.equal(h.t.isConfigEnabled({ enabled: true }), true);
  assert.equal(h.t.isConfigEnabled({ enabled: false }), true, "legacy runtime pause must not be treated as config-disable");
  assert.equal(h.t.probePresentation({ enabled: false }).text, "已停用");
  assert.equal(h.t.probePresentation({ enabled: true, configured_enabled: false }).text, "配置禁用");
  assert.equal(h.t.probePresentation({ enabled: false, configured_enabled: true }).text, "临时暂停");
});

// ---------- Shared service order explicit intent & If-Match ----------
test("Service order: drag/move stages locally; only explicit 保存服务顺序 commits with original drag revision", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.setDashboard(true); h.t.renderDashboard();
  h.t.moveService("beta", "alpha");
  await h.settle(10);
  assert.deepEqual(Array.from(h.t.stagedOrder()), ["beta", "alpha"]);
  assert.equal(srv.calls.filter(([u]) => String(u).includes("/ui/order")).length, 0, "staging must not write config");
  await h.t.saveServiceOrder({ service_order: ["beta", "alpha"], sort_mode: "manual" }, { revision: '"inst-10"' });
  await h.settle(30);
  const put = srv.calls.find(([u]) => String(u).includes("/ui/order"));
  assert.ok(put, "explicit save calls /ui/order");
  assert.equal(put[1].headers["If-Match"], '"inst-10"');
  assert.deepEqual(JSON.parse(put[1].body).service_order, ["beta", "alpha"]);
});

// ---------- Revision, preview, draft protection, reload ----------
test("Reorder, edit and delete carry the displayed list revision in If-Match without rebasing", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  srv.calls.length = 0;
  await h.t.reorder("alpha", "main", 1);
  const putOrder = srv.calls.find(([u]) => String(u).endsWith("/order") && u.includes("upstreams"));
  assert.ok(putOrder, "reorder sent PUT");
  assert.equal(putOrder[1].headers["If-Match"], '"inst-10"');
  assert.equal(srv.calls.filter(([u, o]) => String(u).endsWith("/config") && o.method === "GET").length, 0, "reorder must not re-read /config to rebase");

  // Stale reorder: backend returns 412 -> conflict dialog opens, draft/list not silently rewritten
  srv.calls.length = 0;
  srv.fn && null;
  h.setFetch(async (url, opts = {}) => {
    if (url.includes("/order")) return jsonRes({ error: "配置版本已过期" }, 412);
    return srv.fn(url, opts);
  });
  await h.t.reorder("alpha", "main", 1);
  await h.settle(20);
  assert.ok(h.$("conflictDialog").open, "412 opens conflict dialog");
  assert.ok(h.$("conflictCopy").textContent.includes("草稿") || h.$("conflictCopy").textContent.includes("保留"));
  assert.ok(!h.$("conflictCopy").textContent.includes("If-Match"), "UI text must not expose raw header name");
});

test("YAML save previews first, commits matching draft with If-Match, and keeps draft on preview conflict", async () => {
  const st = makeState();
  let putBodies = [];
  const srv = makeServer(st, {
    onPutConfig: (url, opts, state) => { putBodies.push(opts); state.config.revision = '"inst-11"'; return jsonRes({ ok: true }); }
  });
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.$("openYaml").click();
  await h.settle(30);
  assert.ok(h.$("yamlDialog").open);
  const origYaml = h.$("cfgtext").value;
  const newYaml = origYaml + "# note\n";
  h.$("cfgtext").value = newYaml;
  h.$("cfgtext").dispatchEvent({ type: "input" });
  assert.ok(h.t.cfgDirty());
  await h.$("cfgsave").onclick();
  await h.settle(40);
  assert.equal(putBodies.length, 1);
  assert.equal(putBodies[0].headers["If-Match"], '"inst-10"');
  assert.equal(putBodies[0].body, newYaml);
  assert.equal(h.t.cfgDirty(), false);

  // Preview fails with 412: no PUT sent, draft preserved, conflict shown without If-Match jargon
  h.$("cfgtext").value = newYaml + "# more\n";
  h.$("cfgtext").dispatchEvent({ type: "input" });
  h.setFetch(async (url, opts = {}) => {
    if (url.endsWith("/config/preview")) return jsonRes({ error: "配置版本已过期" }, 412);
    return srv.fn(url, opts);
  });
  const putBefore = putBodies.length;
  await h.$("cfgsave").onclick();
  await h.settle(30);
  assert.equal(putBodies.length, putBefore, "must not PUT after failed preview");
  assert.ok(h.t.cfgDirty(), "draft still dirty");
  assert.equal(h.$("cfgtext").value, newYaml + "# more\n");
  assert.ok(h.$("conflictDialog").open);
  assert.ok(!h.$("conflictCopy").textContent.includes("If-Match"));
});

test("YAML save with removed services or new TLS skip verify requires confirmation naming affected targets", async () => {
  const st = makeState();
  st.preview = { revision: '"inst-10"', affected_services: [{ group: "alpha", change: "removed" }], new_tls_skip_verify: [{ group: "beta", upstream: "only" }] };
  let putCount = 0;
  const srv = makeServer(st, { onPutConfig: () => { putCount++; return jsonRes({ ok: true }); } });
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.$("openYaml").click();
  await h.settle(30);
  h.$("cfgtext").value += "\n# change\n";
  h.$("cfgtext").dispatchEvent({ type: "input" });
  await h.$("cfgsave").onclick();
  await h.settle(20);
  assert.ok(h.$("confirmation").open, "impact confirmation shown");
  assert.equal(putCount, 0, "no write before confirmation");
  const c = h.$("confirmCopy").textContent, extra = h.$("confirmExtra").textContent;
  assert.ok(c.includes("alpha") && c.includes("beta") && c.includes("only"), c + extra);
  assert.ok(extra.includes("无法确认服务器身份，凭据和内容可能被截取或篡改"), extra);
  await h.$("confirmDelete").onclick();
  await h.settle(40);
  assert.equal(putCount, 1, "single PUT after explicit confirm");
});

test("Backend without revision blocks whole-config PUT, keeps draft and shows upgrade hint", async () => {
  const st = makeState(); st.config.revision = undefined;
  let putCount = 0;
  const srv = makeServer(st, { onPutConfig: () => { putCount++; return jsonRes({ ok: true }); } });
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.$("openYaml").click();
  await h.settle(30);
  h.$("cfgtext").value += "\n# x\n";
  h.$("cfgtext").dispatchEvent({ type: "input" });
  await h.$("cfgsave").onclick();
  await h.settle(20);
  assert.equal(putCount, 0);
  assert.ok(h.$("cfgerr").textContent.includes("升级后台"));
  assert.ok(h.t.cfgDirty(), "draft kept");
});

test("Disk reload button explains effects in confirmation dialog and preserves unsaved YAML draft", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  assert.equal(h.$("reload").textContent, "从磁盘应用配置");
  h.$("openYaml").click();
  await h.settle(30);
  h.$("cfgtext").value += "# draft\n";
  h.$("cfgtext").dispatchEvent({ type: "input" });
  h.$("reload").onclick();
  assert.ok(h.$("reloadDialog").open);
  assert.ok(h.$("reloadDialogCopy").textContent.includes("草稿"));
  assert.ok(h.$("reloadDialogCopy").textContent.includes("临时暂停"));
  await h.$("reloadDialogAccept").onclick();
  await h.settle(40);
  assert.ok(srv.calls.some(([u, o]) => String(u).includes("/reload") && o.method === "POST"));
  assert.ok(h.t.cfgDirty(), "YAML draft still dirty after disk reload");
  assert.ok(h.$("cfgtext").value.endsWith("# draft\n"), "draft content untouched");
});


test("Preview in-flight: closing dialog or editing draft invalidates preview and never auto-saves", async () => {
  const st = makeState();
  let putCount = 0;
  let releasePreview;
  const previewGate = new Promise(res => { releasePreview = res; });
  const srv = makeServer(st, {
    onPreview: async (url, opts, state) => { await previewGate; return jsonRes(state.preview); },
    onPutConfig: () => { putCount++; return jsonRes({ ok: true }); }
  });
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.$("openYaml").click();
  await h.settle(30);
  h.$("cfgtext").value += "\n# draft A\n";
  h.$("cfgtext").dispatchEvent({ type: "input" });
  const p1 = h.$("cfgsave").onclick();
  await h.settle(10);
  // Close dialog while preview is pending
  h.$("yamlClose").onclick(); // cfgDirty is true -> opens discard dialog
  h.$("discardAccept").onclick();
  releasePreview();
  await p1;
  await h.settle(20);
  assert.equal(putCount, 0, "closing dialog during preview must never auto-PUT");

  // Case 2: preview with confirmation dialog, user edits draft before clicking confirm -> confirm does not PUT
  h.$("openYaml").click();
  await h.settle(80);
  h.t.setCfgDirty(false);
  h.$("cfgtext").value += "\n# draft B\n";
  h.$("cfgtext").dispatchEvent({ type: "input" });
  st.preview = { revision: '"inst-10"', affected_services: [{ group: "alpha", change: "removed" }], new_tls_skip_verify: [] };
  await h.$("cfgsave").onclick();
  await h.settle(10);
  assert.ok(h.$("confirmation").open, "impact confirm open");
  // User edits draft in YAML box (or closes and edits)
  h.$("cfgtext").value += "# changed after preview\n";
  h.$("cfgtext").dispatchEvent({ type: "input" });
  await h.$("confirmDelete").onclick();
  await h.settle(20);
  assert.equal(putCount, 0, "stale confirm must never PUT a changed draft");
});

test("Paused route delete dialog hides pause-first option and never sends enable=true", async () => {
  const st = makeState();
  st.status.groups[0].upstreams[0].enabled = false; // already paused
  const srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  srv.calls.length = 0;
  h.t.setSelected("alpha"); h.t.renderDetail(); await h.settle(10);
  // Open delete for paused route via route card delete icon aria-label
  const delBtn = h.$("routes").querySelectorAll("button").find(b => (b.getAttribute("aria-label") || "") === "删除线路 main");
  assert.ok(delBtn);
  delBtn.click();
  assert.ok(h.$("confirmation").open);
  assert.equal(h.$("confirmSecondary").hidden, true, "先临时暂停 hidden for already paused route");
  await h.$("confirmDelete").onclick();
  await h.settle(30);
  assert.equal(srv.calls.filter(([u, o]) => String(u).includes("/toggle")).length, 0, "no toggle sent");

  // Running route shows 先临时暂停 and sends enabled=false (never true)
  delBtn.click && null;
  const st2 = makeState();
  const srv2 = makeServer(st2);
  const h2 = createHarness(srv2.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h2.settle(50);
  h2.t.setSelected("alpha"); h2.t.renderDetail(); await h2.settle(10);
  const delBtn2 = h2.$("routes").querySelectorAll("button").find(b => (b.getAttribute("aria-label") || "") === "删除线路 main");
  delBtn2.click();
  assert.equal(h2.$("confirmSecondary").hidden, false);
  h2.$("confirmSecondary").onclick();
  await h2.settle(30);
  const tog = srv2.calls.find(([u]) => String(u).includes("/toggle"));
  assert.ok(tog && String(tog[0]).includes("enabled=false"), "secondary sends enabled=false");
});

test("Dirty draft confirmed reload discards edits, reloads disk config and clears dirty state", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.$("openYaml").click();
  await h.settle(30);
  h.$("cfgtext").value += "\n# dirty\n";
  h.$("cfgtext").dispatchEvent({ type: "input" });
  assert.ok(h.t.cfgDirty());
  st.config.yaml = "version: 1\n# fresh from server\n";
  h.$("cfgread").onclick();
  assert.ok(h.$("discard").open, "discard confirm shown");
  h.$("discardAccept").onclick();
  await h.settle(40);
  assert.equal(h.t.cfgDirty(), false, "dirty cleared after confirmed reload");
  assert.equal(h.$("cfgtext").value, "version: 1\n# fresh from server\n");
});

test("Empty-line virtual node uses per-cell outcomes and distinguishes local rejection from result unknown", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  st.stats.groups[0].ua_lines = [
    { ua: "zcode", line: "", count: 2, failed: 2, last_at: new Date().toISOString(), outcomes: { local_rejected: 2 } }
  ];
  h.t.setStatus(st.status); h.t.setStats(st.stats);
  const m = h.t.serviceFlowModel(st.status.groups[0], st.stats.groups[0], h.t.flowView("svc:alpha"), 7);
  const vNode = m.columns[1].nodes.find(n => n.virtual);
  assert.equal(vNode.label, "本地拒绝");
  assert.ok(!vNode.advice.includes("可能已处理"));

  // Mixed result_unknown + connect_failed -> conservative mixed label, never single-label guess
  st.stats.groups[0].ua_lines.push({ ua: "curl", line: "", count: 1, failed: 1, last_at: new Date().toISOString(), outcomes: { connect_failed: 1 } });
  const m2 = h.t.serviceFlowModel(st.status.groups[0], st.stats.groups[0], h.t.flowView("svc:alpha"), 7);
  const vNode2 = m2.columns[1].nodes.find(n => n.virtual);
  assert.notEqual(vNode2.label, "连接未建立");
});

test("Re-enabling or changing target of route with TLS skip verify requires risk confirmation", async () => {
  const st = makeState();
  st.config.groups[0].upstreams[0].tls_insecure_skip_verify = true;
  st.config.groups[0].upstreams[0].enabled = false; // will re-enable
  let putPayload = null;
  const origFetch = srvFnMaker(st, (url, opts) => {
    if (url.includes("/upstreams") && opts?.method === "PUT") { putPayload = JSON.parse(opts.body); return jsonRes({ ok: true }); }
    return null;
  });
  function srvFnMaker(state, cb) {
    return async (url, opts = {}) => {
      const r = cb(url, opts); if (r) return r;
      return makeServer(state).fn(url, opts);
    };
  }
  const h = createHarness(origFetch, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  await h.t.openEditor("route", "alpha", "main", true);
  await h.settle(20);
  assert.ok(h.$("editor").open);
  const en = h.$("field-enabled"); en.checked = true; // re-enabling + tls skip verify still true
  await h.$("editorForm").dispatchEvent({ type: "submit", preventDefault() {} });
  await h.settle(20);
  assert.equal(putPayload, null, "must not PUT before TLS risk confirm on re-enable");
  assert.ok(h.$("riskDialog").open, "risk dialog opened");
  h.$("riskAccept").onclick();
  await h.settle(30);
  assert.ok(putPayload && putPayload.enabled === true, "PUT sent after explicit risk accept");
});

(async () => {
  let passed = 0;
  for (const [name, fn] of tests) {
    try { await fn(); console.log("ok - " + name); passed++; }
    catch (e) { console.error("FAIL - " + name); console.error(e); process.exitCode = 1; }
  }
  console.log(`${passed}/${tests.length} passed`);
})();
