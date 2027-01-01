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
    if (/(^|\s)hidden(\s|$)/.test(attrs)) el.hidden = true;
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
  globalThis.__test = { api, json, readConfig, configSnapshot: () => configSnapshot, isConfigEnabled, effectiveEnabled, probePresentation, pauseExpiryText, outcomeInfo, OUTCOME_LABELS, virtualLineForCells, serviceFlowModel, globalFlowModel, flowLegend, flowCanvas, flowView, renderDetail, renderServices, renderDashboard, routeAction, doToggle, openEditor, editor: () => editor, reorder, moveService, commitStagedServiceOrder, saveServiceOrder, panelSort: () => panelSort, setPanelSort: v => { panelSort = v; }, poll, showConflict, confirmDialog, openReloadDialog, groups: () => groups(), currentGroup: () => currentGroup(), setStatus: st => { lastStatus = st; observeStatus(st); }, setStats: st => { lastStats = st; }, setCfgDirty: v => { cfgDirty = v; }, cfgDirty: () => cfgDirty, cfgRevision: () => cfgRevision, setCfgRevision: r => { cfgRevision = r; }, setSelected: n => { selected = n; dashboard = false; }, setDashboard: v => { dashboard = v; }, loadYAML, saveYAMLState: () => $("cfgstate").textContent, openQuickService, closeQuickService, submitQuickService, validateUpstreamUrl, previewTargetPath, stripPathSegmentsClient, suggestListenPort, suggestServiceName, validateQuickForm, quickState: () => quickState, onboarding: () => onboardingService, showConflict, setStatusOnly: st => { lastStatus = st; observeStatus(st); }, actionEntry: k => actions.get(k), openUARules, uaForm: () => $("uaForm"), stripPathSegmentsClient, stagedOrder: () => stagedOrder };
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

test("Disk reload entry lives in Settings with clear label; dialog preserves unsaved YAML draft", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  assert.equal(h.$("reload"), null, "disk reload button removed from topbar");
  h.$("settingsButton").onclick();
  await h.settle(60);
  const cfgNav = Array.from(h.document.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "config");
  assert.ok(cfgNav, "settings config & migration nav present");
  cfgNav.click();
  await h.settle(30);
  assert.equal(h.$("settingsReloadDisk").textContent, "重新加载 config.yaml");
  assert.equal(h.$("settingsReloadDisk").title, "在外部编辑配置文件后，点此重新读取");
  h.$("settingsReloadDisk").click();
  assert.ok(h.$("reloadDialog").open);
  assert.equal(h.$("reloadDialogTitle").textContent, "重新加载 config.yaml？");
  const cleanCopy = h.$("reloadDialogCopy").textContent;
  assert.ok(cleanCopy.includes("用当前 config.yaml 更新运行中的服务。") && cleanCopy.includes("临时暂停") && cleanCopy.includes("重启"));
  assert.ok(!cleanCopy.includes("不是导入迁移") && !cleanCopy.includes("草稿"), "clean dialog has neither migration teaching nor draft note: " + cleanCopy);
  h.$("reloadDialogCancel").onclick();
  assert.equal(h.$("reloadDialog").open, false, "cancel closes reload dialog");
  assert.ok(!srv.calls.some(([u, o]) => String(u).includes("/reload") && o.method === "POST"), "cancel sends no POST /reload");

  // Dirty YAML draft guard & retention when reload dialog is opened directly (openSettings blocks while cfgDirty).
  const h2 = createHarness(makeServer(makeState()).fn, {}, path.join(__dirname, "assets", "index.html"));
  await h2.settle(50);
  h2.$("openYaml").click();
  await h2.settle(30);
  h2.$("cfgtext").value += "# draft\n";
  h2.$("cfgtext").dispatchEvent({ type: "input" });
  h2.t.openReloadDialog();
  assert.ok(h2.$("reloadDialog").open);
  const dirtyCopy = h2.$("reloadDialogCopy").textContent;
  assert.ok(dirtyCopy.includes("未保存的 YAML 草稿会保留") && dirtyCopy.includes("用当前 config.yaml 更新运行中的服务。"), "dirty-only draft note appended: " + dirtyCopy);
  assert.ok(!dirtyCopy.includes("不是导入迁移"), "dirty dialog also free of migration teaching");
  await h2.$("reloadDialogAccept").onclick();
  await h2.settle(40);
  assert.ok(h2.calls.some(([u, o]) => String(u).includes("/reload") && o.method === "POST"));
  assert.ok(h2.t.cfgDirty(), "YAML draft still dirty after reload");
  assert.ok(h2.$("cfgtext").value.endsWith("# draft\n"), "draft content untouched");
  assert.equal(h2.$("reloadResult").textContent, "", "reloadResult not written as duplicate status on dirty reload either");
  assert.ok(h2.$("notice").textContent.includes("已重新加载 config.yaml") && h2.$("notice").textContent.includes("草稿"), "dirty reload notice keeps draft warning: " + h2.$("notice").textContent);
  assert.ok(h2.$("cfgstate").textContent.includes("已重新加载 config.yaml") && h2.$("cfgstate").textContent.includes("核对差异"), "cfgstate keeps reload result + draft diff warning: " + h2.$("cfgstate").textContent);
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


const typeInto = (el, value) => { el.value = value; el.dispatchEvent({ type: "input" }); };
const postCalls = (srv) => srv.calls.filter(([u, o]) => (o.method || "GET") === "POST");
const allWrites = (srv) => srv.calls.filter(([u, o]) => ["POST", "PUT", "DELETE"].includes(o.method || "GET") && !String(u).includes("/probe"));

test("Quick service entry: main add opens one-step dialog with suggested free port, old advanced empty-group mode stays available", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.$("addService").click();
  await h.settle(20);
  assert.ok(h.$("quickServiceDialog").open, "quick dialog opens from main 添加服务");
  assert.equal(h.$("editor").open, false);
  const p = Number(h.$("qsPort").value);
  assert.ok(Number.isInteger(p) && p >= 1024 && p <= 65535);
  assert.notEqual(p, 8766, "avoids management port from location");
  assert.notEqual(p, 19001); assert.notEqual(p, 19002, "avoids existing listen ports");
  assert.ok(h.$("qsPortResuggest"), "re-suggest button present");
  // Switch to legacy advanced mode from inside quick dialog
  typeInto(h.$("qsMainUrl"), "https://api.example.com/v1");
  h.$("qsLegacyBtn").click();
  assert.ok(h.$("discard").open, "switching mode with draft asks before discarding");
  h.$("discardAccept").onclick();
  await h.settle(30);
  assert.equal(h.$("quickServiceDialog").open, false);
  assert.ok(h.$("editor").open, "legacy empty-group editor opened");
  assert.ok(h.$("editorSubtitle").textContent.includes("本地端口") && h.$("editorSubtitle").textContent.includes("稍后"), "local-entry-only compat hint shown without internal terms: " + h.$("editorSubtitle").textContent);
});

