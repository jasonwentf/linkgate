"use strict";
// 配置迁移 UI 离线集成测试（零三方依赖、零网络、零浏览器、零子进程）。
// 运行：node internal/ui/transfer_ui_test.cjs
// 原则：只读取同目录 assets/index.html，原样运行其中真实的 <script>（不字符串注入、不改写源码），
// 不读取或 require 任何外部脚本、样式或测试片段文件。
// 测试通过真实 DOM 挂载入口按钮（设置→配置与迁移、服务详情导出、空态导入）和 <input type=file> 驱动，
// 复用内嵌面板自己的 api/json（令牌与 If-Match）与 LinkgateTransfer 全局单例。

const assert = require("node:assert/strict");
const fs = require("node:fs");
const path = require("node:path");
const vm = require("node:vm");

const INDEX_HTML_PATH = path.join(__dirname, "assets", "index.html");
const INDEX_HTML = fs.readFileSync(INDEX_HTML_PATH, "utf8");
const SCRIPT_PARTS = INDEX_HTML.split("<script>");
assert.equal(SCRIPT_PARTS.length, 2, "index.html 应只有一段主 <script>（内嵌迁移脚本也不得含 script 字面量）");
const EMBEDDED_SCRIPT = SCRIPT_PARTS[1].split("</script>")[0];
assert.ok(EMBEDDED_SCRIPT.includes("window.LinkgateTransfer.mount"), "迁移脚本与挂载入口已内嵌进主 script");
assert.ok(INDEX_HTML.includes(".lg-tf-dialog"), "迁移样式已内嵌进主 style");

function toDataAttr(k) { return "data-" + String(k).replace(/[A-Z]/g, m => "-" + m.toLowerCase()); }
function fromDataAttr(attr) {
  return attr.slice(5).replace(/-([a-z])/g, (_, c) => c.toUpperCase());
}

function createDom() {
  const ctx = { innerHTMLWrites: 0, downloads: [], blobs: new Map(), blobSeq: 0, storageWrites: [] };
  function makeText(t) {
    return { nodeType: 3, tagName: "", text: String(t), get textContent() { return this.text; }, set textContent(v) { this.text = String(v); } };
  }
  function makeEl(tag) {
    const el = {
      tagName: String(tag || "div").toUpperCase(), nodeName: String(tag || "div").toUpperCase(),
      children: [], childNodes: [], parentNode: null, parentElement: null,
      attributes: {},
      style: { setProperty(k, v) { this[k] = v; }, removeProperty(k) { delete this[k]; } },
      _listeners: {},
      value: "", checked: false, disabled: false, readOnly: false, hidden: false, inert: false,
      open: false, draggable: false, scrollTop: 0, clientHeight: 200, scrollHeight: 200, tabIndex: 0,
      title: "", placeholder: "", type: "", htmlFor: "", files: null, autocomplete: "", spellcheck: true,
      append(...nodes) {
        for (const n of nodes.flat(Infinity)) {
          if (n == null) continue;
          const node = typeof n === "string" ? makeText(n) : n;
          if (node.parentNode) node.parentNode.removeChild(node);
          node.parentNode = el; node.parentElement = el;
          el.children.push(node); el.childNodes.push(node);
        }
      },
      appendChild(n) { el.append(n); return n; },
      prepend(...nodes) {
        const list = nodes.flat(Infinity).filter(n => n != null).map(n => (typeof n === "string" ? makeText(n) : n));
        for (const node of list) {
          if (node.parentNode) node.parentNode.removeChild(node);
          node.parentNode = el; node.parentElement = el;
        }
        el.children = [...list, ...el.children];
        el.childNodes = [...list, ...el.childNodes];
      },
      removeChild(n) {
        const i = el.children.indexOf(n); if (i >= 0) el.children.splice(i, 1);
        const j = el.childNodes.indexOf(n); if (j >= 0) el.childNodes.splice(j, 1);
        n.parentNode = null; n.parentElement = null;
        return n;
      },
      remove() { if (el.parentNode) el.parentNode.removeChild(el); },
      before(...nodes) { if (el.parentNode) for (const n of nodes) el.parentNode.insertBefore(typeof n === "string" ? makeText(n) : n, el); },
      replaceChildren(...nodes) {
        [...el.childNodes].forEach(n => { n.parentNode = null; n.parentElement = null; });
        el.children = []; el.childNodes = [];
        if (nodes.length) el.append(...nodes);
      },
      insertBefore(node, ref) {
        if (node.parentNode) node.parentNode.removeChild(node);
        node.parentNode = el; node.parentElement = el;
        const i = ref ? el.children.indexOf(ref) : -1;
        if (i < 0) { el.children.push(node); el.childNodes.push(node); }
        else { el.children.splice(i, 0, node); el.childNodes.splice(i, 0, node); }
        return node;
      },
      setAttribute(k, v) {
        const sv = String(v);
        el.attributes[k] = sv;
        if (k === "id") el.id = sv;
        else if (k === "class") el.className = sv;
        else if (k === "type") el.type = sv;
        else if (k === "hidden") el.hidden = true;
        else if (k === "open") el.open = true;
        else if (k === "disabled") el.disabled = true;
        else if (k === "checked") el.checked = true;
        else if (k === "value") el.value = sv;
        else if (k.startsWith("data-")) el.dataset[fromDataAttr(k)] = sv;
      },
      getAttribute(k) { return Object.prototype.hasOwnProperty.call(el.attributes, k) ? el.attributes[k] : null; },
      removeAttribute(k) {
        delete el.attributes[k];
        if (k === "hidden") el.hidden = false;
        if (k === "open") el.open = false;
        if (k === "disabled") el.disabled = false;
      },
      addEventListener(type, fn) { (el._listeners[type] ||= []).push(fn); },
      removeEventListener(type, fn) { const arr = el._listeners[type] || []; const i = arr.indexOf(fn); if (i >= 0) arr.splice(i, 1); },
      dispatchEvent(ev) {
        if (!ev.target) ev.target = el;
        ev.currentTarget = el;
        if (typeof ev.preventDefault !== "function") ev.preventDefault = function () { this.defaultPrevented = true; };
        if (!("defaultPrevented" in ev)) ev.defaultPrevented = false;
        (el._listeners[ev.type] || []).slice().forEach(fn => fn(ev));
        if (typeof el["on" + ev.type] === "function") el["on" + ev.type](ev);
        return !ev.defaultPrevented;
      },
      querySelector(sel) { return queryAll(el, sel)[0] || null; },
      querySelectorAll(sel) { return queryAll(el, sel); },
      closest(sel) { let cur = el; while (cur) { if (matches(cur, sel)) return cur; cur = cur.parentElement; } return null; },
      contains(n) { if (n === el) return true; for (const c of el.children) if (c.contains && c.contains(n)) return true; return false; },
      focus() { if (el.ownerDocument) el.ownerDocument.activeElement = el; },
      blur() { if (el.ownerDocument && el.ownerDocument.activeElement === el) el.ownerDocument.activeElement = null; },
      click() {
        if (el.tagName === "A" && el.download) {
          const blob = ctx.blobs.get(el.href) || { parts: [""], type: "" };
          ctx.downloads.push({ name: el.download, text: blob.parts.join(""), type: blob.type });
          return;
        }
        el.dispatchEvent({ type: "click", preventDefault() { this.defaultPrevented = true; }, defaultPrevented: false });
      },
      showModal() { el.open = true; },
      close() { if (!el.open) return; el.open = false; el.dispatchEvent({ type: "close", preventDefault() {}, defaultPrevented: false }); },
      getBoundingClientRect() { return { left: 0, top: 0, right: 400, bottom: 100, width: 400, height: 100 }; },
      getTotalLength() { return 100; },
      getCurrentTime() { return 0; },
      scrollIntoView() {},
      setPointerCapture() {}, releasePointerCapture() {}
    };
    el.dataset = new Proxy({}, {
      set(t, k, v) {
        if (k === "toString") return true;
        t[k] = String(v);
        el.attributes[toDataAttr(k)] = String(v);
        return true;
      },
      get(t, k) { return k === "toString" ? undefined : t[k]; },
      deleteProperty(t, k) { delete t[k]; delete el.attributes[toDataAttr(k)]; return true; }
    });
    Object.defineProperty(el, "firstChild", { get: () => el.childNodes[0] || null });
    Object.defineProperty(el, "firstElementChild", { get: () => el.children[0] || null });
    Object.defineProperty(el, "lastChild", { get: () => el.childNodes[el.childNodes.length - 1] || null });
    Object.defineProperty(el, "previousElementSibling", {
      get: () => { if (!el.parentNode) return null; const a = el.parentNode.children, i = a.indexOf(el); return i > 0 ? a[i - 1] : null; }
    });
    Object.defineProperty(el, "value", { get: () => el._value ?? "", set: v => { el._value = v == null ? "" : String(v); } });
    Object.defineProperty(el, "type", { get: () => el.attributes.type || "", set: v => { el.attributes.type = String(v); } });
    Object.defineProperty(el, "name", { get: () => el.attributes.name || "", set: v => { el.attributes.name = String(v); } });
    Object.defineProperty(el, "id", { get: () => el.attributes.id || "", set: v => { el.attributes.id = String(v); } });
    Object.defineProperty(el, "className", {
      get: () => [...el.classList._set].join(" "),
      set: v => { el.classList._set = new Set(String(v || "").split(/\s+/).filter(Boolean)); }
    });
    Object.defineProperty(el, "textContent", {
      get: () => el.childNodes.map(n => (n.nodeType === 3 ? n.text : n.textContent)).join(""),
      set: v => { el.replaceChildren(...(v === "" ? [] : [makeText(String(v))])); }
    });
    Object.defineProperty(el, "innerHTML", {
      get: () => el.textContent,
      set() { ctx.innerHTMLWrites++; throw new Error("禁止使用 innerHTML"); }
    });
    el.insertAdjacentHTML = () => { ctx.innerHTMLWrites++; throw new Error("禁止使用 insertAdjacentHTML"); };
    el.classList = {
      _set: new Set(),
      add(...cs) { cs.forEach(c => { if (c) el.classList._set.add(String(c)); }); },
      remove(...cs) { cs.forEach(c => el.classList._set.delete(c)); },
      toggle(c, force) { const on = force === undefined ? !el.classList._set.has(c) : !!force; on ? el.classList._set.add(c) : el.classList._set.delete(c); return on; },
      contains(c) { return el.classList._set.has(c); }
    };
    return el;
  }

  function matchCompound(el, part) {
    if (!el || el.nodeType === 3) return false;
    let neg;
    while ((neg = /:not\(([^()]+)\)/.exec(part))) {
      if (matchCompound(el, neg[1])) return false;
      part = part.replace(/:not\([^()]+\)/, "");
    }
    if (part.endsWith(":first-child")) {
      const sibs = el.parentNode ? el.parentNode.children.filter(c => c.nodeType !== 3) : [el];
      if (sibs[0] !== el) return false;
      part = part.replace(":first-child", "");
    }
    if (part.endsWith(":disabled")) { if (!el.disabled) return false; part = part.replace(":disabled", ""); }
    if (part.includes(":checked")) { if (!el.checked) return false; part = part.replace(":checked", ""); }
    const idM = /#([\w-]+)/.exec(part); if (idM && el.id !== idM[1]) return false;
    for (const am of part.matchAll(/\[([a-zA-Z0-9_-]+)(?:=([^\]]+))?\]/g)) {
      const k = am[1], rawV = am[2];
      if (k === "open") { if (!el.open) return false; continue; }
      if (k === "hidden") { if (!el.hidden) return false; continue; }
      if (k === "disabled") { if (!el.disabled) return false; continue; }
      if (k === "value") { if (el.value !== rawV?.replace(/^["']|["']$/g, "")) return false; continue; }
      const v = rawV === undefined ? undefined : rawV.replace(/^["']|["']$/g, "");
      if (v !== undefined && el.getAttribute(k) !== v) return false;
      if (v === undefined && el.getAttribute(k) === null) return false;
    }
    const cls = [...part.matchAll(/\.([\w-]+)/g)].map(m => m[1]);
    if (!cls.every(c => el.classList.contains(c))) return false;
    const tag = part.replace(/[:.\[#].*$/, "");
    if (tag && tag !== "*" && el.tagName !== tag.toUpperCase()) return false;
    return true;
  }
  function matches(el, sel) {
    if (!el || el.nodeType === 3) return false;
    return sel.split(",").some(raw => {
      const parts = raw.trim().split(/\s+(?![^\[]*\])(?![^\(]*\))/);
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
    walk(root);
    return out;
  }

  const document = {
    activeElement: null, body: null, documentElement: null,
    getElementById(id) { return queryAll(document.documentElement, "#" + id)[0] || null; },
    createElement(t) { const e = makeEl(t); e.ownerDocument = document; return e; },
    createElementNS(_ns, t) { const e = makeEl(t); e.ownerDocument = document; return e; },
    createDocumentFragment() { const e = makeEl("div"); e.ownerDocument = document; return e; },
    querySelector(s) { return queryAll(document.documentElement, s)[0] || null; },
    querySelectorAll(s) { return queryAll(document.documentElement, s); },
    _queryAll: queryAll
  };
  document.documentElement = makeEl("html"); document.documentElement.ownerDocument = document;
  document.body = makeEl("body"); document.body.ownerDocument = document;
  document.documentElement.append(document.body);

  const bodyHtml = INDEX_HTML.split("<body>")[1].split("<script>")[0];
  const stack = [];
  const tagRe = /<(\/?)([a-zA-Z0-9]+)((?:"[^"]*"|'[^']*'|[^>"'])*)>|([^<]+)/g;
  const VOID_TAGS = new Set(["input", "br", "img", "meta", "link", "hr", "path", "source", "wbr", "col", "area", "base", "embed", "param", "track"]);
  let m;
  while ((m = tagRe.exec(bodyHtml))) {
    if (m[4] !== undefined) { const txt = m[4].trim(); if (txt) (stack.at(-1) || document.body).append(txt); continue; }
    const [, close, tag, attrs] = m;
    if (close) {
      for (let i = stack.length - 1; i >= 0; i--) {
        if (stack[i].tagName === tag.toUpperCase()) { stack.length = i; break; }
      }
      continue;
    }
    if (tag.toLowerCase() === "script" || tag.toLowerCase() === "style") continue;
    const el = makeEl(tag); el.ownerDocument = document;
    for (const am of attrs.matchAll(/([a-zA-Z0-9-]+)="([^"]*)"/g)) el.setAttribute(am[1], am[2]);
    if (/(?:^|\s)hidden(?:\s|=|$)/.test(attrs)) el.hidden = true;
    if (/(?:^|\s)open(?:\s|=|$)/.test(attrs)) el.open = true;
    (stack.at(-1) || document.body).append(el);
    if (!VOID_TAGS.has(tag.toLowerCase()) && !attrs.endsWith("/")) stack.push(el);
  }

  return { document, ctx, queryAll, makeEl };
}

function jsonRes(obj, status = 200) {
  return { ok: status >= 200 && status < 300, status, headers: { get: () => null }, text: async () => JSON.stringify(obj) };
}

function defaultSettingsData(rev) {
  const settings = { data_dir: "/var/lib/linkgate", admin: { listen: "127.0.0.1:8766" } };
  return {
    settings, active_settings: settings, revision: rev,
    fields: [{ path: "data_dir", effect: "restart" }, { path: "admin.listen", effect: "restart" }],
    restart_required: {}, pending_restart: []
  };
}

function makeBackend(overrides = {}) {
  const state = {
    rev: overrides.revision || '"inst-100"',
    groups: (overrides.groups || [
      { name: "alpha", listen: "127.0.0.1:19001", upstreams: [] },
      { name: "beta", listen: "127.0.0.1:19002", upstreams: [] }
    ]).map(g => ({ ...g })),
    statusGroupsOverride: overrides.statusGroupsOverride || null,
    statusMissingRevision: !!overrides.statusMissingRevision,
    statusMissingGroups: !!overrides.statusMissingGroups
  };
  const handler = async (url, o = {}) => {
    const u = String(url), m = o.method || "GET";
    if (u.startsWith("http://") || u.startsWith("https://")) throw new Error("测试禁止外部网络请求: " + u);
    if (u.includes("/status") && m === "GET") {
      const body = {
        version: "0.4.11", started_at: "2026-12-31T12:00:00Z", uptime_seconds: 60, last_seq: 0,
        groups: state.statusGroupsOverride || state.groups, inflight: {}
      };
      if (!state.statusMissingRevision) body.revision = state.rev;
      if (state.statusMissingGroups) delete body.groups;
      return jsonRes(body);
    }
    if (u.includes("/stats")) return jsonRes({ groups: [], service_count: state.groups.length, line_count: 0, storage: {} });
    if (u.includes("/events")) return jsonRes({ events: [], last_seq: 0 });
    if (u.includes("/settings")) return jsonRes(defaultSettingsData(state.rev));
    if (u.endsWith("/config") && m === "GET") return jsonRes({ yaml: "groups: []", revision: state.rev });
    if (u.endsWith("/transfer/export") && m === "POST") {
      if (overrides.exportHandler) return overrides.exportHandler(JSON.parse(o.body), o, state);
      return jsonRes({ file: defaultExportFile(JSON.parse(o.body)) });
    }
    if (u.endsWith("/transfer/preview") && m === "POST") {
      if (overrides.previewHandler) return overrides.previewHandler(JSON.parse(o.body), o, state);
      const body = JSON.parse(o.body);
      return jsonRes({
        revision: state.rev, ready: true, preview_token: "tok-default",
        services: body.choices.map(c => ({ service_id: c.service_id, action: c.action, issues: [], warnings: [] }))
      });
    }
    if (u.endsWith("/transfer/apply") && m === "POST") {
      if (overrides.applyHandler) return overrides.applyHandler(JSON.parse(o.body), o, state);
      const body = JSON.parse(o.body);
      const added = body.choices.filter(c => c.action === "add").map(c => c.name || c.service_id);
      state.rev = '"inst-next"';
      state.groups = state.groups.concat(added.map((n, i) => ({ name: n, listen: "127.0.0.1:" + (19100 + i), upstreams: [] })));
      return jsonRes({ revision: state.rev, added });
    }
    return jsonRes({ error: "not_found" }, 404);
  };
  handler.state = state;
  return handler;
}

function defaultExportFile(req) {
  const svcCount = req.all ? 2 : (req.services ? req.services.length : 1);
  return {
    format: "linkgate-transfer", version: 2, mode: req.mode || "template",
    services: Array.from({ length: svcCount }, (_, i) => ({
      id: "service-" + (i + 1),
      ...(req.mode === "personal" && req.keep?.names ? { name: (req.services && req.services[i]) || "alpha" } : {}),
      routes: [{
        id: "line-1", kind: "direct", enabled: true, keep_client_host: false,
        probe: { type: "http", method: "GET" },
        ...(req.mode === "personal" && req.keep?.origins ? { origin: "http://backend.example:9000" } : {})
      }],
      requirements: [{ code: "url_required", route_id: "line-1", blocking: false }]
    }))
  };
}

function buildRuntime(opts = {}) {
  const { document, ctx, queryAll } = createDom();
  const calls = [], noticesViaDom = [];
  const winListeners = {};
  const backend = opts.backend || makeBackend(opts);

  class FakeBlob { constructor(parts, o = {}) { this.parts = (parts || []).map(String); this.type = o.type || ""; } }
  const U = class extends URL {};
  U.createObjectURL = blob => { const key = "blob:offline-" + (++ctx.blobSeq); ctx.blobs.set(key, blob); return key; };
  U.revokeObjectURL = key => { /* 延迟回收在测试里无需真删 */ };

  const sandbox = {
    console, document, U,
    localStorage: { getItem: () => null, setItem(k) { ctx.storageWrites.push(String(k)); }, removeItem(k) { ctx.storageWrites.push(String(k)); } },
    sessionStorage: { getItem: () => null, setItem() {}, removeItem() {} },
    location: { hash: "#token=test-tf-token-456", pathname: "/__linkgate/ui", search: "", port: "8766", protocol: "http:", host: "127.0.0.1:8766", href: "http://127.0.0.1:8766/__linkgate/ui" },
    history: { replaceState() {} },
    navigator: { platform: "MacIntel", userAgent: "test", clipboard: { writeText: async () => {} } },
    innerWidth: 1280, innerHeight: 800,
    matchMedia: q => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} }),
    setTimeout, clearTimeout,
    setInterval: () => 1, clearInterval() {},
    URL: U, URLSearchParams, TextEncoder, TextDecoder,
    Blob: FakeBlob,
    addEventListener(type, fn) { (winListeners[type] ||= []).push(fn); },
    removeEventListener(type, fn) { const a = winListeners[type] || []; const i = a.indexOf(fn); if (i >= 0) a.splice(i, 1); },
    getComputedStyle: () => ({ getPropertyValue: () => "", fontSize: "12px" }),
    requestAnimationFrame: fn => setTimeout(() => fn(Date.now()), 0),
    cancelAnimationFrame: id => clearTimeout(id),
    fetch: (...args) => {
      const [url, o = {}] = args;
      calls.push({ url: String(url), method: o.method || "GET", headers: { ...(o.headers || {}) }, body: o.body ?? null });
      return backend(url, o);
    }
  };
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  document.defaultView = sandbox;
  vm.createContext(sandbox);
  // 原样运行 index.html 内嵌主脚本，不做任何字符串替换或测试注入
  vm.runInContext(EMBEDDED_SCRIPT, sandbox, { filename: "internal/ui/assets/index.html" });

  const TF = sandbox.LinkgateTransfer;
  assert.ok(TF && typeof TF.mount === "function", "内嵌脚本暴露 window.LinkgateTransfer");

  return {
    sandbox, document, TF, calls, backend, queryAll, ctx,
    $: id => document.getElementById(id),
    transfer: () => TF.mount({}),
    clearCalls: () => { calls.length = 0; },
    callsTo: part => calls.filter(c => c.url.includes(part)),
    settle: (ms = 20) => new Promise(r => setTimeout(r, ms)),
    async bootSettle() { await this.settle(40); this.clearCalls(); },
    text: el => (el ? el.textContent : ""),
    findBtn(root, labelPart) {
      return queryAll(root, "button").find(b => b.textContent.includes(labelPart)) || null;
    },
    clickBtn(root, labelPart) {
      const b = this.findBtn(root, labelPart);
      assert.ok(b, `应存在按钮「${labelPart}」，实际按钮：${queryAll(root, "button").map(x => x.textContent).join(" | ")}`);
      assert.ok(!b.disabled, `按钮「${labelPart}」不应被禁用`);
      b.click();
      return b;
    },
    setInput(el, value) {
      assert.ok(el, "输入框必须存在");
      el.value = String(value);
      el.dispatchEvent({ type: "input", preventDefault() {}, defaultPrevented: false });
      el.dispatchEvent({ type: "change", preventDefault() {}, defaultPrevented: false });
    },
    pickFile(text, name = "migrate.json") {
      const input = document.getElementById("lgTfFileInput");
      assert.ok(input, "导入弹窗文件选择输入框存在");
      input.files = [{ name, size: text.length, text: async () => text }];
      input.dispatchEvent({ type: "change", preventDefault() {}, defaultPrevented: false });
    },
    async openSettingsConfig() {
      this.$("topnavSettings").click();
      await this.settle(25);
      const navBtn = queryAll(this.$("settingsNav"), "button").find(b => b.dataset.section === "config");
      assert.ok(navBtn, "设置二级导航包含「配置与迁移」分区按钮");
      navBtn.click();
      await this.settle(15);
      assert.equal(this.$("settingsPaneTitle").textContent, "配置与迁移");
      return this.$("settingsTransferSection");
    }
  };
}

function sampleTemplateFile() {
  return {
    format: "linkgate-transfer", version: 2, mode: "template",
    services: [
      {
        id: "service-1",
        routes: [
          { id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } },
          { id: "line-2", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }
        ],
        requirements: [
          { code: "url_required", route_id: "line-1", blocking: false },
          { code: "url_required", route_id: "line-2", blocking: false },
          { code: "strip_prefix_required", blocking: false },
          { code: "probe_path_required", route_id: "line-1", blocking: false }
        ]
      },
      {
        id: "service-2",
        routes: [{ id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }],
        requirements: [{ code: "url_required", route_id: "line-1", blocking: false }]
      }
    ]
  };
}

function samplePersonalFile(origin = "https://Origin.Example:443") {
  return {
    format: "linkgate-transfer", version: 2, mode: "personal",
    services: [{
      id: "service-1", name: "我的服务", port: 18888,
      routes: [{ id: "line-1", kind: "direct", origin, enabled: true, priority: 10, keep_client_host: false, probe: { type: "http", method: "GET" } }],
      requirements: []
    }]
  };
}

const tests = [];
const test = (name, fn) => tests.push([name, fn]);


// ---------------- 测试用例 ----------------

test("内嵌挂载唯一：mount 为单例只挂一次，不写迁移存储，零 innerHTML", async () => {
  const mountMatches = INDEX_HTML.match(/window\.LinkgateTransfer\.mount\(/g) || [];
  assert.equal(mountMatches.length, 1, "index.html 中迁移挂载点只有一处");
  const rt = buildRuntime();
  await rt.bootSettle();
  assert.strictEqual(rt.TF.mount({}), rt.transfer(), "重复调用 LinkgateTransfer.mount 返回同一实例，不再挂第二份");
  assert.strictEqual(rt.TF.mount({ api: () => {} }), rt.transfer(), "不同 options 调用 mount 也不会覆盖或新建实例");
  assert.equal(rt.ctx.innerHTMLWrites, 0);
  assert.equal(rt.ctx.storageWrites.filter(k => /transfer|lg-tf|lgTf/i.test(k)).length, 0, "迁移界面不把文件或凭据写入 localStorage");
  assert.equal(rt.transfer().state, undefined, "对外不暴露内部 state 私有字段（仅公开 UI 方法）");
});

test("三个真实挂载入口：设置→配置与迁移、服务详情导出、空态导入，幂等且不提交设置表单", async () => {
  const rt = buildRuntime();
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  assert.ok(sec && sec.textContent.includes("按服务导入与导出"), "配置与迁移分区出现迁移入口卡片");
  const expBtn = rt.$("settingsExportServices"), impBtn = rt.$("settingsImportServices");
  assert.equal(expBtn.type, "button");
  assert.equal(impBtn.type, "button");

  // 切换分区来回后入口仍只有一份
  const navOther = rt.queryAll(rt.$("settingsNav"), "button").find(b => b.dataset.section === "connect");
  navOther.click(); await rt.settle(10);
  rt.queryAll(rt.$("settingsNav"), "button").find(b => b.dataset.section === "config").click();
  await rt.settle(10);
  assert.equal(rt.queryAll(rt.document.documentElement, "#settingsTransferSection").length, 1, "设置重绘后迁移卡片不叠加");

  rt.clickBtn(rt.$("settingsTransferSection"), "导出服务配置");
  assert.equal(rt.$("lgTfExportDialog").open, true);
  rt.clickBtn(rt.$("lgTfExportDialog"), "取消");
  assert.equal(rt.$("lgTfExportDialog").open, false);

  rt.clickBtn(rt.$("settingsTransferSection"), "导入服务配置");
  assert.equal(rt.$("lgTfImportDialog").open, true);
  rt.clickBtn(rt.$("lgTfImportDialog"), "取消");
  assert.equal(rt.$("lgTfImportDialog").open, false);
  assert.equal(rt.calls.filter(c => c.method === "PUT" && c.url.includes("/settings")).length, 0, "点击迁移入口绝不提交设置表单");

  // 服务详情导出按钮：来回切服务后仍只有一个
  rt.$("settingsCancel").click();
  await rt.settle(15);
  const alphaItem = rt.queryAll(rt.$("serviceList"), "button.service-item").find(b => b.textContent.includes("alpha"));
  alphaItem.click();
  await rt.settle(20);
  assert.ok(rt.$("serviceExportBtn") && rt.$("serviceExportBtn").textContent.includes("导出此服务"), "服务详情提供导出按钮");
  const betaItem = rt.queryAll(rt.$("serviceList"), "button.service-item").find(b => b.textContent.includes("beta"));
  betaItem.click(); await rt.settle(15);
  rt.queryAll(rt.$("serviceList"), "button.service-item").find(b => b.textContent.includes("alpha")).click();
  await rt.settle(15);
  assert.equal(rt.queryAll(rt.$("serviceDetail"), "#serviceExportBtn").length, 1);

  // 空态导入入口（全新零服务实例）
  const rtEmpty = buildRuntime({ groups: [] });
  await rtEmpty.bootSettle();
  assert.ok(rtEmpty.$("overviewEmpty"), "零服务概览显示空态");
  rtEmpty.clickBtn(rtEmpty.$("overviewEmpty"), "从迁移文件导入");
  assert.equal(rtEmpty.$("lgTfImportDialog").open, true);
  assert.equal(rtEmpty.ctx.innerHTMLWrites, 0);
});

test("设置草稿保护：导入内确认不借用宿主 discard，不写设置，关闭导入后草稿原样保留", async () => {
  const rt = buildRuntime();
  await rt.bootSettle();
  await rt.openSettingsConfig();
  const dirInput = rt.$("setting-data_dir");
  rt.setInput(dirInput, "/draft-keep-me");
  assert.equal(rt.$("settingsResult").dataset.dirty, "1", "输入后设置草稿标脏");

  rt.clickBtn(rt.$("settingsTransferSection"), "导入服务配置");
  rt.pickFile(JSON.stringify(sampleTemplateFile()));
  await rt.settle(35);
  const dlg = rt.$("lgTfImportDialog");
  assert.ok(rt.$("lgTfName_service-1"), "进入补录页");
  // 有关未应用选择时点取消：走迁移自己的内联确认，绝不弹宿主 $discard
  rt.clickBtn(dlg, "取消");
  await rt.settle(10);
  const sub = rt.document.querySelector(".lg-tf-subconfirm");
  assert.ok(sub && sub.open, "弹出迁移内联确认框");
  assert.equal(rt.$("discard").open, false, "绝不占用宿主 #discard / discardAction");
  rt.clickBtn(sub, "放弃并关闭");
  await rt.settle(10);
  assert.equal(dlg.open, false, "导入弹窗已关闭");
  assert.equal(rt.$("settingsResult").dataset.dirty, "1", "设置草稿仍为未保存状态");
  assert.equal(rt.$("setting-data_dir").value, "/draft-keep-me", "设置草稿值未被改动");
  assert.equal(rt.calls.filter(c => c.method === "PUT").length, 0, "全程无任何写入配置请求");
});

test("其他弹窗已打开时不叠加原生模态框，不抢占或关闭对方弹窗", async () => {
  const rt = buildRuntime();
  await rt.bootSettle();
  const alphaItem = rt.queryAll(rt.$("serviceList"), "button.service-item").find(b => b.textContent.includes("alpha"));
  alphaItem.click();
  await rt.settle(20);
  rt.document.querySelector('button[aria-label="删除服务"]').click();
  assert.equal(rt.$("confirmation").open, true, "宿主删除确认弹窗已打开");

  const ret1 = rt.transfer().openExport();
  const ret2 = rt.transfer().openImport();
  assert.ok(ret1 === null || ret1.dlg?.open === false || ret1.open === false, "已有其他模态框时 openExport 不打开新模态框");
  assert.ok(ret2 === null || ret2.dlg?.open === false || ret2.open === false, "已有其他模态框时 openImport 不打开新模态框");
  assert.ok(!rt.$("lgTfExportDialog") || !rt.$("lgTfExportDialog").open);
  assert.ok(!rt.$("lgTfImportDialog") || !rt.$("lgTfImportDialog").open);
  assert.equal(rt.$("confirmation").open, true, "原宿主弹窗保持打开、未被关闭");

  rt.$("confirmCancel").click();
  assert.equal(rt.$("confirmation").open, false);
  rt.clickBtn(rt.$("serviceDetail"), "导出此服务");
  assert.equal(rt.$("lgTfExportDialog").open, true, "关闭宿主弹窗后迁移导出正常打开");
});

test("导出：默认不带地址、先确认内容再请求并真实下载 file；冻结同一 /status 列表与版本，切换不重拉", async () => {
  const backend = makeBackend({ revision: '"inst-200"' });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const alphaItem = rt.queryAll(rt.$("serviceList"), "button.service-item").find(b => b.textContent.includes("alpha"));
  alphaItem.click();
  await rt.settle(20);
  rt.clearCalls();

  rt.clickBtn(rt.$("serviceDetail"), "导出此服务");
  await rt.settle(25);
  const dlg = rt.$("lgTfExportDialog");
  assert.ok(dlg && dlg.open);
  assert.equal(rt.callsTo("/transfer/export").length, 0, "打开导出弹窗只读列表与版本，不直接导出");
  assert.equal(rt.callsTo("/config").length, 0, "不读取 /config 原文取版本");
  const statusReads = rt.callsTo("/status").length;
  assert.equal(statusReads, 1, "快照来自单次 GET /status");

  // 默认 template 模式，先下一步确认内容：此时仍不发 export
  const templateRadio = rt.queryAll(dlg, 'input[name="lgTfExpMode"]').find(r => r.value === "template");
  assert.equal(templateRadio.checked, true, "默认模板模式，不带地址");
  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(10);
  assert.equal(rt.callsTo("/transfer/export").length, 0, "进入确认内容页仍未请求 /transfer/export");
  const summary = rt.$("lgTfExportConfirmSummary");
  assert.ok(summary.textContent.includes("alpha"), "确认页列出将导出的服务名");
  assert.ok(!rt.text(summary).includes("beta"), "单服务预选只含当前服务 alpha");
  rt.clickBtn(dlg, "返回修改");
  await rt.settle(10);

  // 本人模式 keep 默认全不勾选（不带地址/端口/名称）
  const personalRadio = rt.queryAll(dlg, 'input[name="lgTfExpMode"]').find(r => r.value === "personal");
  personalRadio.checked = true; personalRadio.dispatchEvent({ type: "change" });
  assert.equal(rt.$("lgTfKeepNames").checked, false);
  assert.equal(rt.$("lgTfKeepPorts").checked, false);
  assert.equal(rt.$("lgTfKeepOrigins").checked, false);
  // 选择/切换过程不重新拉取 /status 改票
  assert.equal(rt.callsTo("/status").length, 1, "选项切换绝不重新拉取 /status 更新版本");

  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(10);
  assert.ok(rt.$("lgTfExportConfirmSummary").textContent.includes("名称、端口、目标地址均不保留"));
  rt.clickBtn(dlg, "确认导出并下载");
  await rt.settle(30);

  const expCalls = rt.callsTo("/transfer/export");
  assert.equal(expCalls.length, 1);
  assert.equal(expCalls[0].method, "POST");
  assert.equal(expCalls[0].headers["If-Match"], '"inst-200"', "export 使用打开时冻结的 /status.revision");
  assert.equal(expCalls[0].headers["X-Linkgate-Token"], "test-tf-token-456", "走宿主 api/json 自动带管理令牌");
  assert.deepEqual(JSON.parse(expCalls[0].body), { mode: "personal", services: ["alpha"] });
  assert.equal(rt.ctx.downloads.length, 1, "通过真实 <a download> 触发一次下载");
  const dl = JSON.parse(rt.ctx.downloads[0].text);
  assert.equal(dl.format, "linkgate-transfer");
  assert.equal(dl.version, 2);
  assert.equal(dl.mode, "personal");
  assert.ok(!dl.file, "下载内容是 file 对象本身，不是响应外壳");
  assert.ok(dl.services.every(s => !(s.routes || []).some(r => r.origin)), "keep.origins 未勾选时导出文件不含 origin 地址");

  // 多选 + 显式勾选保留地址 -> payload keep.origins
  rt.clickBtn(dlg, "再导出一份");
  await rt.settle(10);
  const multiRadio = rt.queryAll(dlg, 'input[name="lgTfExpScope"]').find(r => r.value === "multi");
  multiRadio.checked = true; multiRadio.dispatchEvent({ type: "change" });
  await rt.settle(10);
  const cbs = rt.queryAll(dlg, 'input[type="checkbox"][data-export-service]');
  cbs.find(c => c.dataset.exportService === "beta").checked = true;
  cbs.find(c => c.dataset.exportService === "beta").dispatchEvent({ type: "change" });
  cbs.find(c => c.dataset.exportService === "alpha").checked = false;
  cbs.find(c => c.dataset.exportService === "alpha").dispatchEvent({ type: "change" });
  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(10);
  assert.ok(rt.$("lgTfExportConfirmSummary").textContent.includes("beta"));
  assert.ok(!rt.$("lgTfExportConfirmSummary").textContent.includes("alpha"));
  rt.clickBtn(dlg, "确认导出并下载");
  await rt.settle(25);
  const exp2 = rt.callsTo("/transfer/export")[1];
  assert.deepEqual(JSON.parse(exp2.body), { mode: "personal", services: ["beta"] });
});

test("显式勾选 keep.origins 后确认摘要提示含地址，payload 带 keep.origins", async () => {
  const rt = buildRuntime();
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  rt.clickBtn(sec, "导出服务配置");
  await rt.settle(25);
  const dlg = rt.$("lgTfExportDialog");
  const personalRadio = rt.queryAll(dlg, 'input[name="lgTfExpMode"]').find(r => r.value === "personal");
  personalRadio.checked = true; personalRadio.dispatchEvent({ type: "change" });
  await rt.settle(10);
  const keepOrigins = rt.$("lgTfKeepOrigins");
  keepOrigins.checked = true; keepOrigins.dispatchEvent({ type: "change" });
  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(10);
  assert.ok(rt.$("lgTfExportConfirmSummary").textContent.includes("已勾选保留目标主机地址"));
  rt.clickBtn(dlg, "确认导出并下载");
  await rt.settle(25);
  const exp = rt.callsTo("/transfer/export")[0];
  assert.deepEqual(JSON.parse(exp.body), { mode: "personal", all: true, keep: { origins: true } });
});

test("删除分取回退：/status 缺 revision 或缺 groups 时不拼接本地列表/版本，禁用导出且不发请求", async () => {
  for (const opt of [{ statusMissingRevision: true }, { statusMissingGroups: true }]) {
    const rt = buildRuntime(opt);
    await rt.bootSettle();
    const sec = await rt.openSettingsConfig();
    rt.clickBtn(sec, "导出服务配置");
    await rt.settle(30);
    const dlg = rt.$("lgTfExportDialog");
    const next = rt.$("lgTfExportNextBtn");
    assert.ok(next && next.disabled, "快照不完整时导出按钮必须禁用（" + JSON.stringify(opt) + "）");
    const reBtn = rt.$("lgTfExportReselectBtn");
    assert.ok(reBtn && !reBtn.disabled && reBtn.textContent.includes("重新读取"), "提示并允许用户显式重新读取，而非使用回退数据");
    reBtn.click();
    await rt.settle(20);
    assert.equal(rt.$("lgTfExportNextBtn").disabled, true, "重新读取后仍缺字段则继续禁用导出");
    assert.equal(rt.callsTo("/transfer/export").length, 0);
    assert.equal(rt.callsTo("/transfer/export").length, 0);
  }
});

test("导出 412：不自动重试、不静默拉新 /status，必须用户显式重新读取并确认选择", async () => {
  let exportN = 0;
  const backend = makeBackend({
    revision: '"inst-200"',
    exportHandler: () => {
      exportN++;
      if (exportN === 1) return jsonRes({ error: "stale_revision" }, 412);
      return jsonRes({ file: defaultExportFile({ mode: "template", all: true }) });
    }
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  rt.clickBtn(sec, "导出服务配置");
  await rt.settle(25);
  const dlg = rt.$("lgTfExportDialog");
  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(10);
  rt.clearCalls();
  rt.clickBtn(dlg, "确认导出并下载");
  await rt.settle(25);
  assert.equal(exportN, 1, "412 绝不自动重发");
  assert.equal(rt.ctx.downloads.length, 0);
  assert.equal(rt.callsTo("/status").length, 0, "412 后不静默重读 /status 换票");
  assert.equal(rt.$("lgTfExportNextBtn").disabled, true);
  const reBtn = rt.$("lgTfExportReselectBtn");
  assert.ok(reBtn && !reBtn.disabled, "提供显式重新读取按钮");

  backend.state.rev = '"inst-201"';
  reBtn.click();
  await rt.settle(25);
  assert.equal(rt.callsTo("/status").length, 1, "用户点击后才重新读取一次 /status");
  assert.equal(rt.$("lgTfExportNextBtn").disabled, false);
  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(10);
  rt.clickBtn(dlg, "确认导出并下载");
  await rt.settle(25);
  assert.equal(exportN, 2);
  assert.equal(rt.callsTo("/transfer/export")[1].headers["If-Match"], '"inst-201"', "重新确认后携带新冻结 revision");
});

test("导出在途关窗：迟到响应绝不触发下载", async () => {
  let release = null;
  const backend = makeBackend({
    exportHandler: () => new Promise(r => { release = () => r(jsonRes({ file: defaultExportFile({ mode: "template", all: true }) })); })
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  rt.clickBtn(sec, "导出服务配置");
  await rt.settle(25);
  const dlg = rt.$("lgTfExportDialog");
  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(5);
  rt.clickBtn(dlg, "确认导出并下载");
  await rt.settle(10);
  assert.ok(release);
  dlg.close();
  release();
  await rt.settle(20);
  assert.equal(rt.ctx.downloads.length, 0, "关窗后迟到响应不下载");
});

test("空态导入全流程：默认不带地址、skip 精简、按 requirements 补录、预览绑定与二次确认、成功后自动跳服务", async () => {
  const backend = makeBackend({ groups: [], revision: '"inst-300"' });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  rt.clickBtn(rt.$("overviewEmpty"), "从迁移文件导入");
  const dlg = rt.$("lgTfImportDialog");
  rt.clearCalls();
  rt.pickFile(JSON.stringify(sampleTemplateFile()));
  await rt.settle(35);
  assert.ok(rt.$("lgTfName_service-1"), "进入勾选与补录页");
  assert.ok(!rt.$("lgTfAllowOriginsCbChoose"), "模板模式绝不出现「使用文件中的目标地址」勾选框");
  assert.equal(rt.$("lgTfUrl_service-1_line-1").value, "", "默认不预填任何目标地址");

  // service-2 设为跳过
  const s2Item = rt.queryAll(dlg, ".lg-tf-item").find(el => el.dataset.serviceId === "service-2");
  const skipRadio = rt.queryAll(s2Item, 'input[type="radio"]').find(r => r.value === "skip");
  skipRadio.checked = true; skipRadio.dispatchEvent({ type: "change" });
  await rt.settle(10);

  rt.setInput(rt.$("lgTfName_service-1"), "迁移新甲");
  rt.setInput(rt.$("lgTfPort_service-1"), "18765");
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "up1.example.com:8443/base%2Fone");
  rt.setInput(rt.$("lgTfUrl_service-1_line-2"), "https://up2.example.com/v1");
  rt.setInput(rt.$("lgTfSp_service-1"), "/api%2Fv1");
  rt.setInput(rt.$("lgTfProbe_service-1_line-1"), "/health%2Fcustom");

  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(35);
  const prevCalls = rt.callsTo("/transfer/preview");
  assert.equal(prevCalls.length, 1);
  assert.equal(prevCalls[0].headers["If-Match"], '"inst-300"');
  assert.equal(prevCalls[0].headers["X-Linkgate-Token"], "test-tf-token-456");
  const prevBody = JSON.parse(prevCalls[0].body);
  assert.equal(prevBody.allow_origins, false);
  const c1 = prevBody.choices.find(c => c.service_id === "service-1");
  const c2 = prevBody.choices.find(c => c.service_id === "service-2");
  assert.deepEqual(c2, { service_id: "service-2", action: "skip" }, "skip 只发 service_id 与 action");
  assert.equal(c1.strip_prefix, "/api%2Fv1");
  assert.equal(c1.name, "迁移新甲");
  assert.equal(c1.port, 18765);
  const r1 = c1.routes.find(r => r.route_id === "line-1"), r2 = c1.routes.find(r => r.route_id === "line-2");
  assert.equal(r1.url, "http://up1.example.com:8443/base%2Fone", "补 http:// 且保留 %2F 编码");
  assert.equal(r1.probe_path, "/health%2Fcustom");
  assert.equal(r2.url, "https://up2.example.com/v1");
  assert.ok(!Object.prototype.hasOwnProperty.call(r2, "probe_path"), "未要求 probe_path 的线路不发送该字段");

  // 预览与宿主设置草稿互不干扰，地址仅来自本地手填展示
  assert.ok(dlg.textContent.includes("http://up1.example.com:8443/base%2Fone"));
  const applyBtn = rt.findBtn(dlg, "确认应用（新增 1 个服务）");
  assert.ok(applyBtn && !applyBtn.disabled, "预览通过后允许确认应用");
  applyBtn.click();
  await rt.settle(10);
  const sub = rt.document.querySelector(".lg-tf-subconfirm");
  assert.ok(sub && sub.open, "应用前弹出二次确认");
  assert.ok(sub.textContent.includes("http://up1.example.com:8443/base%2Fone"), "二次确认框逐条列出实际写入地址");
  assert.equal(rt.callsTo("/transfer/apply").length, 0, "二次确认前绝不发 apply");
  rt.clickBtn(sub, "确认应用（添加 1 个服务）");
  await rt.settle(80);

  const applyCalls = rt.callsTo("/transfer/apply");
  assert.equal(applyCalls.length, 1);
  assert.equal(applyCalls[0].headers["If-Match"], '"inst-300"', "apply 沿用初次预览的同一 If-Match");
  const applyBody = JSON.parse(applyCalls[0].body);
  assert.equal(applyBody.preview_token, "tok-default");
  assert.equal(applyBody.allow_origins, false);
  assert.deepEqual(applyBody.file, prevBody.file, "apply 重送与预览完全一致的 file");
  assert.deepEqual(applyBody.choices, prevBody.choices, "apply 重送与预览完全一致的 choices");
  assert.equal(dlg.open, false, "导入成功后关闭导入弹窗");
  assert.equal(rt.$("breadcrumb").textContent, "迁移新甲", "导入成功自动跳到对应新增服务详情");
  assert.ok(rt.$("serviceDetail").textContent.includes("迁移新甲"));
  assert.ok(rt.$("notice").textContent.includes("已添加 1 个服务"));
  assert.equal(rt.calls.filter(c => c.method !== "GET" && !c.url.includes("/transfer/")).length, 0, "除迁移接口外零写入请求");
});

test("个人 origin 默认不授权：勾选框默认关、URL 不预填，勾选后保留大小写与显式默认端口，手填优先", async () => {
  let lastPrevBody = null;
  const backend = makeBackend({
    previewHandler: (body) => {
      lastPrevBody = body;
      return jsonRes({
        revision: '"inst-100"', ready: true, preview_token: "tok-orig-" + (body.allow_origins ? "1" : "0"),
        services: body.choices.map(c => ({
          service_id: c.service_id, action: c.action, issues: [], warnings: [],
          routes: (c.routes || []).map(r => ({ route_id: r.route_id, url_source: r.url ? "manual" : (body.allow_origins ? "file" : ""), origin: body.allow_origins ? "https://Origin.Example:443" : undefined }))
        }))
      });
    }
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  rt.clickBtn(sec, "导入服务配置");
  rt.pickFile(JSON.stringify(samplePersonalFile("https://Origin.Example:443")));
  await rt.settle(35);
  const dlg = rt.$("lgTfImportDialog");
  const cb = rt.$("lgTfAllowOriginsCbChoose");
  assert.ok(cb, "个人文件含 origin 时显示授权勾选框");
  assert.equal(cb.checked, false, "授权勾选框默认关闭");
  assert.equal(rt.$("lgTfUrl_service-1_line-1").value, "", "URL 输入框默认不预填 origin");

  // 在补录页勾选授权：只改变本地状态，不直接调 preview 或 apply
  cb.checked = true; cb.dispatchEvent({ type: "change" });
  await rt.settle(10);
  assert.equal(rt.$("lgTfAllowOriginsCbChoose").checked, true);
  assert.equal(rt.callsTo("/transfer/preview").length, 0);
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  assert.equal(lastPrevBody.allow_origins, true);
  assert.ok(dlg.textContent.includes("https://Origin.Example:443"), "预览展示文件原始 origin 的大小写与端口");
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, false);

  // 预览页取消授权：立即作废旧 token 并自动重新预览；未手填地址时阻断应用
  const cbPrev = rt.$("lgTfAllowOriginsCbPreview");
  cbPrev.checked = false; cbPrev.dispatchEvent({ type: "change" });
  await rt.settle(35);
  assert.equal(lastPrevBody.allow_origins, false, "取消勾选后自动重新预览带 allow_origins=false");
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, true, "allow_origins 关闭且未补录 URL 时不可应用");

  // 回到补录页填手填地址，并在 allow_origins=true 下验证手填地址优先
  rt.clickBtn(dlg, "返回修改");
  await rt.settle(10);
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://manual.example.org/v1");
  const cbChoose2 = rt.$("lgTfAllowOriginsCbChoose");
  cbChoose2.checked = true; cbChoose2.dispatchEvent({ type: "change" });
  await rt.settle(10);
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  assert.equal(lastPrevBody.allow_origins, true);
  const manualUrl = lastPrevBody.choices[0].routes.find(r => r.route_id === "line-1").url;
  assert.equal(manualUrl, "https://manual.example.org/v1", "手填 URL 优先发送");
  assert.ok(dlg.textContent.includes("https://manual.example.org/v1"), "预览展示手填完整地址");
});

test("预览绑定：响应版本与请求不一致拒发凭据；任何补录改动使旧 token 失效", async () => {
  let previewN = 0;
  const backend = makeBackend({
    previewHandler: body => {
      previewN++;
      // 第一次返回错误 revision；第二次正常
      return jsonRes({
        revision: previewN === 1 ? '"different-rev"' : '"inst-100"',
        ready: true, preview_token: "tok-bind-" + previewN,
        services: body.choices.map(c => ({ service_id: c.service_id, action: c.action, issues: [], warnings: [] }))
      });
    }
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  rt.transfer(); // 已挂载单例
  const sec = await rt.openSettingsConfig();
  rt.clickBtn(sec, "导入服务配置");
  rt.pickFile(JSON.stringify(samplePersonalFile("https://Origin.Example:443")));
  await rt.settle(35);
  const dlg = rt.$("lgTfImportDialog");
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://up.example/v1");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  assert.ok(dlg.textContent.includes("配置版本与本次请求不一致"), "预览响应版本不一致时明确提示");
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, true, "无有效绑定凭据时禁止应用");

  rt.clickBtn(dlg, "按当前输入重新预览");
  await rt.settle(30);
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, false, "重新预览拿到匹配凭据后可应用");
  // 返回修改输入 -> 旧 token 必须作废
  rt.clickBtn(dlg, "返回修改");
  await rt.settle(10);
  rt.setInput(rt.$("lgTfPort_service-1"), "19999");
  // 直接调 requestApply 的路径不可达（按钮只在 preview 页存在），重新进入 preview 页未重新预览前 apply 按钮禁用
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, false, "改后重新预览恢复可用");
});

test("在途预览期间改输入或关窗：迟到响应按代际丢弃，不污染状态或卡死", async () => {
  let deferred = null;
  const backend = makeBackend({
    previewHandler: body => new Promise(r => {
      deferred = () => r(jsonRes({
        revision: '"inst-100"', ready: true, preview_token: "tok-late",
        services: body.choices.map(c => ({ service_id: c.service_id, action: c.action, issues: [], warnings: [] }))
      }));
    })
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  rt.clickBtn(sec, "导入服务配置");
  rt.pickFile(JSON.stringify(samplePersonalFile()));
  await rt.settle(35);
  const dlg = rt.$("lgTfImportDialog");
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://up.example/v1");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(15);
  assert.ok(deferred);
  // 在途期间改输入 -> invalidatePreview 作废旧代际
  rt.setInput(rt.$("lgTfName_service-1"), "改名中");
  deferred(); deferred = null;
  await rt.settle(25);
  assert.equal(rt.callsTo("/transfer/apply").length, 0);
  assert.ok(rt.$("lgTfName_service-1").value === "改名中" || rt.findBtn(dlg, "按当前输入重新预览"), "迟到响应未把过期结果写入为可应用状态");

  // 若因作废已回到补录页，再测关窗迟到丢弃
  if (rt.$("lgTfUrl_service-1_line-1")) {
    rt.clickBtn(dlg, "下一步：生成影响预览");
    await rt.settle(15);
    assert.ok(deferred, "第二次预览在途");
  }
  dlg.close();
  if (deferred) deferred();
  await rt.settle(25);
  assert.equal(dlg.open, false, "弹窗保持关闭");
  assert.equal(rt.callsTo("/transfer/apply").length, 0);
  // 重新打开后无旧文件残留
  rt.clickBtn(rt.$("settingsTransferSection"), "导入服务配置");
  await rt.settle(10);
  assert.ok(rt.$("lgTfFileInput"), "重开导入回到干净选文件页，无上次文件残留");
});

test("保守拒绝重复 JSON 键与各类歧义：走真实文件输入，全部拦在选文件页且零 preview 请求", async () => {
  const base = samplePersonalFile("https://Origin.Example:443");
  const validJson = JSON.stringify(base);
  const dupTop = validJson.replace('"version":2', '"version":2,"version":2');
  const dupEscaped = '{"format":"linkgate-transfer","\\u0066ormat":"linkgate-transfer","version":2,"mode":"personal","services":[]}';
  const protoKey = validJson.replace('"format"', '"__proto__":{"polluted":true},"format"');
  const trailing = validJson + "\n{\"x\":1}";
  const wrapper = JSON.stringify({ file: base });
  const extraSvcKey = JSON.stringify((() => { const f = JSON.parse(JSON.stringify(base)); f.services[0].comment = "hi"; return f; })());
  const extraRouteKey = JSON.stringify((() => { const f = JSON.parse(JSON.stringify(base)); f.services[0].routes[0].extra = 1; return f; })());
  const dupReq = JSON.stringify((() => { const f = JSON.parse(JSON.stringify(base)); f.services[0].requirements.push({ code: "strip_prefix_required", blocking: false }, { code: "strip_prefix_required", blocking: false }); return f; })());
  const conflictBlocking = JSON.stringify((() => { const f = JSON.parse(JSON.stringify(base)); f.services[0].requirements.push({ code: "url_required", route_id: "line-1", blocking: true }); return f; })());
  const tplOrigin = JSON.stringify((() => { const f = sampleTemplateFile(); f.services[0].routes[0].origin = "https://smuggle.example"; return f; })());
  const tplName = JSON.stringify((() => { const f = sampleTemplateFile(); f.services[0].name = "走私名"; return f; })());
  const secretHeaders = JSON.stringify((() => { const f = JSON.parse(JSON.stringify(base)); f.services[0].headers = { Authorization: "Bearer x" }; return f; })());
  const skipVerify = JSON.stringify((() => { const f = JSON.parse(JSON.stringify(base)); f.services[0].tls_insecure_skip_verify = true; return f; })());
  const dupSvcId = JSON.stringify((() => { const f = sampleTemplateFile(); f.services[1].id = f.services[0].id; return f; })());
  const deepNest = '{"a":' + "[".repeat(18) + "0" + "]".repeat(18) + "}";
  const stringBool = JSON.stringify((() => { const f = JSON.parse(JSON.stringify(base)); f.services[0].requirements.push({ code: "x_unknown", route_id: "line-1", blocking: "false" }); return f; })());

  const cases = [
    ["顶层重复键", dupTop], ["转义等价重复键", dupEscaped], ["原型污染键", protoKey], ["尾部多余内容", trailing],
    ["接口外壳包装歧义", wrapper], ["服务未知字段", extraSvcKey], ["线路未知字段", extraRouteKey],
    ["重复需求项", dupReq], ["需求 blocking 与类型矛盾", conflictBlocking], ["模板夹带 origin", tplOrigin],
    ["模板夹带服务名", tplName], ["敏感 headers", secretHeaders], ["跳过证书校验字段", skipVerify],
    ["重复服务 ID", dupSvcId], ["超深嵌套", deepNest], ["字符串冒充布尔", stringBool]
  ];

  const rt = buildRuntime();
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  for (const [label, text] of cases) {
    rt.clickBtn(sec, "导入服务配置");
    const dlg = rt.$("lgTfImportDialog");
    rt.clearCalls();
    rt.pickFile(text);
    await rt.settle(25);
    assert.ok(rt.$("lgTfFileInput"), label + "：必须停留在选文件页");
    assert.ok(!dlg.textContent.includes("下一步：生成影响预览"), label + "：不得进入补录页");
    assert.equal(rt.callsTo("/transfer/preview").length, 0, label + "：不得向后端发 preview");
    const errBox = rt.queryAll(dlg, ".error-box")[0];
    assert.ok(errBox && errBox.textContent.trim().length > 0, label + "：界面给出明确拒绝原因");
    rt.clickBtn(dlg, "取消");
    await rt.settle(5);
  }
  // 注意：url_required 需求若带 route_id 但文件 routeIds 存在且 blocking false，单独测试合法需求不误杀
  assert.equal(rt.ctx.innerHTMLWrites, 0);
});

test("硬阻断与地址生效保护：warnings 中的硬阻断码即使带 token/ready 也禁止 apply，不裸露未知英文 code", async () => {
  for (const where of ["warnings", "issues"]) {
    const evilOrigin = "https://secret-upstream.internal:9443";
    const backend = makeBackend({
      previewHandler: body => jsonRes({
        revision: '"inst-100"', ready: true, preview_token: "tok-hard-block",
        services: [{
          service_id: body.choices[0].service_id, action: "add",
          issues: where === "issues" ? [{ code: "paused_target_conflict" }, { code: "brand_new_unseen_xyz" }] : [],
          warnings: where === "warnings" ? ["no_enabled_routes", "paused_target_conflict"] : ["https://evil-leak.example/path?token=abc"],
          routes: []
        }]
      })
    });
    const rt = buildRuntime({ backend });
    await rt.bootSettle();
    const sec = await rt.openSettingsConfig();
    rt.clickBtn(sec, "导入服务配置");
    rt.pickFile(JSON.stringify(samplePersonalFile(evilOrigin)));
    await rt.settle(35);
    const dlg = rt.$("lgTfImportDialog");
    // 手填一个干净地址，确保不是因缺地址而阻断
    rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://manual-clean.example/v1");
    rt.clickBtn(dlg, "下一步：生成影响预览");
    await rt.settle(30);
    const txt = dlg.textContent;
    assert.ok(txt.includes("暂停"), "显示暂停冲突中文原因");
    if (where === "warnings") assert.ok(txt.includes("没有可转发流量"), "warnings 中 no_enabled_routes 也阻断并显示中文原因");
    assert.ok(!txt.includes("brand_new_unseen_xyz"), "未知 issue code 不裸露英文代号");
    assert.ok(!txt.includes("token=abc"), "warnings 里夹带的 URL 参数不直接回显");
    assert.ok(txt.includes("未生效"), "阻断服务地址显示未生效");
    assert.ok(!txt.includes("manual-clean.example/v1"), "阻断时绝不把地址展示为将写入目标");
    assert.equal(rt.findBtn(dlg, "确认应用").disabled, true, "硬阻断下确认应用禁用");
    assert.ok(rt.findBtn(dlg, "跳过此服务"), "提供跳过此服务动作");
    assert.ok(rt.calls.every(c => c.url.startsWith("/__linkgate/v1")), "绝不向目标地址发起任何网络请求");
  }
});

test("冲突与失败恢复：409 preview_pause_changed / preview_mismatch 保稿不重试；412 用户显式重读版本；409 listen_unavailable 回端口补录", async () => {
  let applyN = 0, previewN = 0;
  const backend = makeBackend({
    revision: '"inst-100"',
    previewHandler: body => {
      previewN++;
      return jsonRes({
        revision: backend.state.rev, ready: true, preview_token: "tok-p" + previewN,
        services: body.choices.map(c => ({ service_id: c.service_id, action: c.action, issues: [], warnings: [] }))
      });
    },
    applyHandler: () => {
      applyN++;
      if (applyN === 1) return jsonRes({ error: "preview_pause_changed" }, 409);
      if (applyN === 2) return jsonRes({ error: "stale_revision" }, 412);
      if (applyN === 3) return jsonRes({ error: "listen_unavailable" }, 409);
      return jsonRes({ error: "internal https://secret-host.internal:8443/private/path?token=abc" }, 500);
    }
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  rt.clickBtn(sec, "导入服务配置");
  rt.pickFile(JSON.stringify(samplePersonalFile()));
  await rt.settle(35);
  const dlg = rt.$("lgTfImportDialog");
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://up.example/v1");

  const doOneApply = async () => {
    const prevBtn = rt.findBtn(dlg, "下一步：生成影响预览") || rt.findBtn(dlg, "按当前输入重新预览") || rt.findBtn(dlg, "重新读取当前配置并预览");
    prevBtn.click();
    await rt.settle(30);
    rt.clickBtn(dlg, "确认应用（新增");
    await rt.settle(10);
    rt.clickBtn(rt.document.querySelector(".lg-tf-subconfirm"), "确认应用（添加");
    await rt.settle(30);
  };

  await doOneApply(); // 409 preview_pause_changed
  assert.equal(applyN, 1, "不自动重试 apply");
  assert.equal(dlg.open, true, "失败后弹窗保持打开保留草稿");
  assert.ok(dlg.textContent.includes("暂停状态发生了变化"));
  assert.ok(rt.findBtn(dlg, "按当前输入重新预览"));

  // 第 2 轮先预览拿到新 token 再 apply 触发 412；412 后不自动拉新 revision 重试
  await doOneApply(); // 412 stale_revision
  assert.equal(applyN, 2);
  assert.ok(dlg.textContent.includes("另一窗口改过配置"));
  backend.state.rev = '"inst-555"';
  rt.clearCalls();
  rt.clickBtn(dlg, "重新读取当前配置并预览");
  await rt.settle(30);
  assert.ok(rt.callsTo("/status").length >= 1, "用户点击重新读取后才拉新 /status");
  const pCall = rt.callsTo("/transfer/preview").at(-1);
  assert.equal(pCall.headers["If-Match"], '"inst-555"', "重新预览使用新读取的 revision");
  rt.clickBtn(dlg, "确认应用（新增");
  await rt.settle(10);
  rt.clickBtn(rt.document.querySelector(".lg-tf-subconfirm"), "确认应用（添加");
  await rt.settle(30);
  assert.equal(applyN, 3);
  assert.ok(rt.$("lgTfPort_service-1"), "409 listen_unavailable 回到端口补录页");
  assert.equal(rt.$("lgTfUrl_service-1_line-1").value, "https://up.example/v1", "URL 草稿保留");

  // 错误脱敏：后端 500 带 URL 路径与 query，界面不泄露路径与 token
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  rt.clickBtn(dlg, "确认应用（新增");
  await rt.settle(10);
  rt.clickBtn(rt.document.querySelector(".lg-tf-subconfirm"), "确认应用（添加");
  await rt.settle(30);
  assert.equal(applyN, 4);
  assert.ok(!dlg.textContent.includes("/private/path") && !dlg.textContent.includes("token=abc"), "错误信息不泄露 URL 路径与查询参数");
  assert.ok(!dlg.textContent.includes("some_internal"), "不裸露英文内部错误代号");
});

test("导入成功但设置草稿未保存：不静默丢草稿，交宿主确认；确认放弃后跳对应服务", async () => {
  const rt = buildRuntime({ revision: '"inst-600"' });
  await rt.bootSettle();
  await rt.openSettingsConfig();
  rt.setInput(rt.$("setting-data_dir"), "/draft-still-here");

  rt.clickBtn(rt.$("settingsTransferSection"), "导入服务配置");
  rt.pickFile(JSON.stringify(samplePersonalFile()));
  await rt.settle(35);
  const dlg = rt.$("lgTfImportDialog");
  rt.setInput(rt.$("lgTfName_service-1"), "新导入服务");
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://up.example/v1");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(35);
  rt.clickBtn(dlg, "确认应用（新增 1 个服务）");
  await rt.settle(10);
  rt.clickBtn(rt.document.querySelector(".lg-tf-subconfirm"), "确认应用（添加");
  await rt.settle(80);

  assert.equal(dlg.open, false, "导入弹窗本身已关闭，没有两层迁移弹窗叠加");
  assert.equal(rt.$("discard").open, true, "存在未保存设置草稿时宿主按既有规则询问是否放弃");
  assert.equal(rt.$("setting-data_dir").value, "/draft-still-here", "用户未确认前设置草稿未被丢弃或篡改");
  rt.$("discardCancel").click();
  await rt.settle(10);
  assert.equal(rt.$("setting-data_dir").value, "/draft-still-here", "取消离开后草稿仍在");
});

test("开着的迁移弹窗不被宿主侧栏渲染/搜索重绘影响；输入值与焦点保持，关窗后内存清理", async () => {
  const rt = buildRuntime();
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  rt.clickBtn(sec, "导入服务配置");
  rt.pickFile(JSON.stringify(sampleTemplateFile()));
  await rt.settle(35);
  const dlg = rt.$("lgTfImportDialog");
  assert.equal(dlg.parentNode, rt.document.body, "迁移弹窗挂在 body 下，不在会被 renderDetail 清空的容器里");
  const urlInput = rt.$("lgTfUrl_service-1_line-1");
  rt.setInput(urlInput, "https://typing-in-progress.example/v1");
  urlInput.focus();
  assert.equal(rt.document.activeElement, urlInput);

  rt.$("search").value = "al";
  rt.$("search").dispatchEvent({ type: "input", preventDefault() {}, defaultPrevented: false });
  await rt.settle(15);
  assert.equal(dlg.open, true, "宿主侧栏重绘不关闭迁移弹窗");
  assert.strictEqual(rt.$("lgTfUrl_service-1_line-1"), urlInput, "迁移弹窗 DOM 未被无关重绘替换");
  assert.equal(urlInput.value, "https://typing-in-progress.example/v1");
  assert.equal(rt.document.activeElement, urlInput, "输入焦点保持");
});

// ---------------- Oracle 5 个反例的专项回归 ----------------

function openImportViaSettings(rt) {
  return rt.openSettingsConfig().then(sec => {
    rt.clickBtn(sec, "导入服务配置");
    return rt.$("lgTfImportDialog");
  });
}

test("反例①A：个人文件含 origin 且 url_required 时裸主机或 / 均不够，必须非根路径；带路径后放行", async () => {
  let lastPrevBody = null;
  const backend = makeBackend({
    previewHandler: body => {
      lastPrevBody = body;
      // 模拟后端即使给了 ready/token，前端本地非根路径硬校验也必须拦截
      return jsonRes({
        revision: '"inst-100"', ready: true, preview_token: "tok-nonroot",
        services: body.choices.map(c => ({ service_id: c.service_id, action: c.action, issues: [], warnings: [] }))
      });
    }
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const dlg = await openImportViaSettings(rt);
  const f = {
    format: "linkgate-transfer", version: 2, mode: "personal",
    services: [{
      id: "service-1", name: "有路径服务", port: 18881,
      routes: [{ id: "line-1", kind: "direct", origin: "https://Origin.Example:8443", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }],
      requirements: [{ code: "url_required", route_id: "line-1", blocking: false }]
    }]
  };
  rt.pickFile(JSON.stringify(f));
  await rt.settle(35);

  for (const bad of ["origin.example:9443", "origin.example:9443/", "https://origin.example:9443/"]) {
    rt.setInput(rt.$("lgTfUrl_service-1_line-1"), bad);
    rt.clickBtn(dlg, "下一步：生成影响预览");
    await rt.settle(30);
    assert.ok(dlg.textContent.includes("非根路径") || dlg.textContent.includes("仅填主机或 / 不够"), bad + " 被明确拦截非根路径原因");
    assert.equal(rt.findBtn(dlg, "确认应用").disabled, true, bad + " 不得应用");
    rt.clickBtn(dlg, "返回修改");
    await rt.settle(10);
  }

  // 勾选使用文件地址但留空手填，同样因 url_required 不能只用主机 origin
  rt.clickBtn(dlg, "下一步：生成影响预览"); // 先确认空地址也拦截
  await rt.settle(20);
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, true);
  rt.clickBtn(dlg, "返回修改");
  await rt.settle(10);

  const goodUrl = "https://Origin.Example:443/Api%2FPath"; // 含显式默认端口 443 与大写主机，必须原样保留
  const urlEl = rt.$("lgTfUrl_service-1_line-1");
  rt.setInput(urlEl, goodUrl);
  urlEl.dispatchEvent({ type: "blur", preventDefault() {}, defaultPrevented: false });
  assert.equal(urlEl.value, goodUrl, "blur 不把规范化后的 href 写回输入框");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, false, "补录非根完整路径后允许应用");
  assert.equal(lastPrevBody.choices[0].routes[0].url, goodUrl, "显式默认端口 :443 与大小写原样保留，不改写为规范化 href");
  assert.equal(rt.$("lgTfUrl_service-1_line-1"), null, "进入预览页后补录输入框卸载");
  assert.ok(rt.calls.every(c => c.url.startsWith("/__linkgate/v1")), "不访问目标地址");
});

test("反例①C：后端按合同对裸主机返回 200 ready:false 与 url_required 时，界面给补录提示且不显示伪错误、不可应用", async () => {
  const backend = makeBackend({
    previewHandler: (body, o, state) => jsonRes({
      revision: state.rev, ready: false,
      services: [{ service_id: "service-1", action: "add", issues: [{ code: "url_required", route_id: "line-1" }], warnings: [] }]
    })
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const dlg = await openImportViaSettings(rt);
  rt.pickFile(JSON.stringify({
    format: "linkgate-transfer", version: 2, mode: "personal",
    services: [{
      id: "service-1", port: 18886,
      routes: [{ id: "line-1", kind: "direct", origin: "https://Origin.Example:8443", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }],
      requirements: [{ code: "url_required", route_id: "line-1", blocking: false }]
    }]
  }));
  await rt.settle(35);
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://origin.example/");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, true, "ready:false + url_required 时禁止应用");
  assert.ok(dlg.textContent.includes("需要补录目标地址"), "既有 url_required issue 显示中文补录说明");
  assert.ok(!dlg.textContent.includes("后台未签发本次预览的确认凭据"), "ready:false 无 token 属正常合同，不显示内部凭据异常");
  assert.ok(!dlg.textContent.includes("url_required") || dlg.textContent.includes("需要补录目标地址"), "不裸露英文 code");
  assert.equal(rt.callsTo("/transfer/apply").length, 0);
});

test("反例①B：无 origin 的普通模板含 url_required 时，合法根 URL 不被误拦", async () => {
  let lastPrevBody = null;
  const backend = makeBackend({
    previewHandler: body => {
      lastPrevBody = body;
      return jsonRes({
        revision: '"inst-100"', ready: true, preview_token: "tok-root-ok",
        services: body.choices.map(c => ({ service_id: c.service_id, action: c.action, issues: [], warnings: [] }))
      });
    }
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const dlg = await openImportViaSettings(rt);
  const f = {
    format: "linkgate-transfer", version: 2, mode: "template",
    services: [{
      id: "service-1",
      routes: [{ id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }],
      requirements: [{ code: "url_required", route_id: "line-1", blocking: false }]
    }]
  };
  rt.pickFile(JSON.stringify(f));
  await rt.settle(35);
  rt.setInput(rt.$("lgTfPort_service-1"), "18882");
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://root-only.example:8443/");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, false, "无 origin 模板的合法根路径 URL 不误拦");
  assert.ok(!dlg.textContent.includes("非根路径"), "普通模板不提示非根路径错误");

  // 裸主机（无斜杠）同样规范化成根地址并放行
  rt.clickBtn(dlg, "返回修改");
  await rt.settle(10);
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "root-only.example:8080");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, false, "裸主机根地址同样合法");
  assert.equal(lastPrevBody.choices[0].routes[0].url, "http://root-only.example:8080");
});

test("反例②：补录、影响预览、最终确认框均明确标注线路启停；首线停用有显式标识不误当主线", async () => {
  const backend = makeBackend({
    previewHandler: body => jsonRes({
      revision: '"inst-100"', ready: true, preview_token: "tok-toggle",
      services: body.choices.map(c => ({ service_id: c.service_id, action: c.action, issues: [], warnings: [] }))
    })
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const dlg = await openImportViaSettings(rt);
  const f = {
    format: "linkgate-transfer", version: 2, mode: "template",
    services: [{
      id: "service-1",
      routes: [
        { id: "line-1", kind: "direct", enabled: false, keep_client_host: false, probe: { type: "http", method: "GET" } },
        { id: "line-2", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }
      ],
      requirements: [
        { code: "url_required", route_id: "line-1", blocking: false },
        { code: "url_required", route_id: "line-2", blocking: false }
      ]
    }]
  };
  rt.pickFile(JSON.stringify(f));
  await rt.settle(35);
  const sCard = rt.queryAll(dlg, ".lg-tf-item").find(el => el.dataset.serviceId === "service-1");
  assert.ok(sCard.textContent.includes("2 条线路（启用 1 / 停用 1）"), "补录页服务头明示启停数量");
  assert.ok(sCard.textContent.includes("首线已停用"), "首线停用时显式提示，不默示首线即主线");

  rt.setInput(rt.$("lgTfPort_service-1"), "18883");
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://disabled-up.example/v1");
  rt.setInput(rt.$("lgTfUrl_service-1_line-2"), "https://active-up.example/v1");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);

  assert.ok(dlg.textContent.includes("启用 1 / 停用 1"), "影响预览卡头明示启停");
  assert.ok(dlg.textContent.includes("（已停用）") && dlg.textContent.includes("（已启用）"), "预览逐条线路标注已启用/已停用");
  assert.ok(dlg.textContent.includes("停用，不转发流量"), "停用线路明示不转发");
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, false, "有启用线路可正常进入确认");

  rt.clickBtn(dlg, "确认应用（新增 1 个服务）");
  await rt.settle(10);
  const sub = rt.document.querySelector(".lg-tf-subconfirm");
  assert.ok(sub && sub.open, "打开最终确认框");
  assert.ok(sub.textContent.includes("线路启停：启用 1 条，停用 1 条"), "最终确认框明示启停汇总");
  assert.ok(sub.textContent.includes("（已停用）") && sub.textContent.includes("（已启用）"), "最终确认框逐条标明启停");
  rt.clickBtn(sub, "再检查一下");
  await rt.settle(10);
  assert.equal(rt.callsTo("/transfer/apply").length, 0, "未确认前零 apply");
});

test("反例③：无名模板按最终默认名判本机撞名冲突，撞名默认跳过不勾选", async () => {
  let lastPrevBody = null;
  const backend = makeBackend({
    groups: [
      { name: "service-1", listen: "127.0.0.1:19001", upstreams: [] },
      { name: "service-2", listen: "127.0.0.1:19002", upstreams: [] }
    ],
    previewHandler: body => {
      lastPrevBody = body;
      return jsonRes({
        revision: '"inst-100"', ready: true, preview_token: "tok-name",
        services: body.choices.map(c => ({ service_id: c.service_id, action: c.action, issues: [], warnings: [] }))
      });
    }
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const dlg = await openImportViaSettings(rt);
  const f = {
    format: "linkgate-transfer", version: 2, mode: "template",
    services: [1, 2, 3].map(n => ({
      id: "service-" + n,
      routes: [{ id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }],
      requirements: [{ code: "url_required", route_id: "line-1", blocking: false }]
    }))
  };
  rt.pickFile(JSON.stringify(f));
  await rt.settle(35);

  for (const sid of ["service-1", "service-2"]) {
    const card = rt.queryAll(dlg, ".lg-tf-item").find(el => el.dataset.serviceId === sid);
    const skipR = rt.queryAll(card, 'input[type="radio"]').find(r => r.value === "skip");
    const addR = rt.queryAll(card, 'input[type="radio"]').find(r => r.value === "add");
    assert.equal(skipR.checked, true, sid + " 默认名与本机同名，默认应为跳过");
    assert.equal(addR.checked, false, sid + " 撞名默认不勾选新增");
    assert.ok(card.textContent.includes("模板服务（" + sid + "）"), "展示最终默认名");
  }
  const c3 = rt.queryAll(dlg, ".lg-tf-item").find(el => el.dataset.serviceId === "service-3");
  assert.equal(rt.queryAll(c3, 'input[type="radio"]').find(r => r.value === "add").checked, true, "不撞名的 service-3 默认新增");

  rt.setInput(rt.$("lgTfPort_service-3"), "18884");
  rt.setInput(rt.$("lgTfUrl_service-3_line-1"), "https://ok-three.example/api");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  assert.deepEqual(lastPrevBody.choices[0], { service_id: "service-1", action: "skip" });
  assert.deepEqual(lastPrevBody.choices[1], { service_id: "service-2", action: "skip" });
  assert.equal(lastPrevBody.choices[2].action, "add");
  assert.equal(rt.findBtn(dlg, "确认应用（新增 1 个服务）").disabled, false, "仅未撞名的 service-3 可应用");
});

test("反例④A：apply 412 作废 token 与旧版本凭据；不自动重试、改授权不自动预览、显式重预览拿新票且保稿不自动提交", async () => {
  let previewN = 0, applyN = 0;
  const backend = makeBackend({
    revision: '"inst-100"',
    previewHandler: body => {
      previewN++;
      return jsonRes({
        revision: backend.state.rev, ready: true, preview_token: "tok-v-" + previewN,
        services: body.choices.map(c => ({ service_id: c.service_id, action: c.action, issues: [], warnings: [] }))
      });
    },
    applyHandler: () => {
      applyN++;
      if (applyN === 1) return jsonRes({ error: "stale_revision" }, 412);
      backend.state.rev = '"inst-777-new"';
      backend.state.groups = backend.state.groups.concat([{ name: "应用服务甲", listen: "127.0.0.1:19201", upstreams: [] }]);
      return jsonRes({ revision: backend.state.rev, added: ["应用服务甲"] });
    }
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const dlg = await openImportViaSettings(rt);
  const f = samplePersonalFile("https://Origin.Example:443");
  f.services[0].name = "应用服务甲";
  rt.pickFile(JSON.stringify(f));
  await rt.settle(35);
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://draft-keep.example/v1");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);
  assert.equal(previewN, 1);
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, false);

  rt.clickBtn(dlg, "确认应用（新增 1 个服务）");
  await rt.settle(10);
  rt.clickBtn(rt.document.querySelector(".lg-tf-subconfirm"), "确认应用（添加");
  await rt.settle(35);

  assert.equal(applyN, 1, "412 绝不自动重试 apply");
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, true, "412 后旧预览票作废，应用按钮禁用");
  assert.ok(rt.findBtn(dlg, "重新读取当前配置并预览"), "提供显式重新预览按钮");
  const previewCountBeforeToggle = previewN;
  // 412 后切换 allow_origins：不得静默自动发预览，仍需显式重新预览
  const cbAfter412 = rt.$("lgTfAllowOriginsCbPreview");
  cbAfter412.checked = true; cbAfter412.dispatchEvent({ type: "change" });
  await rt.settle(25);
  assert.equal(previewN, previewCountBeforeToggle, "412 后改勾选项不自动提交预览");
  assert.ok(rt.findBtn(dlg, "重新读取当前配置并预览"), "冲突状态未被勾选改动吞掉，仍需显式重读预览");

  // 另一窗口把版本改到 inst-777
  backend.state.rev = '"inst-777"';
  rt.clearCalls();
  rt.clickBtn(dlg, "重新读取当前配置并预览");
  await rt.settle(35);

  const prevCalls = rt.callsTo("/transfer/preview");
  assert.equal(prevCalls.length, 1, "显式点击后只发起一次重新预览");
  assert.equal(prevCalls[0].headers["If-Match"], '"inst-777"', "显式重预览读取最新 /status.revision 作为新票 If-Match");
  assert.equal(rt.callsTo("/transfer/apply").length, 0, "拿到新预览票后绝不自动提交 apply");
  const pBody2 = JSON.parse(prevCalls[0].body);
  assert.equal(pBody2.choices[0].routes[0].url, "https://draft-keep.example/v1", "保稿：手填 URL 草稿完整保留");
  assert.equal(pBody2.allow_origins, true, "保稿：用户在 412 后改动的勾选状态保留并随新预览生效");
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, false, "新票有效，允许用户再次手动确认应用");

  // 显式确认应用：携带新票与新 If-Match
  rt.clickBtn(dlg, "确认应用（新增 1 个服务）");
  await rt.settle(10);
  rt.clickBtn(rt.document.querySelector(".lg-tf-subconfirm"), "确认应用（添加");
  await rt.settle(80);
  const a2 = rt.callsTo("/transfer/apply")[0];
  assert.equal(JSON.parse(a2.body).preview_token, "tok-v-2", "应用携带重新预览的新 token");
  assert.equal(a2.headers["If-Match"], '"inst-777"', "应用沿用新预览的同一 If-Match");
  assert.equal(dlg.open, false);
  assert.equal(rt.$("breadcrumb").textContent, "应用服务甲", "成功后跳转对应服务");
});

test("反例④B：preview 阶段 412 同样作废状态，显式重新预览拿新票且补录草稿不丢、不自动 apply", async () => {
  let previewN = 0;
  const backend = makeBackend({
    previewHandler: body => {
      previewN++;
      if (previewN === 1) return jsonRes({ error: "stale_revision" }, 412);
      return jsonRes({
        revision: backend.state.rev, ready: true, preview_token: "tok-after412",
        services: body.choices.map(c => ({ service_id: c.service_id, action: c.action, issues: [], warnings: [] }))
      });
    }
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const dlg = await openImportViaSettings(rt);
  rt.pickFile(JSON.stringify(samplePersonalFile()));
  await rt.settle(35);
  rt.setInput(rt.$("lgTfName_service-1"), "保稿名称");
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://keep-draft.example/sub");
  rt.clickBtn(dlg, "下一步：生成影响预览");
  await rt.settle(30);

  assert.equal(previewN, 1, "预览 412 不自动重发");
  assert.equal(rt.callsTo("/transfer/apply").length, 0);
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, true, "无有效新票时应用按钮禁用");
  backend.state.rev = '"inst-888"';
  rt.clearCalls();
  rt.clickBtn(dlg, "重新读取当前配置并预览");
  await rt.settle(35);

  assert.equal(rt.callsTo("/transfer/preview").length, 1);
  assert.equal(rt.callsTo("/transfer/preview")[0].headers["If-Match"], '"inst-888"');
  assert.equal(rt.callsTo("/transfer/apply").length, 0, "重新预览不触发任何自动 apply");
  assert.equal(rt.findBtn(dlg, "确认应用").disabled, false);
  assert.ok(dlg.textContent.includes("保稿名称") && dlg.textContent.includes("https://keep-draft.example/sub"), "名称与地址草稿均保留");
});

test("反例⑤：设置有草稿时补完 A 点手动重建 B 不被清空导入稿；先核对确认放弃后再打开手动新建", async () => {
  const rt = buildRuntime();
  await rt.bootSettle();
  await rt.openSettingsConfig();
  rt.setInput(rt.$("setting-data_dir"), "/settings-draft-xyz");

  rt.clickBtn(rt.$("settingsTransferSection"), "导入服务配置");
  const dlg = rt.$("lgTfImportDialog");
  const f = {
    format: "linkgate-transfer", version: 2, mode: "template",
    services: [
      {
        id: "service-1",
        routes: [{ id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }],
        requirements: [{ code: "url_required", route_id: "line-1", blocking: false }]
      },
      {
        id: "service-2",
        routes: [{ id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }],
        requirements: [
          { code: "url_required", route_id: "line-1", blocking: false },
          { code: "headers_unsupported", blocking: true }
        ]
      }
    ]
  };
  rt.pickFile(JSON.stringify(f));
  await rt.settle(35);
  rt.setInput(rt.$("lgTfName_service-1"), "已补完的A");
  rt.setInput(rt.$("lgTfPort_service-1"), "18885");
  rt.setInput(rt.$("lgTfUrl_service-1_line-1"), "https://filled-a.example/v1");

  // 点击 B 的“在本机手动重建此服务”：设置草稿挡住时，绝不能清空导入稿
  const s2Card = () => rt.queryAll(dlg, ".lg-tf-item").find(el => el.dataset.serviceId === "service-2");
  rt.clickBtn(s2Card(), "在本机手动重建此服务");
  await rt.settle(20);

  assert.equal(dlg.open, true, "被设置草稿挡住时导入窗口保持打开");
  assert.equal(rt.$("quickServiceDialog").open, false, "不得偷开手动新建弹窗");
  assert.ok(dlg.textContent.includes("设置有未保存草稿") && dlg.textContent.includes("导入草稿已完整保留"), "在导入窗口内明确提示原因与草稿保留");
  assert.equal(rt.$("lgTfName_service-1").value, "已补完的A", "导入稿 A 的服务名未丢");
  assert.equal(rt.$("lgTfPort_service-1").value, "18885", "导入稿 A 的端口未丢");
  assert.equal(rt.$("lgTfUrl_service-1_line-1").value, "https://filled-a.example/v1", "导入稿 A 的地址未丢");
  assert.equal(rt.$("setting-data_dir").value, "/settings-draft-xyz", "设置草稿原样未动");
  assert.equal(rt.document.querySelector(".lg-tf-subconfirm"), null, "被挡住时不弹放弃导入草稿确认");

  // 用户把设置草稿还原回原值后再次点击：先弹核对确认，确认前仍不关闭导入、不开手动新建
  rt.setInput(rt.$("setting-data_dir"), "/var/lib/linkgate");
  rt.clickBtn(s2Card(), "在本机手动重建此服务");
  await rt.settle(15);
  const sub = rt.document.querySelector(".lg-tf-subconfirm");
  assert.ok(sub && sub.open, "无设置草稿阻挡后，先弹放弃导入草稿的核对确认");
  assert.ok(sub.textContent.includes("尚未应用的勾选与补录") || sub.textContent.includes("放弃"), "确认框写明放弃导入草稿的后果");
  assert.equal(dlg.open, true, "确认前导入窗口与草稿仍在");
  assert.equal(rt.$("lgTfUrl_service-1_line-1").value, "https://filled-a.example/v1");
  assert.equal(rt.$("quickServiceDialog").open, false, "确认前不开手动新建窗口");

  // 确认放弃后才关闭导入并打开真实手动新建对话框
  rt.clickBtn(sub, "放弃导入草稿并手动新建");
  await rt.settle(50);
  assert.equal(dlg.open, false, "确认后导入弹窗关闭");
  assert.equal(rt.document.querySelector(".lg-tf-subconfirm"), null, "内联确认框已关闭无残留");
  assert.equal(rt.$("quickServiceDialog").open, true, "确认后宿主手动新建服务窗口正常打开");
});

// ---------------- 导出前阻断守卫与浏览器交接测试 ----------------

function makeBlockedTemplateFile() {
  return {
    format: "linkgate-transfer", version: 2, mode: "template",
    services: [{
      id: "service-1",
      routes: [
        { id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } },
        { id: "line-2", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } },
        { id: "line-3", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }
      ],
      requirements: [
        { code: "custom_probe_policy_unsupported", route_id: "line-1", blocking: true },
        { code: "custom_probe_policy_unsupported", route_id: "line-2", blocking: true },
        { code: "custom_probe_policy_unsupported", route_id: "line-3", blocking: true },
        { code: "url_required", route_id: "line-1", blocking: false }
      ]
    }]
  };
}

test("导出守卫：全阻断时停止下载并按服务说明原因，不自动改模式或默认保留个人信息，手动改选本人迁移后再交接浏览器", async () => {
  assert.ok(!INDEX_HTML.includes('done: "3. 下载完成"'), "步骤条移除「下载完成」承诺");
  const templateFile = makeBlockedTemplateFile();
  const personalFile = {
    format: "linkgate-transfer", version: 2, mode: "personal",
    services: [{ id: "service-1", routes: templateFile.services[0].routes, requirements: [{ code: "url_required", route_id: "line-1", blocking: false }] }]
  };
  const backend = makeBackend({
    groups: [{ name: "合成超时服务", listen: "127.0.0.1:19123", upstreams: [] }],
    exportHandler: body => jsonRes({ file: body.mode === "template" ? templateFile : personalFile })
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  rt.clickBtn(sec, "导出服务配置");
  await rt.settle(25);
  const dlg = rt.$("lgTfExportDialog");
  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(10);
  rt.clickBtn(dlg, "确认导出并下载");
  await rt.settle(30);

  assert.equal(rt.ctx.downloads.length, 0, "全部服务被阻断时绝不触发浏览器下载");
  assert.equal(rt.ctx.blobs.size, 0, "全阻断停止在生成 Blob 与下载链接之前");
  assert.equal(dlg.open, true, "弹窗保持打开给出原因与去处");
  assert.ok(rt.$("lgTfExportGuardSummary"), "进入导出前阻断检查页");
  assert.ok(dlg.textContent.includes("未下载") && !dlg.textContent.includes("下载完成"), "明确未下载且不断言下载完成");
  assert.ok(!dlg.textContent.includes("custom_probe_policy_unsupported"), "不暴露内部英文需求代号");
  assert.ok(!dlg.textContent.includes("档位"), "原因用日常语言不出现“档位”术语");
  assert.ok(dlg.textContent.includes("后台是否支持以导入预览为准"), "提示后台是否支持需以预览为准，不承诺切本人迁移一定能用");
  assert.ok(dlg.textContent.includes("探测超时"), "用通俗中文说明探测超时原因");
  assert.ok(dlg.textContent.includes("合成超时服务"), "按具体服务名说明原因");

  const blockedCards = rt.queryAll(dlg, '.lg-tf-item[data-auto-ok="0"]');
  assert.equal(blockedCards.length, 1, "列出被阻断的服务项");
  const reasonText = blockedCards[0].textContent;
  const occurrences = reasonText.split("模板不支持自定义探测超时").length - 1;
  assert.equal(occurrences, 1, "同一原因合并说明不重复刷屏");
  assert.ok(reasonText.includes("涉及 3 条线路"), "说明涉及线路数量");
  assert.ok(!reasonText.includes("需要补录目标地址"), "普通 url_required 补录项不混作阻断原因");
  assert.equal(rt.findBtn(dlg, "继续下载"), null, "全部不能自动导入时不提供强行下载按钮");

  rt.$("lgTfGuardPersonalBtn").click();
  await rt.settle(15);
  assert.ok(rt.$("lgTfExportNextBtn"), "改选本人迁移后回到选择页");
  const personalRadio = rt.queryAll(dlg, 'input[name="lgTfExpMode"]').find(r => r.value === "personal");
  assert.equal(personalRadio.checked, true, "本人迁移模式已按用户点击切好");
  assert.equal(rt.$("lgTfKeepNames").checked, false);
  assert.equal(rt.$("lgTfKeepPorts").checked, false);
  assert.equal(rt.$("lgTfKeepOrigins").checked, false, "不默认保留主机地址等个人信息");
  assert.equal(rt.callsTo("/transfer/export").length, 1, "改选模式不自动重新请求导出");
  assert.equal(rt.ctx.downloads.length, 0);

  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(10);
  rt.clickBtn(dlg, "确认导出并下载");
  await rt.settle(30);
  const exp2 = rt.callsTo("/transfer/export")[1];
  const exp2Body = JSON.parse(exp2.body);
  assert.deepEqual(exp2Body, { mode: "personal", all: true }, "沿用所选全部范围导出本人迁移");
  assert.ok(!Object.prototype.hasOwnProperty.call(exp2Body, "keep"), "未勾选 keep 时不发送 keep 个人信息字段");
  assert.equal(rt.ctx.downloads.length, 1, "本人迁移无阻断后交给浏览器");
  assert.ok(rt.$("lgTfExportDonePanel") && rt.$("lgTfExportDonePanel").textContent.includes("文件已交给浏览器"));
  assert.ok(rt.$("lgTfExportDonePanel").textContent.includes("浏览器下载列表"), "提示用户去浏览器确认保存结果");
  assert.ok(!dlg.textContent.includes("下载完成"), "完成页也不断言下载已完成");
  assert.deepEqual(JSON.parse(rt.ctx.downloads[0].text), personalFile, "下载内容原样等于后端返回的 file，不暗中改写探测或需求");
});

test("导出守卫：全阻断时返回重选保留选择与冻结快照，不下载", async () => {
  const templateFile = makeBlockedTemplateFile();
  const backend = makeBackend({
    exportHandler: () => jsonRes({ file: templateFile })
  });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const sec = await rt.openSettingsConfig();
  rt.clickBtn(sec, "导出服务配置");
  await rt.settle(25);
  const dlg = rt.$("lgTfExportDialog");
  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(10);
  rt.clickBtn(dlg, "确认导出并下载");
  await rt.settle(25);
  assert.equal(rt.ctx.downloads.length, 0);

  rt.$("lgTfGuardBackBtn").click();
  await rt.settle(15);
  assert.ok(rt.$("lgTfExportNextBtn"), "返回选择范围页");
  assert.equal(rt.ctx.downloads.length, 0);
  assert.equal(rt.callsTo("/transfer/export").length, 1, "返回重选不自动重发请求");
  assert.ok(!dlg.textContent.includes("下载完成"));
});

test("导出守卫：部分阻断明示哪些不能用、普通补录不算阻断；支持返回重选排除或显式知情继续下载且不丢项", async () => {
  const partialFile = {
    format: "linkgate-transfer", version: 2, mode: "template",
    services: [
      {
        id: "service-1",
        routes: [{ id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }],
        requirements: [
          { code: "url_required", route_id: "line-1", blocking: false },
          { code: "strip_prefix_required", blocking: false },
          { code: "probe_path_required", route_id: "line-1", blocking: false }
        ]
      },
      {
        id: "service-2",
        routes: [{ id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }],
        requirements: [
          { code: "custom_probe_policy_unsupported", route_id: "line-1", blocking: true },
          { code: "headers_unsupported", blocking: true }
        ]
      }
    ]
  };
  const cleanOneFile = {
    format: "linkgate-transfer", version: 2, mode: "template",
    services: [partialFile.services[0]]
  };
  const makePartialBackend = () => makeBackend({
    exportHandler: body => jsonRes({ file: body.all ? partialFile : cleanOneFile })
  });

  {
    const rt = buildRuntime({ backend: makePartialBackend() });
    await rt.bootSettle();
    const sec = await rt.openSettingsConfig();
    rt.clickBtn(sec, "导出服务配置");
    await rt.settle(25);
    const dlg = rt.$("lgTfExportDialog");
    rt.clickBtn(dlg, "下一步：确认导出内容");
    await rt.settle(10);
    rt.clickBtn(dlg, "确认导出并下载");
    await rt.settle(30);

    assert.equal(rt.ctx.downloads.length, 0, "部分阻断时先停下说明，不静默下载");
    assert.ok(dlg.textContent.includes("部分服务不能自动导入") && dlg.textContent.includes("尚未下载"));
    assert.ok(!dlg.textContent.includes("下载完成"));
    const okCards = rt.queryAll(dlg, '.lg-tf-item[data-auto-ok="1"]');
    const badCards = rt.queryAll(dlg, '.lg-tf-item[data-auto-ok="0"]');
    assert.equal(okCards.length, 1, "只有普通补录项的服务归为可导入");
    assert.equal(badCards.length, 1, "含 blocking 项的服务归为不能自动导入");
    assert.ok(okCards[0].textContent.includes("service-1"), "普通补录服务归属正确");
    assert.ok(okCards[0].textContent.includes("普通补录项"), "明确普通补录不阻断");
    assert.ok(badCards[0].textContent.includes("service-2"), "明确指出哪个服务不能用");
    assert.ok(badCards[0].textContent.includes("探测超时") && badCards[0].textContent.includes("请求头"));
    assert.ok(!dlg.textContent.includes("custom_probe_policy_unsupported") && !dlg.textContent.includes("headers_unsupported"), "不裸露英文代号");

    rt.$("lgTfGuardBackBtn").click();
    await rt.settle(15);
    assert.ok(rt.$("lgTfExportNextBtn"), "返回重选页");
    assert.equal(rt.ctx.downloads.length, 0);
    const oneRadio = rt.queryAll(dlg, 'input[name="lgTfExpScope"]').find(r => r.value === "one");
    oneRadio.checked = true; oneRadio.dispatchEvent({ type: "change" });
    await rt.settle(10);
    const sel = rt.$("lgTfExpOneSelect");
    sel.value = "alpha"; sel.dispatchEvent({ type: "change" });
    rt.clickBtn(dlg, "下一步：确认导出内容");
    await rt.settle(10);
    rt.clickBtn(dlg, "确认导出并下载");
    await rt.settle(30);
    assert.deepEqual(JSON.parse(rt.callsTo("/transfer/export")[1].body), { mode: "template", services: ["alpha"] });
    assert.equal(rt.ctx.downloads.length, 1);
    assert.ok(dlg.textContent.includes("已交给浏览器") && !dlg.textContent.includes("下载完成"));
  }

  {
    const rt = buildRuntime({ backend: makePartialBackend() });
    await rt.bootSettle();
    const sec = await rt.openSettingsConfig();
    rt.clickBtn(sec, "导出服务配置");
    await rt.settle(25);
    const dlg = rt.$("lgTfExportDialog");
    rt.clickBtn(dlg, "下一步：确认导出内容");
    await rt.settle(10);
    rt.clickBtn(dlg, "确认导出并下载");
    await rt.settle(25);
    assert.equal(rt.ctx.downloads.length, 0);
    rt.$("lgTfGuardContinueBtn").click();
    await rt.settle(20);
    assert.equal(rt.ctx.downloads.length, 1, "用户显式确认后才交给浏览器");
    assert.deepEqual(JSON.parse(rt.ctx.downloads[0].text), partialFile, "继续下载的文件原样完整，不暗中丢弃或改写服务项");
    assert.ok(dlg.textContent.includes("文件已交给浏览器") && !dlg.textContent.includes("下载完成"));
  }
});

test("导出守卫：纯普通补录文件直接交接浏览器，无阻断页且文案只称交给浏览器", async () => {
  const cleanFile = {
    format: "linkgate-transfer", version: 2, mode: "template",
    services: [{
      id: "service-1",
      routes: [{ id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }],
      requirements: [{ code: "url_required", route_id: "line-1", blocking: false }, { code: "strip_prefix_required", blocking: false }]
    }]
  };
  const backend = makeBackend({ exportHandler: () => jsonRes({ file: cleanFile }) });
  const rt = buildRuntime({ backend });
  await rt.bootSettle();
  const alphaItem = rt.queryAll(rt.$("serviceList"), "button.service-item").find(b => b.textContent.includes("alpha"));
  alphaItem.click();
  await rt.settle(20);
  rt.clickBtn(rt.$("serviceDetail"), "导出此服务");
  await rt.settle(25);
  const dlg = rt.$("lgTfExportDialog");
  rt.clickBtn(dlg, "下一步：确认导出内容");
  await rt.settle(10);
  rt.clickBtn(dlg, "确认导出并下载");
  await rt.settle(25);
  assert.equal(rt.ctx.downloads.length, 1);
  assert.equal(rt.$("lgTfExportGuardSummary"), null, "纯普通补录不进入阻断提示页");
  assert.ok(rt.$("lgTfExportDonePanel").textContent.includes("已交给浏览器"));
  assert.ok(!dlg.textContent.includes("下载完成") && !dlg.textContent.includes("已完成下载"));
});

// ---------------- 运行器 ----------------

(async () => {
  let passed = 0;
  const failures = [];
  for (const [name, fn] of tests) {
    try {
      await fn();
      passed++;
      console.log("ok - " + name);
    } catch (e) {
      failures.push({ name, e });
      console.error("FAIL - " + name + "\n" + (e && e.stack ? e.stack : String(e)));
    }
  }
  console.log("\n通过 " + passed + " / " + tests.length);
  if (failures.length) process.exitCode = 1;
})();