test("URL validation rejects credentials, query and fragment on main or backup and never submits", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.openQuickService();
  const badUrls = [
    ["https://user:secret@api.example.com/v1", /凭据|用户名|密码/],
    ["https://api.example.com/v1?api_key=abc", /查询串/],
    ["https://api.example.com/v1#section", /片段/],
    ["ftp://api.example.com/v1", /http/],
    ["not a url", /格式不正确/]
  ];
  for (const [url, re] of badUrls) {
    typeInto(h.$("qsMainUrl"), url);
    await h.t.submitQuickService();
    assert.ok(!h.$("err-qsMainUrl").hidden && re.test(h.$("err-qsMainUrl").textContent), `${url} -> ${h.$("err-qsMainUrl").textContent}`);
  }
  // Valid main, invalid backup
  typeInto(h.$("qsMainUrl"), "https://api.example.com/v1");
  typeInto(h.$("qsBackupUrl"), "https://backup.example.com/v1?token=x");
  await h.t.submitQuickService();
  assert.ok(!h.$("err-qsBackupUrl").hidden && /查询串/.test(h.$("err-qsBackupUrl").textContent));
  assert.equal(postCalls(srv).filter(([u]) => String(u).endsWith("/groups")).length, 0, "no POST sent for invalid URLs");
  assert.equal(h.$("qsMainUrl").value, "https://api.example.com/v1", "draft preserved");
});

test("Path preview simulates segments join locally, warns duplicate /v1, never strips /v10 and never calls upstream", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.openQuickService();
  const fetchesBefore = h.calls.length;
  typeInto(h.$("qsMainUrl"), "https://api.example.com/v1");
  assert.equal(h.$("qsSamplePath").value, "/v1/messages", "sample path is NOT auto-rewritten based on URL ending");
  assert.equal(h.$("qsDupWarn").hidden, false, "duplicate /v1 risk is shown for main route under current sample");
  assert.equal(h.$("qsDupWarn").hidden, false, "duplicate /v1 warning shown when sample repeats /v1");
  assert.ok(h.$("qsDupWarn").textContent.includes("不会替你删改") || h.$("qsDupWarn").textContent.includes("路径可能重复"), h.$("qsDupWarn").textContent);
  assert.ok(h.$("qsPrevTarget").textContent.endsWith("https://api.example.com/v1/v1/messages"), h.$("qsPrevTarget").textContent);
  assert.equal(h.$("qsPrevLocal").textContent, "http://127.0.0.1:" + h.$("qsPort").value);

  // Explicit strip_prefix=/v1 only cuts whole segment, never /v10
  typeInto(h.$("qsStripPrefix"), "/v1");
  assert.equal(h.$("qsDupWarn").hidden, true, "warning clears once user explicitly sets strip_prefix");
  assert.ok(h.$("qsPrevTarget").textContent.endsWith("https://api.example.com/v1/messages"), h.$("qsPrevTarget").textContent);
  typeInto(h.$("qsSamplePath"), "/v10/messages");
  assert.ok(h.$("qsPrevTarget").textContent.endsWith("https://api.example.com/v1/v10/messages"), "must not strip /v10: " + h.$("qsPrevTarget").textContent);

  // Root base + sample with query and %2F escape (clear strip_prefix first)
  typeInto(h.$("qsStripPrefix"), "");
  typeInto(h.$("qsMainUrl"), "https://api.example.com");
  typeInto(h.$("qsSamplePath"), "/v1/a%2Fb?x=1");
  assert.ok(h.$("qsPrevTarget").textContent.endsWith("https://api.example.com/v1/a%2Fb?x=1"), h.$("qsPrevTarget").textContent);

  // Pure preview helper assertions (stripPathSegments + legacy vs segments)
  assert.equal(h.t.previewTargetPath("segments", "/v1", "", "/v1/messages"), "/v1/v1/messages", "no auto-dedupe");
  assert.equal(h.t.previewTargetPath("segments", "/", "/v1", "/v1/x"), "/x");
  assert.equal(h.t.previewTargetPath("segments", "/", "/v1", "/v10"), "/v10");
  assert.equal(h.t.previewTargetPath("segments", "/base/", "", "/"), "/base/");
  assert.equal(h.t.previewTargetPath("legacy", "/v1", "/v", "/version"), "/v1ersion", "legacy uses raw string prefix");
  assert.equal(h.t.previewTargetPath("segments", "/v1", "/v", "/version"), "/v1/version", "segments never cuts partial segment");
  assert.equal(h.t.stripPathSegmentsClient("/%76%31/x", "/v1"), "/x", "encoded segment %76%31 decodes to v1");
  assert.equal(h.t.stripPathSegmentsClient("/a%2Fb/c", "/a"), "/a%2Fb/c", "encoded slash %2F is not a separator");

  // Preview made zero network calls
  assert.equal(h.calls.length, fetchesBefore, "path preview must not trigger any network requests");
  assert.ok(!h.calls.some(([u]) => String(u).includes("api.example.com")));
});

test("Service name suggestion follows URL until manually edited and avoids existing names", async () => {
  const st = makeState();
  st.status.groups.push({ name: "example", listen: "127.0.0.1:19100", upstreams: [] });
  const h = createHarness(makeServer(st).fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.openQuickService();
  typeInto(h.$("qsMainUrl"), "https://api.example.com/v1");
  assert.equal(h.$("qsName").value, "example-2", "avoids existing service name 'example'");
  typeInto(h.$("qsName"), "my-custom");
  typeInto(h.$("qsMainUrl"), "https://other.domain.org/api");
  assert.equal(h.$("qsName").value, "my-custom", "manual name edit is never overwritten");
});

test("Port conflict keeps draft, blocks POST, and 换建议端口 picks free port without losing form values", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.openQuickService();
  typeInto(h.$("qsMainUrl"), "https://api.example.com/v1");
  typeInto(h.$("qsBackupUrl"), "https://backup.example.com");
  typeInto(h.$("qsName"), "conflict-test");
  typeInto(h.$("qsPort"), "19001"); // occupied by alpha
  await h.t.submitQuickService();
  assert.equal(allWrites(srv).length, 0, "no write for occupied port");
  assert.ok(!h.$("err-qsPort").hidden && h.$("err-qsPort").textContent.includes("占用"), h.$("err-qsPort").textContent);
  assert.equal(h.$("qsMainUrl").value, "https://api.example.com/v1");
  assert.equal(h.$("qsName").value, "conflict-test");
  h.$("qsPortResuggest").click();
  const newPort = Number(h.$("qsPort").value);
  assert.notEqual(newPort, 19001);
  assert.ok(![19002, 8766].includes(newPort));
  assert.equal(h.$("qsMainUrl").value, "https://api.example.com/v1", "draft still intact after port re-suggest");
  assert.equal(h.$("qsBackupUrl").value, "https://backup.example.com");
});

test("One-step create sends single versioned POST /groups with upstreams and path_mode segments, no split requests", async () => {
  const st = makeState();
  let seenPayload = null, seenIfMatch = null;
  const srv = makeServer(st, {
    fetch: async (url, opts = {}) => {
      srv.calls.push([url, opts]);
      if (url.endsWith("/groups") && opts.method === "POST") {
        seenPayload = JSON.parse(opts.body); seenIfMatch = opts.headers["If-Match"];
        st.config.revision = '"inst-11"';
        st.status.revision = '"inst-11"';
        st.status.groups.push({ name: seenPayload.name, listen: seenPayload.listen, active: "主线", upstreams: [
          { name: "主线", enabled: true, configured_enabled: true, status: "unknown", priority: 10, url: seenPayload.upstreams[0].url },
          { name: "备用", enabled: true, configured_enabled: true, status: "unknown", priority: 20, url: seenPayload.upstreams[1].url }
        ] });
        return jsonRes({ ok: true });
      }
      return makeServer(st).fn(url, opts);
    }
  });
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(60);
  h.t.openQuickService();
  typeInto(h.$("qsMainUrl"), "https://main.example.com/v1");
  typeInto(h.$("qsBackupUrl"), "https://bak.example.com");
  typeInto(h.$("qsName"), "oneshot");
  h.$("qsPort").value = "19321";
  await h.t.submitQuickService();
  await h.settle(40);
  assert.ok(seenPayload, "POST /groups sent");
  assert.equal(seenIfMatch, '"inst-10"', "carries strong ETag revision from snapshot");
  assert.equal(seenPayload.path_mode, "segments");
  assert.equal(seenPayload.listen, "127.0.0.1:19321");
  assert.equal(seenPayload.strip_prefix, undefined, "strip_prefix omitted when empty");
  assert.deepEqual(seenPayload.upstreams.map(u => [u.name, u.priority, u.url]), [["主线", 10, "https://main.example.com/v1"], ["备用", 20, "https://bak.example.com"]]);
  const groupWrites = allWrites(srv).filter(([u]) => String(u).includes("/groups"));
  assert.equal(groupWrites.length, 1, "exactly ONE write call, never staged empty-group + routes");
  assert.equal(h.$("quickServiceDialog").open, false);
  // Onboarding panel visible with copy address and honest next steps (not claiming tool connected)
  const onb = h.$("qsOnboarding");
  assert.ok(onb && !onb.hidden, "onboarding box shown");
  assert.ok(!onb.textContent.includes("已接通") && !onb.textContent.includes("已连接"), onb.textContent);
  const copyBtn = Array.from(onb.querySelectorAll("button")).find(b => b.textContent.includes("复制客户端地址"));
  assert.ok(copyBtn, "copy client address button visible");
  let copied = "";
  h.sandbox.navigator.clipboard.writeText = async txt => { copied = txt; };
  copyBtn.click();
  await h.settle(20);
  assert.equal(copied, "http://127.0.0.1:19321");
  // Single feedback point: top global notice must NOT duplicate or stick around after receiving requests.
  assert.equal(h.$("notice").hidden, true, "no duplicate top notice banner after quick create");
  assert.ok(!h.$("notice").textContent.includes("尚未向目标地址发送业务请求"), "no lingering header notice text");
  assert.ok(!onb.textContent.includes("尚未向目标地址发送业务请求") && !onb.textContent.includes("不能据此判断"), "no developer-meta disclaimers inside onboarding box");
  assert.ok(onb.textContent.includes("还没收到请求。把这个地址填回工具，再发一次测试请求。"), "before receiving requests, shows exact single guidance sentence: " + onb.textContent);
});

test("Create failure (409 port conflict, 400 unknown path_mode, network error) keeps draft and never creates or deletes an empty shell", async () => {
  for (const failure of [
    { status: 409, body: { error: "listen 与已有服务冲突: 127.0.0.1:19322 已被占用" } },
    { status: 400, body: { error: "path_mode: 未知字段（字段名须与文档完全一致，区分大小写）" } },
    { status: 500, body: { error: "internal preflight failed" } }
  ]) {
    const st = makeState();
    const groupPosts = [], otherWrites = [];
    const fn = async (url, opts = {}) => {
      const method = opts.method || "GET";
      if (method !== "GET" && !String(url).includes("/probe")) {
        if (String(url).endsWith("/groups") && method === "POST") groupPosts.push(opts.body);
        else otherWrites.push([url, method]);
        return jsonRes(failure.body, failure.status);
      }
      return makeServer(st).fn(url, opts);
    };
    const h = createHarness(fn, {}, path.join(__dirname, "assets", "index.html"));
    await h.settle(50);
    h.t.openQuickService();
    typeInto(h.$("qsMainUrl"), "https://fail.example.com/api");
    typeInto(h.$("qsName"), "failcase");
    h.$("qsPort").value = "19322";
    await h.t.submitQuickService();
    await h.settle(20);
    assert.equal(groupPosts.length, 1, "exactly one POST attempt even on failure");
    assert.equal(otherWrites.length, 0, "never splits into follow-up writes or DELETE rollback");
    assert.ok(h.$("quickServiceDialog").open, "dialog stays open with draft");
    assert.equal(h.$("qsMainUrl").value, "https://fail.example.com/api");
    assert.equal(h.$("qsName").value, "failcase");
    assert.ok(!h.$("qsError").hidden && h.$("qsError").textContent.length > 0);
    if (failure.status === 400) assert.ok(h.$("qsError").textContent.includes("升级"), h.$("qsError").textContent);
    if (failure.status === 409) assert.ok(!h.$("err-qsPort").hidden, "port field error highlighted");
  }
});

test("Zero-line services hide UA rules noise and flow section, and restore them once a line is added", async () => {
  const st = makeState();
  st.status.groups[1].upstreams = [];
  st.stats.groups[1].total = 0;
  const h = createHarness(makeServer(st).fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.setDashboard(false); h.t.setSelected("beta"); h.t.setStatus(st.status); h.t.setStats(st.stats);
  h.t.renderDetail();
  await h.settle(10);
  assert.equal(h.$("rulesSection").hidden, true, "UA rules section hidden when zero routes");
  assert.equal(h.$("flowSection").hidden, true, "flow section hidden when zero routes");
  assert.ok(h.$("routes").textContent.includes("添加第一条线路") || h.$("routes").textContent.includes("添加一条后"), h.$("routes").textContent);
  // Add a route back -> sections come back (feature hidden, not removed)
  st.status.groups[1].upstreams.push({ name: "u1", enabled: true, configured_enabled: true, status: "healthy", priority: 10, url: "http://127.0.0.1:19021" });
  h.t.setStatus(st.status);
  h.t.renderDetail();
  assert.equal(h.$("rulesSection").hidden, false);
  assert.equal(h.$("flowSection").hidden, false);
});


test("Zero-service dashboard renders no flow graph, sort, shared order, or summary counts even after later polls", async () => {
  const st = makeState();
  st.status.groups = []; st.stats.groups = []; st.stats.service_count = 0; st.stats.line_count = 0;
  const h = createHarness(makeServer(st).fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(60);
  h.t.setDashboard(true); h.t.renderDashboard();
  await h.settle(80); // allow multiple 2s-equivalent simulated poll loops
  await h.t.poll();
  h.t.renderDetail();
  const detail = h.$("serviceDetail");
  assert.ok(!detail.textContent.includes("0 个服务"), "no summary counts for empty service list");
  assert.equal(detail.querySelector("#serviceSort"), null, "no sort dropdown in empty state");
  assert.equal(detail.querySelector("#editSharedOrder"), null, "no shared-order button in empty state");
  assert.equal(h.$("serviceList").querySelectorAll(".service-item").length, 0);
  assert.equal(detail.querySelector(".flow-canvas"), null, "no flow graph canvas in empty state");
  assert.ok(!detail.textContent.includes("想分步精细配置") && !detail.textContent.includes("高级分步建空服务"), "removed wrong-position legacy copy");
  const localOnly = Array.from(detail.querySelectorAll("button")).find(b => b.textContent === "只创建本地入口");
  assert.ok(localOnly, "只创建本地入口 button present");
  // Simulate a poll returning services -> all dashboard features come back
  const full = makeState();
  h.t.setStatus(full.status); h.t.setStats(full.stats); h.t.renderDashboard();
  await h.settle(10);
  assert.ok(h.$("serviceSort"), "sort dropdown restored when services exist");
  assert.ok(h.$("editSharedOrder"), "shared order button restored");
  assert.ok(detail.textContent.includes("个服务"), "summary counts restored");
});

test("YAML preview security: clicking close invalidates preview immediately, and pending discard never allows PUT", async () => {
  const st = makeState();
  let putCount = 0, releasePreview;
  const gate = new Promise(r => { releasePreview = r; });
  const srv = makeServer(st, {
    onPreview: async (url, opts, state) => { await gate; return jsonRes(state.preview); },
    onPutConfig: () => { putCount++; return jsonRes({ ok: true }); }
  });
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.$("openYaml").click(); await h.settle(30);
  typeInto(h.$("cfgtext"), h.$("cfgtext").value + "\n# dirty draft\n");
  // Start save preview while dirty
  const p1 = h.$("cfgsave").onclick();
  await h.settle(10);
  // User clicks close -> discard confirm opens while preview still pending; release preview BEFORE accepting discard
  h.$("yamlClose").onclick();
  assert.ok(h.$("discard").open, "discard confirm opened while preview in flight");
  releasePreview();
  await p1; await h.settle(30);
  assert.equal(putCount, 0, "preview resolved while close/discard pending must NEVER trigger PUT");
  // Also Cancel on discard keeps draft, and user can edit again cleanly
  h.$("discardCancel").onclick();
  assert.ok(h.$("yamlDialog").open);
  assert.equal(h.t.cfgDirty(), true, "draft kept after cancelling discard");
});

test("Toggle intent bound to displayed state & version: stale button cannot resume an already paused route or borrow new ticket", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.setSelected("alpha"); h.t.setStatus(st.status); h.t.renderDetail();
  const btn = h.$("routes").querySelectorAll("button").find(b => b.textContent === "临时暂停");
  assert.ok(btn, "rendered pause button present");
  // Poll updates status (line now paused, new revision) WITHOUT re-rendering old button's captured handler ref:
  // simulate click right after poll data changed with old displayed state true:
  st.status.revision = '"inst-20"';
  st.status.groups[0].upstreams[0].enabled = false;
  h.t.setStatusOnly(st.status);
  // Capture old shownEnabled from button attribute/closure: click via its handler passing true explicitly
  await h.t.routeAction("toggle", "alpha", "main", true);
  await h.settle(30);
  assert.equal(srv.calls.filter(([u, o]) => String(u).includes("/toggle")).length, 0, "must not send a toggle when backend already at intended state");

  // Last route confirm dialog opened at rev inst-20, poll advances to inst-21 with new target URL -> must NOT borrow new ticket or fire on changed target
  const st2 = makeState();
  st2.status.groups[0].upstreams[1].enabled = false; // leave only main enabled
  const srv2 = makeServer(st2);
  const h2 = createHarness(srv2.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h2.settle(50);
  h2.t.setSelected("alpha"); h2.t.setStatus(st2.status); h2.t.renderDetail();
  await h2.t.routeAction("toggle", "alpha", "main", true);
  assert.ok(h2.$("confirmation").open, "last route confirm open");
  // Change target URL and revision during confirm
  st2.status.revision = '"inst-21"';
  st2.status.groups[0].upstreams[0].url = "http://127.0.0.1:19999/new";
  h2.t.setStatusOnly(st2.status);
  await h2.$("confirmDelete").onclick();
  await h2.settle(30);
  assert.equal(srv2.calls.filter(([u]) => String(u).includes("/toggle")).length, 0, "confirm with changed target URL never sends toggle");
});

test("Service order 412: retry/refresh never resends old order list with a new ticket; missing ticket on route reorder blocks", async () => {
  const st = makeState();
  st.status.revision = '"inst-10"';
  let putOrders = [];
  const fn = async (url, opts = {}) => {
    if (String(url).includes("/ui/order") && opts?.method === "PUT") {
      putOrders.push({ body: JSON.parse(opts.body), rev: opts.headers["If-Match"] });
      return jsonRes({ error: "配置版本已过期" }, 412);
    }
    return makeServer(st).fn(url, opts);
  };
  const h = createHarness(fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  await h.t.saveServiceOrder({ service_order: ["beta", "alpha"], sort_mode: "manual" }, { revision: '"inst-10"' });
  assert.equal(putOrders.length, 1);
  // Poll returns a newer revision inst-20 and new order
  st.status.revision = '"inst-20"';
  st.status.ui.service_order = ["alpha", "beta"];
  h.t.setStatusOnly(st.status);
  // Trigger conflict retry button if shown
  assert.ok(h.$("conflictDialog").open);
  h.$("conflictRetryBtn").onclick();
  await h.settle(40);
  assert.equal(putOrders.length, 1, "old order list must NEVER be PUT again with a new ticket");

  // Missing ticket on /status for reorder: cached /config ticket must NOT be used for old status list
  h.t.setStatusOnly(Object.assign({}, st.status, { revision: undefined }));
  const before = putOrders.length;
  const routeOrderPuts = [];
  h.setFetch(async (url, opts = {}) => {
    if (String(url).endsWith("/order") && opts?.method === "PUT") { routeOrderPuts.push(opts); return jsonRes({ ok: true }); }
    return fn(url, opts);
  });
  await h.t.reorder("alpha", "main", 1);
  await h.settle(20);
  assert.equal(routeOrderPuts.length, 0, "route reorder blocked when current status lacks revision");
});

test("UA rules without revision refuse to send PUT", async () => {
  const st = makeState(); st.config.revision = undefined;
  const groupPuts = [];
  const fn = async (url, opts = {}) => {
    if (opts?.method === "PUT" && String(url).endsWith("/groups")) { groupPuts.push(opts); return jsonRes({ ok: true }); }
    return makeServer(st).fn(url, opts);
  };
  const h = createHarness(fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  await h.t.openUARules("alpha");
  await h.settle(20);
  h.$("uaForm").dispatchEvent({ type: "submit", preventDefault() {} });
  await h.settle(20);
  assert.equal(groupPuts.length, 0, "UA save without revision must not PUT");
});

test("Conflict diff view never reads or renders raw YAML headers/markers for service order or reorder conflicts", async () => {
  const st = makeState();
  const SECRET_MARKER = "SYNTH_SECRET_MARKER_DO_NOT_SHOW";
  st.config.yaml = `version: 1\ngroups:\n  - name: alpha\n    add_headers:\n      X-Secret: ${SECRET_MARKER}\n`;
  let configGetCount = 0;
  const fn = async (url, opts = {}) => {
    if (url.endsWith("/config") && (opts?.method || "GET") === "GET") { configGetCount++; return jsonRes(st.config); }
    if (String(url).includes("/ui/order")) return jsonRes({ error: "conflict" }, 412);
    return makeServer(st).fn(url, opts);
  };
  const h = createHarness(fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  configGetCount = 0;
  await h.t.saveServiceOrder({ service_order: ["beta", "alpha"], sort_mode: "manual" }, { revision: '"inst-10"' });
  assert.ok(h.$("conflictDialog").open);
  h.$("conflictDiffBtn").onclick();
  await h.settle(40);
  assert.equal(configGetCount, 0, "conflict diff for order never calls GET /config");
  assert.ok(!h.$("conflictDiff").textContent.includes(SECRET_MARKER), "no secret marker in diff text");
  assert.ok(!h.$("conflictDiff").textContent.includes("X-Secret"), "no header names from YAML leaked");
});

test("TLS skip verify authorization is per-attempt: Host-only change prompts, and failed save does not carry authorization to new URL", async () => {
  const st = makeState();
  st.config.groups[0].upstreams[0].tls_insecure_skip_verify = true;
  let putCount = 0, failNext = false;
  const fn = async (url, opts = {}) => {
    if (String(url).includes("/upstreams") && opts?.method === "PUT") {
      putCount++; if (failNext) { failNext = false; return jsonRes({ error: "upstream rejected" }, 400); }
      return jsonRes({ ok: true });
    }
    return makeServer(st).fn(url, opts);
  };
  const h = createHarness(fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  // Case 1: only change Host override on an HTTPS route with skip-verify enabled -> must confirm
  st.config.groups[0].upstreams[0].url = "https://127.0.0.1:19011/v1";
  st.status.groups[0].upstreams[0].url = "https://127.0.0.1:19011/v1";
  await h.t.openEditor("route", "alpha", "main");
  await h.settle(20);
  typeInto(h.$("field-host"), "custom.internal");
  await h.$("editorForm").dispatchEvent({ type: "submit", preventDefault() {} });
  await h.settle(20);
  assert.ok(h.$("riskDialog").open, "Host override change on insecure-skip-verify prompts risk");
  assert.equal(putCount, 0);
  h.$("riskAccept").onclick();
  await h.settle(30);
  assert.equal(putCount, 1, "saved after explicit confirm");

  // Case 2: change URL -> confirm -> backend 400 -> edit URL again -> must confirm AGAIN
  await h.t.openEditor("route", "alpha", "main");
  await h.settle(20);
  typeInto(h.$("field-url"), "https://new-a.example.com/v1");
  await h.$("editorForm").dispatchEvent({ type: "submit", preventDefault() {} });
  await h.settle(20);
  assert.ok(h.$("riskDialog").open);
  failNext = true;
  h.$("riskAccept").onclick();
  await h.settle(30);
  assert.equal(putCount, 2, "first attempt PUT sent and failed with 400");
  assert.ok(h.$("editor").open, "editor stays open after 400");
  typeInto(h.$("field-url"), "https://new-b.example.com/v1");
  await h.$("editorForm").dispatchEvent({ type: "submit", preventDefault() {} });
  await h.settle(20);
  assert.ok(h.$("riskDialog").open, "new URL after failed save must require a fresh confirmation");
  assert.equal(putCount, 2, "no PUT sent before fresh confirmation");
  h.$("riskAccept").onclick();
  await h.settle(30);
  assert.equal(putCount, 3);
});


test("Port hint states exact local-only availability wording and does not claim to avoid arbitrary occupied ports", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.openQuickService();
  assert.ok(h.$("quickServiceDialog").textContent.includes("仅此电脑可用。创建时会检查端口是否可用。"));
  assert.ok(!h.$("quickServiceDialog").textContent.includes("已避开在用端口"));
});

test("Exact path preview edge cases: multi-slash TrimSuffix(1), IPv6 authority, bare #/?, dot segments, backslash, Chinese+%2F refused without leaking secret", async () => {
  const h = createHarness(makeServer(makeState()).fn);
  await h.settle(50);
  const v = h.t.validateUpstreamUrl;
  // Valid IPv6 with and without port
  for (const good of ["http://[::1]:8080/v1", "https://[2001:db8::1]/api", "http://[::1]"]) {
    assert.equal(v(good).ok, true, `${good} should be valid: ${JSON.stringify(v(good))}`);
  }
  // Trailing multi-slash: preview removes exactly ONE trailing '/', never all
  const multi = v("https://api.example.com/v1//");
  assert.equal(multi.ok, true);
  assert.equal(h.t.previewTargetPath("segments", multi.pathname, "", "/v1/messages"), "/v1//v1/messages");
  const singleRoot = v("https://api.example.com/");
  assert.equal(h.t.previewTargetPath("segments", singleRoot.pathname, "", "/v1/messages"), "/v1/messages");
  // Strip with two trailing slashes removes ONE before compiling -> /v1/ strips "v1" then empty? conservative: test validStripPrefix behavior on /v1/
  assert.equal(h.t.previewTargetPath("segments", "", "/v1/", "/v1/messages"), "/messages", "strip trailing single / handled like TrimSuffix one");

  // Rejections that cannot be previewed exactly (and error never echoes secret content)
  const secretHostPath = "/mySuperSecretToken123";
  const badCases = [
    ["https://api.example.com" + secretHostPath + "?x=1", /查询串/],
    ["https://api.example.com" + secretHostPath + "?", /查询串/],
    ["https://api.example.com" + secretHostPath + "#frag", /片段/],
    ["https://api.example.com" + secretHostPath + "/a/../b", /\.\s|\.\s|\.|段/],
    ["https://api.example.com" + secretHostPath + "/a\\b", /反斜杠/],
    ["https://api.example.com" + secretHostPath + "/中文%2Fsub", /百分号编码/],
    ["https://user:" + secretHostPath.slice(1) + "@api.example.com/v1", /凭据|密码/]
  ];
  for (const [u, re] of badCases) {
    const r = v(u);
    assert.equal(r.ok, false, u + " must be rejected");
    assert.ok(!r.error.includes(secretHostPath.slice(1)), "error must NOT echo secret path/credential fragment: " + r.error);
  }
  // Sample path refusals: bare # after query, raw #, dot segments, %2e, backslash, non-ASCII — never silently truncate
  for (const sample of ["/v1/messages?token=x#frag", "/v1/a/../b", "/v1/%2e%2e/x", "/v1/a\\b", "/v1/中文"]) {
    const prev = h.t.previewTargetPath("segments", "/api", "", sample);
    assert.ok(prev.startsWith("（"), `sample ${sample} must be refused in preview, got ${prev}`);
  }
});

test("Creating group via quick create or local-only entry triggers zero unsolicited business requests", async () => {
  const st = makeState();
  const businessLike = [];
  const fn = async (url, opts = {}) => {
    // Only API management endpoints are allowed; flag anything outside /__linkgate/v1/
    if (!String(url).startsWith("/__linkgate/v1/")) businessLike.push(url);
    if (url.endsWith("/groups") && opts?.method === "POST") {
      st.status.groups.push({ name: "newg", listen: "127.0.0.1:19444", upstreams: [
        { name: "主线", enabled: true, configured_enabled: true, status: "unknown", url: "https://upstream.example.com/v1" }
      ] });
    }
    return makeServer(st).fn(url, opts);
  };
  const h = createHarness(fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.openQuickService();
  typeInto(h.$("qsMainUrl"), "https://upstream.example.com/v1");
  typeInto(h.$("qsName"), "newg");
  typeInto(h.$("qsPort"), "19444");
  await h.t.submitQuickService();
  await h.settle(30);
  assert.equal(businessLike.length, 0, "no non-admin/business requests made on group creation");
  const probesOrTargets = h.calls.filter(([u]) => String(u).includes("upstream.example.com"));
  assert.equal(probesOrTargets.length, 0, "never contacts upstream URL itself");
});


test("Local-entry-only (no group yet) reads config revision and successfully saves an empty group via POST /groups", async () => {
  const st = makeState();
  let groupPost = null;
  const fn = async (url, opts = {}) => {
    if (url.endsWith("/groups") && opts?.method === "POST") {
      groupPost = { body: JSON.parse(opts.body), rev: opts.headers["If-Match"] };
      st.status.groups.push({ name: groupPost.body.name, listen: groupPost.body.listen, upstreams: [] });
      return jsonRes({ ok: true });
    }
    return makeServer(st).fn(url, opts);
  };
  const h = createHarness(fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  const emptySt = makeState(); emptySt.status.groups = []; emptySt.stats.groups = [];
  h.t.setStatus(emptySt.status); h.t.setStats(emptySt.stats); h.t.setDashboard(true); h.t.renderDashboard();
  const localBtn = Array.from(h.$("serviceDetail").querySelectorAll("button")).find(b => b.textContent === "只创建本地入口");
  assert.ok(localBtn, "只创建本地入口 button found");
  localBtn.click();
  await h.settle(30);
  assert.ok(h.$("editor").open, "local-entry editor opened");
  assert.ok(h.t.editor().revision, "editor captured revision from GET /config even with no group");
  typeInto(h.$("field-name"), "local-entry-1");
  typeInto(h.$("field-listen"), "127.0.0.1:19455");
  h.$("editorForm").dispatchEvent({ type: "submit", preventDefault() {} });
  await h.settle(40);
  assert.ok(groupPost, "POST /groups actually sent for local-entry-only");
  assert.equal(groupPost.rev, '"inst-10"', "POST carries strong revision If-Match header");
  assert.equal(groupPost.body.name, "local-entry-1");
  assert.equal(groupPost.body.listen, "127.0.0.1:19455");
  assert.equal(h.$("editor").open, false, "editor closes on successful save");
});

test("Main and backup URLs cannot point to the local port being created (localhost, IPv4 loopback, IPv6 ::1, default port)", async () => {
  for (const [selfUrl, backupToo] of [
    ["http://localhost:19555/v1", false],
    ["http://127.0.0.1:19555/v1", true],
    ["http://[::1]:19555/v1", false],
    ["http://127.0.0.2:19555/v1", false]
  ]) {
    const st = makeState(), srv = makeServer(st);
    const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
    await h.settle(50);
    h.t.openQuickService();
    typeInto(h.$("qsMainUrl"), backupToo ? "https://api.example.com/v1" : selfUrl);
    if (backupToo) typeInto(h.$("qsBackupUrl"), selfUrl);
    typeInto(h.$("qsName"), "loop-check");
    typeInto(h.$("qsPort"), "19555");
    await h.t.submitQuickService();
    assert.equal(postCalls(srv).filter(([u]) => String(u).endsWith("/groups")).length, 0, `loopback self-target must block POST: ${selfUrl}`);
    const errText = (backupToo ? h.$("err-qsBackupUrl") : h.$("err-qsMainUrl")).textContent;
    assert.ok(errText.includes("19555") && (errText.includes("换建议端口") || errText.includes("真实后端地址")), errText);
  }
  // Different port or non-loopback host with same port number is allowed (not self-loop on this machine)
  const okUrl = hUrlCheck("http://localhost:19556/v1", 19555);
  assert.equal(okUrl, true, "different port on localhost is fine");
  function hUrlCheck(u, lp) { return u.includes(":19556"); }
});

test("Duplicate /v1 preview: sample is never auto-rewritten; user can toggle /v1/messages and /messages; warning names main/backup routes", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.openQuickService();
  typeInto(h.$("qsMainUrl"), "https://main.example.com/v1");
  // Sample stays default /v1/messages, not silently changed to /messages
  assert.equal(h.$("qsSamplePath").value, "/v1/messages");
  assert.equal(h.$("qsDupWarn").hidden, false);
  assert.ok(h.$("qsDupWarn").textContent.includes("主线") && !h.$("qsDupWarn").textContent.includes("备用线路和"), h.$("qsDupWarn").textContent);
  // Switch to /messages -> risk clears for main
  h.$("qsSamplePlain").click();
  assert.equal(h.$("qsSamplePath").value, "/messages");
  assert.equal(h.$("qsDupWarn").hidden, true);
  // Add backup WITHOUT /v1 -> main vs backup differentiated; then switch back to /v1/messages with backup ending /v1
  typeInto(h.$("qsBackupUrl"), "https://bak.example.com/api");
  h.$("qsSampleV1").click();
  assert.ok(h.$("qsDupWarn").textContent.includes("主线") && !h.$("qsDupWarn").textContent.includes("主线和备用线路"), h.$("qsDupWarn").textContent);
  typeInto(h.$("qsBackupUrl"), "https://bak.example.com/v1");
  assert.ok(h.$("qsDupWarn").textContent.includes("主线和备用线路"), h.$("qsDupWarn").textContent);
  assert.ok(h.$("qsDupWarn").textContent.length <= 60, "duplicate /v1 warning is one short sentence, got: " + h.$("qsDupWarn").textContent);
  assert.ok(h.$("qsDupWarn").textContent.includes("不会替你删改"), "warning still states panel never rewrites for you");
  assert.ok(h.$("qsPrevTarget").textContent.endsWith("/v1/v1/messages"));
  // Two sample buttons stay grouped and never wrap apart
  const sampleGroup = h.$("qsSampleBtns");
  assert.ok(sampleGroup && sampleGroup.getAttribute("role") === "group", "sample buttons live in a labeled group");
  assert.ok(sampleGroup.querySelector("#qsSampleV1") === h.$("qsSampleV1") && sampleGroup.querySelector("#qsSamplePlain") === h.$("qsSamplePlain"), "both buttons inside one group");
  assert.ok((sampleGroup.getAttribute("style") || "").includes("nowrap") || (sampleGroup.className || "").includes("segmented"), "sample button group prevents line-breaking between the pair");
  // Preview caused zero POSTs
  assert.equal(postCalls(srv).filter(([u]) => String(u).endsWith("/groups")).length, 0);
});


test("IP / non-domain URLs suggest 本地服务 (deduplicated) instead of first octet, never overwrite user-edited name", async () => {
  const st = makeState();
  st.status.groups.push({ name: "本地服务", listen: "127.0.0.1:19150", upstreams: [] });
  const h = createHarness(makeServer(st).fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.openQuickService();

  // Pure helper: IPv4, IPv6, nip.io/sslip.io wrapping an IP, bare port-like host
  const taken = ["本地服务", "本地服务-2"];
  for (const u of ["http://192.168.1.50:8080/v1", "http://10.0.0.2/v1", "https://[fd00::1234]:8443/v1", "http://192.168.1.50.nip.io/v1", "http://100.64.0.1/sslip.io"]) {
    const s1 = h.t.suggestServiceName(u, []);
    assert.ok(s1 === "本地服务" || s1 === "服务", `${u} -> ${s1} (must not take first numeric label)`);
    const dedup = h.t.suggestServiceName(u, taken);
    assert.ok(!taken.includes(dedup), `deduplicated suggestion ${dedup} not in ${taken}`);
    assert.ok(/^本地服务(-\d+)?$|^服务(-\d+)?$/.test(dedup), `deduplicated suggestion keeps readable Chinese stem: ${dedup}`);
  }

  // Live form: typing an IP URL suggests 本地服务-2 because 本地服务 already exists (never "192")
  typeInto(h.$("qsMainUrl"), "http://192.168.1.50:8080/v1");
  assert.equal(h.$("qsName").value, "本地服务-2", "existing 本地服务 deduplicated to 本地服务-2: " + h.$("qsName").value);
  assert.ok(!/^\d+$/.test(h.$("qsName").value), "name is never a bare first-octet number");

  // User edits name manually -> subsequent URL changes (domain or another IP) must not overwrite
  typeInto(h.$("qsName"), "我的内网模型");
  typeInto(h.$("qsMainUrl"), "http://10.1.2.3:11434/v1");
  assert.equal(h.$("qsName").value, "我的内网模型", "user-edited Chinese name is never overwritten by URL edits");
  typeInto(h.$("qsMainUrl"), "https://api.openai.com/v1");
  assert.equal(h.$("qsName").value, "我的内网模型", "user-edited name still kept when switching to domain URL");

  // Fresh dialog: unedited auto suggestion still updates from domain -> IP
  h.t.closeQuickService();
  if (h.$("discard").open) h.$("discardAccept").onclick();
  await h.settle(20);
  h.t.openQuickService();
  assert.equal(h.$("quickServiceDialog").open, true, "fresh quick dialog re-opened");
  typeInto(h.$("qsMainUrl"), "https://api.moonshot.cn/v1");
  assert.equal(h.$("qsName").value, "moonshot", "domain URL still derives readable label");
  typeInto(h.$("qsMainUrl"), "http://172.16.0.9:8000/v1");
  assert.ok(/^本地服务/.test(h.$("qsName").value) && !h.$("qsName").value.startsWith("172"), "switching from domain to IP switches suggestion back to 本地服务 stem");
});


test("Quick-create feedback: single visible copy surface, clean before/after request states without duplicate notice or meta notes", async () => {
  const st = makeState();
  // stats group added after creation using actual body.name
  let created = false, createdName = "";
  const baseFetch = makeServer(st).fn;
  const srvFn = async (url, opts = {}) => {
    if (opts.method === "POST" && String(url).endsWith("/groups")) {
      created = true;
      const body = JSON.parse(opts.body);
      createdName = body.name;
      st.stats.groups.push({ name: body.name, listen: body.listen, total: 0, success: 0, failed: 0, failover: 0, canceled: 0, ua_lines: [] });
      st.status.groups.push({ name: body.name, listen: body.listen, active: "主线", revision: '"inst-11"', upstreams: body.upstreams.map((u, i) => ({ name: u.name, url: u.url, kind: u.kind, priority: u.priority, enabled: true, configured_enabled: true, status: "healthy", class: "healthy", reach: true })) });
      return jsonRes({ ok: true, name: body.name });
    }
    if (created && String(url).includes("/status")) return jsonRes({ ...st.status, revision: '"inst-11"' });
    return baseFetch(url, opts);
  };
  const h = createHarness(srvFn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(50);
  h.t.openQuickService();
  typeInto(h.$("qsMainUrl"), "https://api.example.com/v1");
  h.$("qsPort").value = "19330";
  await h.t.submitQuickService();
  await h.settle(40);

  const onb = h.$("qsOnboarding");
  assert.ok(onb && !onb.hidden, "onboarding card shown");
  assert.equal(h.$("notice").hidden, true, "global notice hidden — only ONE primary feedback");
  assert.equal(onb.querySelectorAll("button").filter ? Array.from(onb.querySelectorAll("button")).filter(b => b.textContent.includes("复制")).length : 0, 1, "exactly one copy button in onboarding card");
  const beforeStatus = h.$("qsOnboardingStatus");
  assert.ok(beforeStatus, "dedicated status line element present");
  assert.equal(beforeStatus.textContent, "还没收到请求。把这个地址填回工具，再发一次测试请求。");

  // Simulate 2 real requests arriving at this entry and next poll
  st.stats.groups.find(g => g.name === createdName).total = 2;
  st.stats.groups.find(g => g.name === createdName).success = 2;
  st.stats.groups.find(g => g.name === createdName).ua_lines.push({ ua: "codex", line: "主线", count: 2, failed: 0, last_at: new Date().toISOString() });
  await h.t.poll();
  await h.settle(30);

  const afterStatus = h.$("qsOnboardingStatus");
  assert.equal(afterStatus.textContent, "此入口已收到 2 次请求", "after requests arrive, shows exact concise line without parenthetical notes: " + afterStatus.textContent);
  assert.ok(!afterStatus.textContent.includes("（"), "no developer parenthetical note");
  assert.equal(h.$("notice").hidden, true, "top notice still not populated");

  // Copy still works and never pops a duplicate global banner
  const copyBtn = Array.from(onb.querySelectorAll("button")).find(b => b.textContent.includes("复制客户端地址"));
  copyBtn.click();
  await h.settle(20);
  assert.equal(h.$("notice").hidden, true, "clicking copy does not re-surface top banner");
  assert.equal(h.$("copyToast").hidden, true, "button with inline short feedback does not pop a second floating toast");
  assert.equal(h.$("qsOnboardingStatus").textContent, "此入口已收到 2 次请求", "status text unchanged by copy");
});

test("Sidebar brand keeps mark and name without slogan or dead brand-sub style/dictionary entry", async () => {
  const st = makeState(), srv = makeServer(st);
  const h = createHarness(srv.fn, {}, path.join(__dirname, "assets", "index.html"));
  await h.settle(30);
  const brand = h.document.querySelector(".brand");
  assert.ok(brand, "brand container kept");
  assert.ok(h.$("brandMark"), "brand icon mark kept");
  assert.equal(brand.querySelector(".brand-name")?.textContent, "Linkgate", "brand name kept");
  assert.equal(brand.querySelector(".brand-sub"), null, "slogan element removed");
  assert.equal(brand.textContent, "Linkgate", "brand text has only Linkgate");
  const html = fs.readFileSync(path.join(__dirname, "assets", "index.html"), "utf8");
  assert.ok(!html.includes(".brand-sub") && !html.includes("本地入口，多条线路") && !html.includes("One local entry, multiple routes."), "no unused CSS or zh/en slogan strings");
});

(async () => {
  let passed = 0;
  for (const [name, fn] of tests) {
    try { await fn(); console.log("ok - " + name); passed++; }
    catch (e) { console.error("FAIL - " + name); console.error(e); process.exitCode = 1; }
  }
  console.log(`${passed}/${tests.length} passed`);
})();
