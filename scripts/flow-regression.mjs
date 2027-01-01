#!/usr/bin/env node
/*
 * Flow (sankey) behaviour guard for Linkgate's embedded panel.
 *
 * The script never copies or re-implements panel code. It parses the body markup and
 * executes the real inline <script> from internal/ui/assets/index.html inside a small
 * offline DOM shim, feeds /status and /stats fixtures through fetch, and drives the
 * rendered DOM (clicks, hover, keyboard, polls). Only Node built-ins are used.
 *
 * Run:  node scripts/flow-regression.mjs
 * Reuse: import { bootPanel, click, openService, ... } from this file to drive other
 *        list / card / settings regressions against the same real page code.
 *
 * Read-only with respect to the product: it writes no files and makes no network calls.
 */
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import vm from "node:vm";
import { fileURLToPath } from "node:url";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const INDEX = path.resolve(HERE, "../internal/ui/assets/index.html");

// ---------------------------------------------------------------------------
// Tiny DOM shim (test infrastructure only; no product logic lives here)
// ---------------------------------------------------------------------------
const VOID_TAGS = new Set(["input", "br", "img", "hr", "meta", "link", "source", "area", "base", "col", "embed", "param", "track", "wbr"]);

class TextNode {
  constructor(doc, text) {
    this.ownerDocument = doc;
    this.nodeType = 3;
    this.parentNode = null;
    this.data = String(text);
  }
  get textContent() { return this.data; }
  set textContent(v) { this.data = String(v); }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
}

class ClassList {
  constructor(el) { this.el = el; }
  _tokens() { const c = this.el.getAttribute("class") || ""; return c.split(/\s+/).filter(Boolean); }
  _write(tokens) {
    if (tokens.length) this.el.setAttribute("class", tokens.join(" "));
    else this.el.removeAttribute("class");
  }
  add(...names) { const t = this._tokens(); for (const n of names) if (n && !t.includes(n)) t.push(n); this._write(t); }
  remove(...names) { const drop = new Set(names); this._write(this._tokens().filter(n => !drop.has(n))); }
  toggle(name, force) {
    const t = this._tokens(); const has = t.includes(name);
    const on = force === undefined ? !has : Boolean(force);
    if (on && !has) t.push(name);
    if (!on && has) t.splice(t.indexOf(name), 1);
    this._write(t); return on;
  }
  contains(name) { return this._tokens().includes(name); }
  get length() { return this._tokens().length; }
  toString() { return this.el.getAttribute("class") || ""; }
}

function makeStyle() {
  const store = { _props: Object.create(null), setProperty(k, v) { this._props[k] = String(v); }, removeProperty(k) { delete this._props[k]; }, getPropertyValue(k) { return this._props[k] ?? ""; } };
  return new Proxy(store, {
    get(t, p) { if (p in t) return t[p]; return t._props[p] ?? ""; },
    set(t, p, v) { if (p === "_props") { t._props = v; } else if (p in t && typeof t[p] === "function") { /* ignore */ } else { t._props[p] = String(v); } return true; },
  });
}

// ---- selector engine: tag, #id, .class, [attr], [attr=v], :not(compound), descendant, > ----
const SEL_CACHE = new Map();

function splitRespecting(str, delim) {
  const out = []; let start = 0, depth = 0, quote = null;
  for (let i = 0; i < str.length; i++) {
    const c = str[i];
    if (quote) { if (c === quote && str[i - 1] !== "\\") quote = null; continue; }
    if (c === '"' || c === "'") { quote = c; continue; }
    if (c === "[" || c === "(") depth++;
    else if (c === "]" || c === ")") depth--;
    else if (c === delim && depth === 0) { out.push(str.slice(start, i)); start = i + 1; }
  }
  out.push(str.slice(start));
  return out.map(s => s.trim()).filter(Boolean);
}

function parseCompound(s) {
  const parts = []; let i = 0;
  const stop = ch => /[.#\[\]:\s>]/.test(ch);
  while (i < s.length) {
    const c = s[i];
    if (c === "." || c === "#") {
      let j = i + 1; while (j < s.length && !stop(s[j])) j++;
      parts.push({ type: c === "." ? "class" : "id", value: s.slice(i + 1, j) }); i = j;
    } else if (c === "[") {
      const j = s.indexOf("]", i); const inner = s.slice(i + 1, j); const eq = inner.indexOf("=");
      if (eq >= 0) {
        let v = inner.slice(eq + 1).trim();
        if ((v.startsWith('"') && v.endsWith('"')) || (v.startsWith("'") && v.endsWith("'"))) v = v.slice(1, -1);
        parts.push({ type: "attr", name: inner.slice(0, eq).trim().toLowerCase(), value: v });
      } else parts.push({ type: "attr", name: inner.trim().toLowerCase() });
      i = j + 1;
    } else if (c === ":") {
      const open = s.indexOf("(", i), close = s.lastIndexOf(")");
      parts.push({ type: "not", inner: parseCompound(s.slice(open + 1, close)) }); i = close + 1;
    } else if (c === "*") { parts.push({ type: "any" }); i++; }
    else {
      let j = i; while (j < s.length && !stop(s[j])) j++;
      if (j === i) { i++; continue; }
      parts.push({ type: "tag", value: s.slice(i, j).toLowerCase() }); i = j;
    }
  }
  return parts;
}

function parseComplex(s) {
  const tokens = []; let i = 0;
  while (i < s.length) {
    while (i < s.length && /\s/.test(s[i])) i++;
    if (i >= s.length) break;
    if (s[i] === ">") { tokens.push(">"); i++; continue; }
    let j = i, depth = 0, quote = null;
    while (j < s.length) {
      const c = s[j];
      if (quote) { if (c === quote && s[j - 1] !== "\\") quote = null; j++; continue; }
      if (c === '"' || c === "'") { quote = c; j++; continue; }
      if (c === "[" || c === "(") depth++;
      else if (c === "]" || c === ")") depth--;
      if (depth === 0 && (/\s/.test(c) || c === ">")) break;
      j++;
    }
    tokens.push(parseCompound(s.slice(i, j))); i = j;
  }
  const steps = []; let comb = " ";
  for (const t of tokens) {
    if (t === ">") { comb = ">"; continue; }
    steps.push({ compound: t, combinator: steps.length ? comb : null }); comb = " ";
  }
  return steps;
}

function parseSelector(sel) {
  let cached = SEL_CACHE.get(sel); if (cached) return cached;
  const groups = splitRespecting(sel, ",").map(parseComplex);
  SEL_CACHE.set(sel, groups); return groups;
}

function matchParts(el, parts) {
  for (const p of parts) {
    if (p.type === "tag") { if (el.localName.toLowerCase() !== p.value) return false; }
    else if (p.type === "class") { if (!el.classList.contains(p.value)) return false; }
    else if (p.type === "id") { if ((el.getAttribute("id") || "") !== p.value) return false; }
    else if (p.type === "attr") {
      if (!el.hasAttribute(p.name)) return false;
      if (p.value !== undefined && String(el.getAttribute(p.name)) !== p.value) return false;
    } else if (p.type === "not") { if (matchParts(el, p.inner)) return false; }
  }
  return true;
}

function matchSteps(el, steps, idx) {
  if (!matchParts(el, steps[idx].compound)) return false;
  if (idx === 0) return true;
  const comb = steps[idx].combinator;
  if (comb === ">") {
    const p = el.parentNode; return !!p && p.nodeType === 1 && matchSteps(p, steps, idx - 1);
  }
  let p = el.parentNode;
  while (p && p.nodeType === 1) { if (matchSteps(p, steps, idx - 1)) return true; p = p.parentNode; }
  return false;
}

function matchesSelector(el, sel) {
  if (!el || el.nodeType !== 1) return false;
  for (const steps of parseSelector(sel)) if (matchSteps(el, steps, steps.length - 1)) return true;
  return false;
}

class Element {
  constructor(doc, tag, ns = null) {
    this.ownerDocument = doc;
    this.nodeType = 1;
    this.localName = String(tag);
    this.namespaceURI = ns || "http://www.w3.org/1999/xhtml";
    this.childNodes = [];
    this.parentNode = null;
    this._attrs = new Map();
    this._listeners = new Map();
    this._state = Object.create(null);
    this._classList = new ClassList(this);
    this.style = makeStyle();
  }
  get tagName() { return this.localName.toUpperCase(); }
  get id() { return this.getAttribute("id") || ""; }
  set id(v) { if (v == null) this.removeAttribute("id"); else this.setAttribute("id", String(v)); }
  get className() { return this.getAttribute("class") || ""; }
  set className(v) { if (v == null || v === "") this.removeAttribute("class"); else this.setAttribute("class", String(v)); }
  get classList() { return this._classList; }
  get dataset() {
    const el = this;
    const k = prop => "data-" + String(prop).replace(/[A-Z]/g, m => "-" + m.toLowerCase());
    return new Proxy({}, {
      get(_, prop) { if (typeof prop !== "string") return undefined; const v = el.getAttribute(k(prop)); return v === null ? undefined : v; },
      set(_, prop, val) { el.setAttribute(k(prop), String(val)); return true; },
      deleteProperty(_, prop) { el.removeAttribute(k(prop)); return true; },
    });
  }
  get hidden() { return this.hasAttribute("hidden"); }
  set hidden(v) { if (v) this.setAttribute("hidden", ""); else this.removeAttribute("hidden"); }
  get disabled() { return this.hasAttribute("disabled"); }
  set disabled(v) { if (v) this.setAttribute("disabled", ""); else this.removeAttribute("disabled"); }
  get open() { return this.hasAttribute("open"); }
  set open(v) { if (v) this.setAttribute("open", ""); else this.removeAttribute("open"); }
  get checked() { if (this._state.checked !== undefined) return this._state.checked; return this.hasAttribute("checked"); }
  set checked(v) { this._state.checked = Boolean(v); if (v) this._attrs.set("checked", ""); else this._attrs.delete("checked"); }
  get value() {
    if (this._state.value !== undefined) return this._state.value;
    if (this.localName === "option") return this.getAttribute("value") ?? this.textContent;
    if (this.localName === "select") {
      const opts = this.querySelectorAll("option");
      const sel = opts.find(o => o.hasAttribute("selected")) || opts[0];
      return sel ? sel.value : "";
    }
    if (this.localName === "textarea") return this.textContent;
    return this.getAttribute("value") ?? "";
  }
  set value(v) { this._state.value = v == null ? "" : String(v); }
  get title() { if (this._state.title !== undefined) return this._state.title; return this.getAttribute("title") ?? ""; }
  set title(v) { this._state.title = v == null ? "" : String(v); }
  get type() { if (this._state.type !== undefined) return this._state.type; return this.getAttribute("type") ?? ""; }
  set type(v) { this._state.type = String(v); }

  setAttribute(name, value) { this._attrs.set(String(name).toLowerCase(), String(value)); }
  getAttribute(name) { const k = String(name).toLowerCase(); return this._attrs.has(k) ? this._attrs.get(k) : null; }
  hasAttribute(name) { return this._attrs.has(String(name).toLowerCase()); }
  removeAttribute(name) {
    const k = String(name).toLowerCase(); this._attrs.delete(k);
    if (k === "checked") this._state.checked = false;
    if (k === "disabled") this._state.disabled = false;
  }

  get textContent() {
    let out = "";
    for (const c of this.childNodes) out += c.nodeType === 3 ? c.data : c.textContent;
    return out;
  }
  set textContent(v) {
    this._clearChildren();
    const s = v == null ? "" : String(v);
    if (s !== "") { const t = new TextNode(this.ownerDocument, s); t.parentNode = this; this.childNodes.push(t); }
  }
  get innerHTML() { return this.textContent; }
  set innerHTML(v) { this.replaceChildren(String(v).replace(/<[^>]*>/g, "")); }

  get children() { return this.childNodes.filter(n => n.nodeType === 1); }
  get firstChild() { return this.childNodes[0] || null; }
  get lastChild() { return this.childNodes[this.childNodes.length - 1] || null; }
  get firstElementChild() { return this.children[0] || null; }
  get lastElementChild() { const c = this.children; return c[c.length - 1] || null; }
  get childElementCount() { return this.children.length; }
  get parentElement() { return this.parentNode && this.parentNode.nodeType === 1 ? this.parentNode : null; }
  get previousElementSibling() { if (!this.parentNode) return null; const s = this.parentNode.children; const i = s.indexOf(this); return i > 0 ? s[i - 1] : null; }
  get nextElementSibling() { if (!this.parentNode) return null; const s = this.parentNode.children; const i = s.indexOf(this); return i >= 0 ? s[i + 1] || null : null; }
  get isConnected() { let n = this; while (n) { if (n === this.ownerDocument) return true; n = n.parentNode; } return false; }

  _resetActiveIfInside(node) {
    const doc = this.ownerDocument; const a = doc.activeElement;
    if (a && (a === node || (node.contains && node.contains(a)))) doc.activeElement = doc.body;
  }
  _clearChildren() {
    for (const c of this.childNodes) { this._resetActiveIfInside(c); c.parentNode = null; }
    this.childNodes.length = 0;
  }
  _appendOne(item) {
    if (item == null) return;
    if (item.nodeType === 11) { for (const c of [...item.childNodes]) this._appendOne(c); item.childNodes.length = 0; return; }
    if (item.nodeType === 1 || item.nodeType === 3) {
      if (item.parentNode) item.parentNode.removeChild(item);
      item.parentNode = this; this.childNodes.push(item);
    } else {
      const t = new TextNode(this.ownerDocument, String(item)); t.parentNode = this; this.childNodes.push(t);
    }
  }
  append(...items) { for (const item of items) this._appendOne(item); }
  appendChild(node) { this._appendOne(node); return node; }
  prepend(...items) {
    const built = [];
    for (const item of items) {
      if (item == null) continue;
      if (item.nodeType === 11) { built.push(...item.childNodes); item.childNodes.length = 0; }
      else if (item.nodeType === 1 || item.nodeType === 3) built.push(item);
      else built.push(new TextNode(this.ownerDocument, String(item)));
    }
    for (const n of built) if (n.parentNode) n.parentNode.removeChild(n);
    for (const n of built) n.parentNode = this;
    this.childNodes.unshift(...built);
  }
  replaceChildren(...items) { this._clearChildren(); this.append(...items); }
  insertBefore(node, ref) {
    if (ref == null) { this._appendOne(node); return node; }
    if (this.childNodes.indexOf(ref) < 0) { const err = new Error("The object can not be found here."); err.name = "NotFoundError"; throw err; }
    if (node === ref) return node;
    if (node.nodeType === 11) { for (const c of [...node.childNodes]) this.insertBefore(c, ref); return node; }
    if (node.parentNode) node.parentNode.removeChild(node);
    const idx = this.childNodes.indexOf(ref);
    node.parentNode = this; this.childNodes.splice(idx, 0, node); return node;
  }
  removeChild(node) {
    const idx = this.childNodes.indexOf(node); if (idx < 0) return node;
    this._resetActiveIfInside(node); this.childNodes.splice(idx, 1); node.parentNode = null; return node;
  }
  remove() { if (this.parentNode) this.parentNode.removeChild(this); }
  before(node) { if (this.parentNode) this.parentNode.insertBefore(node, this); }
  contains(node) { if (!node) return false; let p = node; while (p) { if (p === this) return true; p = p.parentNode || null; } return false; }

  querySelectorAll(sel) {
    const out = [];
    const walk = el => { for (const c of el.childNodes) { if (c.nodeType !== 1) continue; if (matchesSelector(c, sel)) out.push(c); walk(c); } };
    walk(this); return out;
  }
  querySelector(sel) {
    for (const c of this.childNodes) {
      if (c.nodeType !== 1) continue;
      if (matchesSelector(c, sel)) return c;
      const hit = c.querySelector(sel); if (hit) return hit;
    }
    return null;
  }
  matches(sel) { return matchesSelector(this, sel); }
  closest(sel) { let n = this; while (n && n.nodeType === 1) { if (matchesSelector(n, sel)) return n; n = n.parentNode; } return null; }

  addEventListener(type, fn) { if (!this._listeners.has(type)) this._listeners.set(type, []); this._listeners.get(type).push(fn); }
  removeEventListener(type, fn) { const l = this._listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); }
  dispatchEvent(ev) { return emitEvent(this.ownerDocument.env, this, ev); }

  getBoundingClientRect() { return { x: 0, y: 0, left: 0, top: 0, right: 600, bottom: 300, width: 600, height: 300 }; }
  focus() {
    const doc = this.ownerDocument; doc.activeElement = this;
    emitEvent(doc.env, this, { type: "focusin", bubbles: true });
    emitEvent(doc.env, this, { type: "focus", bubbles: false });
  }
  blur() {
    const doc = this.ownerDocument; if (doc.activeElement === this) doc.activeElement = doc.body;
    emitEvent(doc.env, this, { type: "focusout", bubbles: true });
    emitEvent(doc.env, this, { type: "blur", bubbles: false });
  }
  scrollIntoView() { this._scrollCalls = (this._scrollCalls || 0) + 1; }
  setPointerCapture() {}
  releasePointerCapture() {}
  showModal() { this.setAttribute("open", ""); }
  close() { this.removeAttribute("open"); }
  getTotalLength() { return 100; }
  getCurrentTime() { return 0; }
}

class Document {
  constructor() {
    this.env = null;
    this.nodeType = 9;
    this.childNodes = [];
    this.parentNode = null;
    this._body = null;
    this._html = null;
    this.activeElement = null;
    this._listeners = new Map();
  }
  get body() { return this._body; }
  get documentElement() { return this._html; }
  getElementById(id) {
    const walk = el => {
      for (const c of el.childNodes) {
        if (c.nodeType !== 1) continue;
        if (c.getAttribute("id") === id) return c;
        const hit = walk(c); if (hit) return hit;
      }
      return null;
    };
    return walk(this);
  }
  querySelectorAll(sel) {
    const out = [];
    const walk = el => { for (const c of el.childNodes) { if (c.nodeType !== 1) continue; if (matchesSelector(c, sel)) out.push(c); walk(c); } };
    walk(this); return out;
  }
  querySelector(sel) { return this.querySelectorAll(sel)[0] || null; }
  createElement(tag) { return new Element(this, tag); }
  createElementNS(ns, tag) { return new Element(this, tag, ns); }
  createDocumentFragment() { const f = new Element(this, "#fragment"); f.nodeType = 11; return f; }
  contains(node) { if (node === this) return true; let p = node; while (p) { if (p === this) return true; p = p.parentNode; } return false; }
  addEventListener(type, fn) { if (!this._listeners.has(type)) this._listeners.set(type, []); this._listeners.get(type).push(fn); }
  removeEventListener(type, fn) { const l = this._listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); }
  dispatchEvent(ev) { return emitEvent(this.env, this, ev); }
}

class FakeEvent {
  constructor(type, init = {}) { this.type = type; this.defaultPrevented = false; this.bubbles = init.bubbles !== false; Object.assign(this, init); }
  preventDefault() { this.defaultPrevented = true; }
  stopPropagation() { this._stopped = true; }
  stopImmediatePropagation() { this._stopped = true; }
}

function emitEvent(env, target, ev) {
  if (!ev || !ev.type) throw new Error("emitEvent requires an event with type");
  ev.target = target;
  if (ev.defaultPrevented === undefined) ev.defaultPrevented = false;
  ev._stopped = false;
  if (!ev.preventDefault) ev.preventDefault = function () { this.defaultPrevented = true; };
  if (!ev.stopPropagation) ev.stopPropagation = function () { this._stopped = true; };
  const path = [];
  if (target === env.window) path.push(env.window);
  else {
    let n = target;
    while (n) { path.push(n); if (n === env.document) { break; } n = n.parentNode || null; }
    path.push(env.window);
  }
  for (const node of path) {
    if (ev._stopped) break;
    ev.currentTarget = node;
    const handler = node["on" + ev.type];
    if (typeof handler === "function") {
      const r = handler.call(node, ev);
      if (r && typeof r.then === "function") r.catch(err => { env.errors.push(err); });
      if (ev._stopped) break;
    }
    const list = node._listeners && node._listeners.get(ev.type);
    if (list) {
      for (const fn of list.slice()) {
        if (ev._stopped) break;
        const r = fn.call(node, ev);
        if (r && typeof r.then === "function") r.catch(err => { env.errors.push(err); });
      }
    }
  }
  return !ev.defaultPrevented;
}

function decodeAttr(v) {
  return String(v).replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"').replace(/&#39;/g, "'").replace(/&amp;/g, "&");
}

function parseBody(document, bodyHtml) {
  const htmlEl = new Element(document, "html");
  const body = new Element(document, "body");
  htmlEl.append(body);
  document.childNodes.push(htmlEl); htmlEl.parentNode = document;
  document._html = htmlEl; document._body = body;
  const a = /<([A-Za-z][\w:-]*)((?:\s+[^<>]*?)?)(\/?)>/y; // not used; manual scan below
  let i = 0;
  const stack = [body];
  while (i < bodyHtml.length) {
    if (bodyHtml.startsWith("<!--", i)) { const end = bodyHtml.indexOf("-->", i); i = end < 0 ? bodyHtml.length : end + 3; continue; }
    const lt = bodyHtml.indexOf("<", i);
    if (lt < 0) { appendText(bodyHtml.slice(i)); break; }
    if (lt > i) appendText(bodyHtml.slice(i, lt));
    if (bodyHtml[lt + 1] === "!" || bodyHtml[lt + 1] === "?") { const end = bodyHtml.indexOf(">", lt); i = end < 0 ? bodyHtml.length : end + 1; continue; }
    const isClose = bodyHtml[lt + 1] === "/";
    let j = lt + (isClose ? 2 : 1);
    const nameStart = j; while (j < bodyHtml.length && /[A-Za-z0-9:_-]/.test(bodyHtml[j])) j++;
    const tag = bodyHtml.slice(nameStart, j).toLowerCase();
    if (!tag) { i = lt + 1; continue; }
    // find end of tag respecting quoted attributes
    let k = j, quote = null;
    while (k < bodyHtml.length) {
      const ch = bodyHtml[k];
      if (quote) { if (ch === quote) quote = null; k++; continue; }
      if (ch === '"' || ch === "'") { quote = ch; k++; continue; }
      if (ch === ">") break;
      k++;
    }
    const attrText = bodyHtml.slice(j, k);
    i = k + 1;
    if (isClose) {
      for (let s = stack.length - 1; s >= 1; s--) { if (stack[s].localName === tag) { stack.length = s; break; } }
      continue;
    }
    const el = new Element(document, tag);
    const attrRe = /([^\s=/>]+)(?:\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'=<>`]+)))?/g;
    let am;
    while ((am = attrRe.exec(attrText))) {
      const key = am[1].toLowerCase();
      if (key === "/" || key === "") continue;
      const val = am[2] !== undefined ? am[2] : am[3] !== undefined ? am[3] : am[4] !== undefined ? am[4] : "";
      el.setAttribute(key, decodeAttr(val));
    }
    stack[stack.length - 1].append(el);
    const selfClosing = /\/\s*$/.test(attrText) || VOID_TAGS.has(tag);
    if (!selfClosing) stack.push(el);
  }
  return body;
  function appendText(text) {
    if (!text) return;
    if (!text.trim()) return; // formatting whitespace between tags
    stack[stack.length - 1].append(new TextNode(document, decodeAttr(text)));
  }
}

function extractPanel(html) {
  const inline = [...html.matchAll(/<script(?![^>]*\bsrc=)[^>]*>([\s\S]*?)<\/script>/gi)].map(m => m[1]).filter(s => s.trim());
  assert.ok(inline.length > 0, "embedded panel script not found in index.html");
  const source = inline.join("\n;\n");
  assert.ok(/function\s+flowCanvas\b/.test(source), "embedded script no longer defines flowCanvas (panel structure changed)");
  assert.ok(/function\s+observeFlows\b/.test(source), "embedded script no longer defines observeFlows (panel structure changed)");
  const bodyOpen = /<body[^>]*>/i.exec(html);
  assert.ok(bodyOpen, "index.html body start not found");
  const start = bodyOpen.index + bodyOpen[0].length;
  const scriptAt = html.indexOf("<script", start);
  assert.ok(scriptAt > start, "index.html inline script not found inside body");
  return { bodyHtml: html.slice(start, scriptAt), source };
}

// ---------------------------------------------------------------------------
// Environment: real panel script + fetch fixtures + polling driver
// ---------------------------------------------------------------------------
const DEFAULT_RECT = { x: 0, y: 0, left: 0, top: 0, right: 600, bottom: 300, width: 600, height: 300 };

export async function bootPanel(options = {}) {
  const indexFile = options.indexFile || process.env.LINKGATE_INDEX_FILE || INDEX;
  const html = fs.readFileSync(indexFile, "utf8");
  const { bodyHtml, source } = extractPanel(html);
  const doc = new Document();
  const env = {
    doc, indexFile, errors: [], fetches: [], mutations: [], intervals: [],
    status: options.status, stats: options.stats,
    settings: options.settings ?? {},
    config: options.config ?? { groups: options.status?.groups ?? [] },
    eventsData: options.eventsData ?? (() => ({ events: [], last_seq: 0 })),
    probesData: options.probesData ?? (() => ({ probes: [], has_more: false, last_seq: 0 })),
    width: options.width ?? 1200, reducedMotion: options.reducedMotion ?? false,
  };
  doc.env = env;
  parseBody(doc, bodyHtml);
  doc.activeElement = doc.body;

  // localStorage
  const store = new Map();
  for (const [k, v] of Object.entries(options.prefs || {})) store.set("linkgate." + k, JSON.stringify(v));
  const localStorage = {
    getItem(k) { return store.has(k) ? store.get(k) : null; },
    setItem(k, v) { store.set(String(k), String(v)); },
    removeItem(k) { store.delete(k); },
    clear() { store.clear(); },
  };
  env.storage = store;
  env.getPref = k => { const raw = store.get("linkgate." + k); if (raw === undefined) return undefined; try { return JSON.parse(raw); } catch { return raw; } };
  env.setPref = (k, v) => store.set("linkgate." + k, JSON.stringify(v));

  // fetch
  const jsonResponse = (data, status = 200) => ({
    ok: status >= 200 && status < 300, status,
    text: async () => (data === undefined ? "" : JSON.stringify(data)),
  });
  env.fetch = async (rawUrl, init = {}) => {
    const u = new URL("http://127.0.0.1" + rawUrl);
    const p = u.pathname.replace(/^\/__linkgate\/v1/, "");
    const method = (init.method || "GET").toUpperCase();
    env.fetches.push({ path: p, method, query: u.search, body: init.body });
    if (method === "GET") {
      if (p === "/status") return jsonResponse(env.status);
      if (p === "/stats") return jsonResponse(env.stats);
      if (p === "/settings") return jsonResponse(env.settings);
      if (p === "/config") return jsonResponse(env.config);
      if (p === "/events") return jsonResponse(env.eventsData(p, u.searchParams));
      if (p === "/probes") return jsonResponse(env.probesData(p, u.searchParams));
      return jsonResponse({});
    }
    let parsedBody = init.body;
    try { parsedBody = init.body ? JSON.parse(init.body) : null; } catch { /* keep raw */ }
    env.mutations.push({ path: p, method, query: u.search, body: parsedBody });
    if (env.onMutation) { const out = env.onMutation(p, method, parsedBody); if (out !== undefined) return jsonResponse(out, 200); }
    return jsonResponse({ ok: true });
  };

  const windowObj = {
    _listeners: new Map(),
    document: doc,
    addEventListener(type, fn, opts) {
      if (!this._listeners.has(type)) this._listeners.set(type, []);
      this._listeners.get(type).push(fn);
      return () => this.removeEventListener(type, fn);
    },
    removeEventListener(type, fn) { const l = this._listeners.get(type); if (!l) return; const i = l.indexOf(fn); if (i >= 0) l.splice(i, 1); },
    dispatchEvent(ev) { emitEvent(env, this, ev); return true; },
  };
  env.window = windowObj;

  const sandbox = {
    console, URL, URLSearchParams, document: doc, window: windowObj, localStorage,
    fetch: env.fetch,
    setTimeout: (fn, ms) => setTimeout(fn, ms), clearTimeout: id => clearTimeout(id),
    setInterval: (fn, ms) => { env.intervals.push(fn); return env.intervals.length; }, clearInterval: () => {},
    matchMedia: q => ({ matches: /prefers-reduced-motion/.test(String(q)) ? env.reducedMotion : false, media: q, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {} }),
    innerWidth: env.width, innerHeight: 900,
    location: { hash: "", search: "", pathname: "/__linkgate/ui", protocol: "http:", host: "127.0.0.1:8080", port: "8080", href: "http://127.0.0.1:8080/__linkgate/ui", reload() {} },
    history: { replaceState() {}, pushState() {}, length: 1 },
    navigator: { platform: "MacIntel", userAgent: "Mozilla/5.0 (guard)", clipboard: { writeText: async () => {} } },
    Event: FakeEvent, CustomEvent: FakeEvent,
    requestAnimationFrame: fn => setTimeout(() => fn(Date.now()), 0),
    getComputedStyle: () => ({ getPropertyValue: () => "", fontSize: "12px" }),
  };
  const context = vm.createContext(sandbox);
  env.context = context; env.sandbox = sandbox;

  env.settle = async (n = 16) => {
    for (let i = 0; i < n; i++) { await Promise.resolve(); await new Promise(r => setImmediate(r)); }
  };
  env.waitFor = async (pred, timeout = 1500) => {
    const start = Date.now();
    while (Date.now() - start < timeout) {
      let ok = false; try { ok = pred(); } catch { ok = false; }
      if (ok) return true;
      await env.settle(2); await new Promise(r => setTimeout(r, 4));
    }
    throw new Error("waitFor timeout: " + String(pred).slice(0, 160));
  };
  env.poll = async (cond) => {
    assert.ok(env.intervals.length > 0, "panel did not register its poll interval");
    await env.intervals[env.intervals.length - 1]();
    await env.settle(16);
    if (cond) await env.waitFor(cond);
  };
  env.emit = (target, type, init = {}) => {
    const ev = new FakeEvent(type, init); ev.target = target; emitEvent(env, target, ev); return ev;
  };
  env.click = (el, opts = {}) => env.emit(el, "click", { detail: opts.detail ?? 1, clientX: opts.x ?? 100, clientY: opts.y ?? 100, button: 0 });
  env.dblclick = (el, opts = {}) => env.emit(el, "dblclick", { detail: 2, clientX: opts.x ?? 100, clientY: opts.y ?? 100, button: 0 });
  env.keyOn = (el, key) => env.emit(el, "keydown", { key, repeat: false });
  env.keyWin = key => env.emit(windowObj, "keydown", { key, repeat: false });

  try {
    vm.runInContext(source, context, { filename: indexFile });
  } catch (err) {
    err.message = `panel script failed to evaluate: ${err.message}`; throw err;
  }
  // initial poll() was fired at the end of the script
  await env.settle(28);
  await env.waitFor(() => doc.getElementById("conndot")?.classList.contains("ok"), 2500);
  await env.settle(12);
  assert.deepEqual(env.errors, [], "async handler errors during boot: " + env.errors.map(e => e && e.stack || e).join(" | "));
  return env;
}

// ---------------------------------------------------------------------------
// DOM inspection helpers (exported for reuse by future list/card/settings guards)
// ---------------------------------------------------------------------------
export function nodeInfo(el, doc = el.ownerDocument) {
  const type = el.classList.contains("caller") ? "caller" : el.classList.contains("service") ? "service" : el.classList.contains("line") ? "line" : null;
  const smallEl = el.querySelector("small");
  const labelEl = el.querySelector(".label");
  return {
    el, id: el.dataset.id, idParts: el.dataset.id ? JSON.parse(el.dataset.id) : null, type,
    label: labelEl ? labelEl.textContent : "",
    num: (el.querySelector(".num") || { textContent: "" }).textContent,
    pin: (el.querySelector(".pin-tag") || { textContent: "" }).textContent,
    small: smallEl ? smallEl.textContent : "",
    newTag: el.querySelector(".new-tag") ? el.querySelector(".new-tag").textContent : null,
    cls: el.className, aria: el.getAttribute("aria-label") || "",
    locked: el.classList.contains("locked"), on: el.classList.contains("on"), active: el.classList.contains("active"),
    merged: el.classList.contains("merged"), virtual: el.classList.contains("virtual"), disabled: el.classList.contains("disabled"),
    focused: el === doc.activeElement,
  };
}
export function flowCols(root, doc = root.ownerDocument) {
  return Array.from(root.querySelectorAll(".flow-col")).map(c => {
    const head = c.querySelector(".flow-col-head");
    const spans = head ? Array.from(head.querySelectorAll("span")) : [];
    const count = spans.find(s => s.classList.contains("count"));
    const newc = spans.find(s => s.classList.contains("newc"));
    const title = spans.find(s => !s.classList.contains("count") && !s.classList.contains("newc"));
    return {
      el: c, title: title ? title.textContent : "", count: count ? count.textContent : "", newc: newc ? newc.textContent : null,
      nodes: Array.from(c.querySelectorAll(".flow-node")).map(el => nodeInfo(el, doc)),
    };
  });
}
export function flowNodes(root, doc = root.ownerDocument) { return Array.from(root.querySelectorAll(".flow-node")).map(el => nodeInfo(el, doc)); }
export function mainSvg(canvas) { return Array.from(canvas.children).find(el => el.localName === "svg" && el.classList.contains("flow-svg")) || null; }
export function flowPaths(canvas) {
  const svg = mainSvg(canvas); assert.ok(svg, "flow canvas has no main svg");
  return Array.from(svg.querySelectorAll("g.pg")).map(g => {
    const kids = Array.from(g.children);
    const vis = kids.find(k => k.classList.contains("vis"));
    const core = kids.find(k => k.classList.contains("core"));
    const halo = kids.find(k => k.classList.contains("halo"));
    const hit = kids.find(k => k.classList.contains("hit"));
    const dots = kids.filter(k => k.localName === "circle");
    return {
      el: g, key: g.dataset.key, ids: JSON.parse(g.dataset.key).map(x => JSON.parse(x)),
      vis, core, halo, hit, dots, on: g.classList.contains("on"),
      visCls: vis ? vis.className : "", visWidth: vis ? Number(vis.getAttribute("stroke-width")) : null,
      hue: vis ? vis.style.getPropertyValue("--h") : "",
    };
  });
}
export function pathKey(varargIds) { return JSON.stringify(varargIds.map(i => JSON.stringify(i))); }
export function flowCanvasIn(scope) { return scope.querySelector(".flow-canvas"); }
export function flowDetailText(canvas) { const d = canvas.querySelector(".flow-detail"); return d ? d.textContent : ""; }
export function legendItems(canvas) {
  const legend = canvas.querySelector(".flow-legend"); if (!legend) return [];
  return Array.from(legend.children).map(el => {
    const svg = el.querySelector("svg");
    const vis = svg ? svg.querySelector("path.vis") : null;
    return { el, text: el.textContent, cls: vis ? vis.className : "" };
  });
}
export function flowTable(scope) {
  const tbl = scope.querySelector(".flow-table"); if (!tbl) return null;
  return {
    el: tbl,
    heads: Array.from(tbl.querySelectorAll("th")).map(th => th.textContent),
    rows: Array.from(tbl.querySelectorAll("tbody tr")).map(tr => Array.from(tr.querySelectorAll("td")).map(td => {
      const b = td.querySelector("b");
      return { text: td.textContent, label: b ? b.textContent : "", title: td.title || "", cls: td.className, pin: (td.querySelector(".pin-tag") || { textContent: "" }).textContent };
    })),
  };
}
export function serviceButtons(env) { return Array.from(env.doc.getElementById("serviceList").children).filter(el => el.localName === "button"); }
export async function openService(env, name) {
  const b = serviceButtons(env).find(btn => Array.from(btn.querySelectorAll("strong")).some(s => s.textContent === name));
  assert.ok(b, `service button not found: ${name}`);
  env.click(b);
  await env.waitFor(() => env.doc.getElementById("breadcrumb").textContent === name && env.doc.querySelector("#flowSection .flow-canvas, #flowSection .flow-table, #flowSection .flow-empty"), 2000);
  await env.settle(14);
  return env.doc.getElementById("flowSection");
}
export async function switchFlowMode(env, scope, mode) {
  const btn = Array.from(scope.querySelectorAll(".segmented button")).find(b => b.dataset.mode === mode);
  assert.ok(btn, `flow mode button missing: ${mode}`);
  env.click(btn);
  await env.waitFor(() => mode === "table" ? flowTable(scope) : flowCanvasIn(scope), 1500);
  await env.settle(6);
}
export async function goDashboard(env) {
  env.click(env.doc.getElementById("dashboardButton"));
  await env.waitFor(() => env.doc.getElementById("breadcrumb").textContent === "概览" && env.doc.querySelector(".dash-flow-section"), 2000);
  await env.settle(14);
}
function envSwitch(env, scope, mode) {
  const btn = Array.from(scope.querySelectorAll(".segmented button")).find(b => b.dataset.mode === mode);
  assert.ok(btn, "mode button missing: " + mode);
  env.click(btn);
}
export function click(env, el, opts) { return env.click(el, opts); }

// ---------------------------------------------------------------------------
// Fixture builders
// ---------------------------------------------------------------------------
const NOW = Date.now();
const iso = ms => new Date(ms).toISOString();
const RECENT = iso(NOW - 5000);
const OLD = iso(NOW - 90 * 60e3);

export function upstream(name, opts = {}) {
  return {
    name, kind: opts.kind || "zt", url: `http://${name}.invalid`, priority: opts.priority ?? 10, enabled: opts.enabled !== false,
    status: opts.status || "healthy", class: opts.class || "healthy", reach: opts.reach !== false,
    probe_window: { total: 10, failed: 0, p50_ms: 12, p95_ms: 20 }, failovers_out: opts.failovers_out ?? 0, selected_as_backup: opts.selected_as_backup ?? 0,
    ...opts,
  };
}
export function service(name, ups, opts = {}) {
  return {
    name, listen: opts.listen || "127.0.0.1:18080", comment: opts.comment || "", active: opts.active ?? (ups[0]?.name || ""),
    upstreams: ups, ua_rules: opts.rules || [], request_buckets: opts.request_buckets || [], ...opts,
  };
}
export function statsGroup(name, lines, opts = {}) {
  const ua_lines = lines.map(l => ({ ua: l.ua, line: l.line ?? "", count: l.count, failed: l.failed || 0, last_at: l.last_at ?? RECENT, ...(l.outcomes ? { outcomes: { ...l.outcomes } } : {}) }));
  const total = opts.total ?? ua_lines.reduce((n, l) => n + l.count, 0);
  const failed = opts.failed ?? ua_lines.reduce((n, l) => n + l.failed, 0);
  return { name, total, success: opts.success ?? (total - failed), failed, failover: opts.failover ?? 0, canceled: opts.canceled ?? 0, health: opts.health || "healthy", ua_lines, ...opts };
}
export function statusOf(groups, opts = {}) {
  return {
    version: opts.version || "0.4.9-guard", started_at: iso(NOW - 60000), uptime_seconds: 60,
    groups, last_seq: 0, pending_restart: [], config_path: "/tmp/guard-config.yaml",
    inflight: { global: 0, global_limit: 10, per_group_limit: 5, per_group: {} }, ...opts,
  };
}
export function statsOf(groups, opts = {}) {
  const service_count = groups.length;
  const line_count = opts.line_count ?? 0;
  return { service_count, line_count, event_count: 0, groups, ...opts };
}

// ---------------------------------------------------------------------------
// Shared fixtures
// ---------------------------------------------------------------------------
function fixtureDetail() {
  const alpha = upstream("alpha", { priority: 10 });
  const beta = upstream("beta", { priority: 20 });
  const group = service("api", [alpha, beta], {
    active: "alpha",
    rules: [
      { match: "claude", line: "beta", comment: "claude 优先 beta" },
      { match: "exact:chrome", line: "alpha", comment: "chrome 优先 alpha" },
    ],
  });
  const st = statsGroup("api", [
    { ua: "claude-code", line: "alpha", count: 30, failed: 1, last_at: RECENT },
    { ua: "claude-code", line: "removed", count: 5, failed: 0, last_at: RECENT }, // stale drop target: must not enter the graph
    { ua: "codex", line: "alpha", count: 4, failed: 2, last_at: RECENT },
    { ua: "chrome", line: "beta", count: 3, failed: 0, last_at: OLD },
    { ua: "unknown", line: "", count: 2, failed: 2, last_at: RECENT }, // 未送达
  ], { total: 39, failed: 5 });
  return {
    status: statusOf([group]),
    stats: statsOf([st], { line_count: 2 }),
    group, st,
  };
}

function fixtureGlobal() {
  const codexLine = upstream("codex", { priority: 10, kind: "zt" });
  const codexShared = upstream("shared", { priority: 20, kind: "ts" });
  const webShared = upstream("shared", { priority: 10, kind: "ts" });
  const webEdge = upstream("edge", { priority: 20, kind: "cf" });
  const codexSvc = service("codex", [codexLine, codexShared], { active: "codex", listen: "127.0.0.1:18081" });
  const webSvc = service("web", [webShared, webEdge], { active: "shared", listen: "127.0.0.1:18082" });
  const codexSt = statsGroup("codex", [
    { ua: "codex", line: "codex", count: 7, failed: 1, last_at: RECENT },
    { ua: "codex", line: "shared", count: 2, failed: 0, last_at: RECENT },
    { ua: "unknown", line: "", count: 1, failed: 1, last_at: RECENT },
  ]);
  const webSt = statsGroup("web", [
    { ua: "claude-code", line: "shared", count: 5, failed: 0, last_at: RECENT },
    { ua: "codex", line: "shared", count: 3, failed: 0, last_at: RECENT },
    { ua: "claude-code", line: "edge", count: 4, failed: 0, last_at: RECENT },
  ]);
  return {
    status: statusOf([codexSvc, webSvc]),
    stats: statsOf([codexSt, webSt], { line_count: 4 }),
    codexSvc, webSvc, codexSt, webSt,
  };
}


function fixtureOutcomes() {
  const mk = (name, lines) => {
    const alpha = upstream("alpha", { priority: 10 });
    return { group: service(name, [alpha], { active: "alpha" }), st: statsGroup(name, lines) };
  };
  // result_unknown with failed counts, explicit connect_failed, mixed / timeout / unknown outcomes
  const ru = mk("ru", [
    { ua: "claude-code", line: "", count: 2, failed: 2, outcomes: { result_unknown: 2 } },
    { ua: "codex", line: "alpha", count: 5, failed: 4 }, // 80% failed on a real line, must stay separate from missing response
  ]);
  const cf = mk("cf", [
    { ua: "codex", line: "", count: 3, failed: 3, outcomes: { connect_failed: 3 } },
    { ua: "claude-code", line: "alpha", count: 2, failed: 0 },
  ]);
  const mx = mk("mx", [
    { ua: "curl", line: "", count: 2, failed: 2, outcomes: { result_unknown: 1, connect_failed: 1 } }, // mixed within one cell
    { ua: "python", line: "", count: 1, failed: 1, outcomes: { result_unknown: 1 } }, // disagrees with the cell above
  ]);
  const to = mk("to", [
    { ua: "chrome", line: "", count: 1, failed: 1, outcomes: { timeout: 1 } }, // unsupported/timeout key → conservative fallback
  ]);
  return { status: statusOf([ru.group, cf.group, mx.group, to.group]), stats: statsOf([ru.st, cf.st, mx.st, to.st], { line_count: 4 }), ru, cf, mx, to };
}

// ---------------------------------------------------------------------------
// Tests
// ---------------------------------------------------------------------------
const TESTS = [];
function test(name, fn) { TESTS.push({ name, fn }); }
const byId = nodes => new Map(nodes.map(n => [n.id, n]));
const nodeIds = nodes => nodes.map(n => n.id);
const numOf = (map, id) => { const n = map.get(id); assert.ok(n, `node ${id} missing`); return n.num; };

// --- 服务详情：真实 /stats 聚合、失败、未送达、旧落点、规则图钉、路径着色 ---
test("服务详情：次数/失败/旧落点与无 outcomes 旧数据保守回退", async () => {
  const f = fixtureDetail();
  const env = await bootPanel(f);
  await openService(env, "api");
  const scope = env.doc.getElementById("flowSection");
  const canvas = flowCanvasIn(scope); assert.ok(canvas, "graph canvas missing");
  const cols = flowCols(scope);
  assert.equal(cols.length, 2);
  assert.deepEqual(cols.map(c => c.title), ["调用方", "线路"]);
  assert.deepEqual(cols.map(c => c.count), ["4", "2"]);
  const callers = byId(cols[0].nodes);
  assert.equal(callers.size, 4);
  assert.equal(numOf(callers, JSON.stringify(["c", "claude-code"])), "30", "stale line cell must be dropped, valid alpha count kept");
  assert.equal(numOf(callers, JSON.stringify(["c", "codex"])), "4");
  assert.equal(numOf(callers, JSON.stringify(["c", "chrome"])), "3");
  assert.equal(numOf(callers, JSON.stringify(["c", "unknown"])), "2");
  assert.equal(callers.get(JSON.stringify(["c", "unknown"])).label, "无 UA");
  assert.equal(callers.get(JSON.stringify(["c", "claude-code"])).pin, "→ beta", "UA rule inferred pin for real caller");
  assert.equal(callers.get(JSON.stringify(["c", "chrome"])).pin, "→ alpha", "exact:rule matches chrome");
  assert.equal(callers.get(JSON.stringify(["c", "codex"])).pin, "", "no rule match → no pin");
  assert.equal(callers.get(JSON.stringify(["c", "unknown"])).pin, "", "unknown caller never pinned");

  const lines = byId(cols[1].nodes);
  assert.equal(lines.size, 3, "two configured lines + virtual 未送达");
  assert.equal(numOf(lines, JSON.stringify(["l", "api", "alpha"])), "34", "alpha = 30+4");
  assert.equal(numOf(lines, JSON.stringify(["l", "api", "beta"])), "3");
  assert.equal(numOf(lines, JSON.stringify(["l", "api", ""])), "2");
  assert.equal(lines.get(JSON.stringify(["l", "api", "alpha"])).label, "alpha");
  assert.equal(lines.get(JSON.stringify(["l", "api", "alpha"])).pin, "1", "one rule targets alpha");
  assert.equal(lines.get(JSON.stringify(["l", "api", "beta"])).pin, "1", "one rule targets beta");
  assert.equal(lines.get(JSON.stringify(["l", "api", "alpha"])).active, true);
  assert.equal(lines.get(JSON.stringify(["l", "api", "alpha"])).small.includes("1"), true);
  const virtual = lines.get(JSON.stringify(["l", "api", ""]));
  assert.equal(virtual.virtual, true, "empty line renders as virtual 未送达 node");
  assert.equal(virtual.label, "未取得上游响应记录", "old data without outcomes must use conservative label, never the retired 未送达 wording");
  assert.ok(virtual.small.includes("没有收到上游响应，处理结果未知。可能已处理，请先确认结果，不要直接重发。"), "old data conservative advice: " + virtual.small);
  assert.equal(lines.has(JSON.stringify(["l", "api", "removed"])), false, "stale drop target must not appear as a line node");

  const paths = flowPaths(canvas); assert.equal(paths.length, 4, "4 valid paths; stale cell excluded");
  assert.equal(paths.some(p => p.ids.some(id => id[1] === "removed" || id[2] === "removed")), false);
  const hasCls = (p, c) => p.visCls.split(/\s+/).includes(c);
  const findPath = (caller, line) => paths.find(p => p.ids[0][1] === caller && p.ids[1][2] === line);
  const pa = findPath("claude-code", "alpha"); assert.ok(pa); assert.equal(hasCls(pa, "recent"), true, "recent tier"); assert.equal(hasCls(pa, "failed"), false, "1/30 < 5% is not failed-red"); assert.ok(pa.core, "rare failure keeps color + red core"); assert.equal(pa.dots.length, 0, "first poll has no fresh dots");
  const pc = findPath("codex", "alpha"); assert.ok(pc); assert.equal(hasCls(pc, "failed"), true, "2/4 ≥5% is failed-red"); assert.equal(hasCls(pc, "recent"), true); assert.ok(!pc.core, "≥5% failed path has no red core");
  const ph = findPath("chrome", "beta"); assert.ok(ph); assert.equal(hasCls(ph, "old"), true, "old last_at → gray dashed tier"); assert.equal(hasCls(ph, "recent"), false);
  const pu = findPath("unknown", ""); assert.ok(pu); assert.equal(hasCls(pu, "undeliv"), true, "virtual landing is undeliv"); assert.equal(hasCls(pu, "failed"), false, "undeliv is not failed-red even with failures"); assert.ok(!pu.core, "undeliv path has no red core");
  const widths = paths.map(p => p.visWidth); assert.ok(widths.every(w => Number.isFinite(w) && w > 0), "paths have numeric stroke widths");
  assert.ok(new Set(widths).size > 1, "width reflects count");
  // legend explains 未送达 / 合并 / 光点
  const legend = canvas.querySelector(".flow-legend").textContent;
  assert.ok(legend.includes("红虚线") && legend.includes("虚线框") && legend.includes("光点 = 刚完成的请求"), "legend text: " + legend);
  const legendEntries = legendItems(canvas);
  const failItem = legendEntries.find(i => i.text === "红 = 失败 ≥5%");
  const undelivItem = legendEntries.find(i => i.text.includes("红虚线 = 未取得上游响应记录"));
  assert.ok(failItem && failItem.cls.includes("failed"), "legend has a distinct failed sample");
  assert.ok(undelivItem && undelivItem.cls.includes("undeliv"), "legend has a distinct undelivered sample");
  assert.notEqual(failItem.el, undelivItem.el, "failed and missing-response legend entries must not be merged");
  assert.ok(undelivItem.text.includes("勿盲目重发"));
  assert.equal(scope.textContent.includes("未送达"), false, "retired 未送达 wording must not appear in graph/legend");
  assert.deepEqual(env.errors, []);
});

// --- 服务详情：悬停预览、锁定、路径选中、Esc 逐层、空白取消、双击/Enter 定位、重绘焦点 ---
test("服务详情：选中/锁定/定位/焦点保持与轮询增量", async () => {
  const f = fixtureDetail();
  const env = await bootPanel(f);
  const scope = await openService(env, "api");
  let canvas = flowCanvasIn(scope);
  let nodes = byId(flowNodes(scope));
  const callerClaude = nodes.get(JSON.stringify(["c", "claude-code"]));
  const callerCodex = nodes.get(JSON.stringify(["c", "codex"]));

  // hover preview: no redraw, tooltip + focusing classes
  env.emit(callerClaude.el, "mouseover", { clientX: 120, clientY: 140 });
  const tip = env.doc.querySelector(".flow-tip");
  assert.equal(tip.hidden, false, "hover tooltip visible");
  assert.ok(tip.textContent.includes("claude-code") && tip.textContent.includes("30 次") && tip.textContent.includes("失败 1（3.3%）"), "caller tooltip text: " + tip.textContent);
  assert.ok(tip.textContent.includes("UA 规则 #1 子串「claude」→ beta（claude 优先 beta）"), "rule inference footnote");
  assert.ok(tip.textContent.includes("按调用方类别推断，内核以原始 UA 匹配"), "UV inference disclaimer");
  assert.ok(tip.textContent.includes("alpha") && tip.textContent.includes("30"), "destination row");
  assert.equal(canvas.classList.contains("focusing"), true);
  assert.equal(flowPaths(canvas).filter(p => p.on).length, 1, "hover caller highlights its single path");
  env.emit(canvas, "mouseleave", {});
  assert.equal(tip.hidden, true, "mouseleave hides tooltip");
  assert.equal(canvas.classList.contains("focusing"), false);

  // hover a line node: sub/foot facts
  env.emit(nodes.get(JSON.stringify(["l", "api", "alpha"])).el, "mouseover", { clientX: 300, clientY: 140 });
  assert.ok(tip.textContent.includes("alpha"), "line tip title");
  assert.ok(tip.textContent.includes("34 次 · 失败 3（8.8%）") && tip.textContent.includes("当前选中"), "line tip sub: " + tip.textContent);
  assert.ok(tip.textContent.includes("claude-code") && tip.textContent.includes("30 · 失败 1") && tip.textContent.includes("codex") && tip.textContent.includes("4 · 失败 2"), "line tip destination rows");
  assert.ok(tip.textContent.includes("换出 0 · 备用选中 0"), "line hint from route stats");
  env.emit(canvas, "mouseleave", {});

  // click caller = lock (immediate: callers have no jump)
  env.click(callerClaude.el);
  canvas = flowCanvasIn(scope); nodes = byId(flowNodes(scope));
  assert.equal(nodes.get(JSON.stringify(["c", "claude-code"])).locked, true);
  assert.equal(nodes.get(JSON.stringify(["c", "claude-code"])).el.getAttribute("aria-pressed"), "true");
  assert.ok(flowDetailText(canvas).includes("已锁定 claude-code：只突出经过它的线。点一条线看详情。"), "detail while locked: " + flowDetailText(canvas));
  assert.equal(flowPaths(canvas).filter(p => p.on).length, 1, "lock focuses only paths through that caller");
  assert.equal(nodes.get(JSON.stringify(["c", "claude-code"])).on, true);
  assert.equal(nodes.get(JSON.stringify(["l", "api", "alpha"])).on, true);
  assert.equal(nodes.get(JSON.stringify(["c", "codex"])).on, false);

  // click path hit band = select; detail shows share
  let paths = flowPaths(canvas);
  const claudePath = paths.find(p => p.ids[0][1] === "claude-code" && p.ids[1][2] === "alpha");
  assert.ok(claudePath.hit, "path hit band present");
  env.click(claudePath.hit, { detail: 1 });
  canvas = flowCanvasIn(scope); paths = flowPaths(canvas); nodes = byId(flowNodes(scope));
  const selPath = paths.find(p => p.halo);
  assert.ok(selPath, "selected path carries halo");
  assert.deepEqual(selPath.ids, [["c", "claude-code"], ["l", "api", "alpha"]]);
  assert.ok(flowDetailText(canvas).includes("claude-code → alpha"), "detail path text: " + flowDetailText(canvas));
  assert.ok(flowDetailText(canvas).includes("30 次 · 失败 1（3.3%）"), "detail count/failure");
  assert.ok(flowDetailText(canvas).includes("占 claude-code 的 100%"), "detail share of caller total");
  assert.equal(nodes.get(JSON.stringify(["c", "claude-code"])).locked, true, "lock retained beneath selection");

  // Esc peels: first selection, then lock
  env.keyWin("Escape");
  canvas = flowCanvasIn(scope); nodes = byId(flowNodes(scope));
  assert.equal(flowPaths(canvas).some(p => p.halo), false, "first Esc clears selection");
  assert.equal(nodes.get(JSON.stringify(["c", "claude-code"])).locked, true, "lock remains after first Esc");
  assert.ok(flowDetailText(canvas).includes("已锁定 claude-code"), "detail back to lock text");
  env.keyWin("Escape");
  canvas = flowCanvasIn(scope); nodes = byId(flowNodes(scope));
  assert.equal(nodes.get(JSON.stringify(["c", "claude-code"])).locked, false, "second Esc clears lock");
  assert.equal(flowDetailText(canvas).includes("悬停 = 预览 · 单击节点 = 锁定"), true, "detail back to hint: " + flowDetailText(canvas));

  // lock another caller, lock switches; blank canvas click clears both
  env.click(nodes.get(JSON.stringify(["c", "codex"])).el);
  canvas = flowCanvasIn(scope); nodes = byId(flowNodes(scope));
  assert.equal(nodes.get(JSON.stringify(["c", "codex"])).locked, true);
  assert.equal(nodes.get(JSON.stringify(["c", "claude-code"])).locked, false, "lock is exclusive");
  env.click(canvas, { x: 5, y: 5 });
  canvas = flowCanvasIn(scope); nodes = byId(flowNodes(scope));
  assert.equal(nodes.get(JSON.stringify(["c", "codex"])).locked, false, "blank canvas click clears lock");
  assert.equal(flowPaths(canvas).some(p => p.halo || p.on), false);

  // double-click a line node = locate the route card, does not leave a delayed lock
  const routeCard = Array.from(scope.parentNode.querySelectorAll(".route")).find(r => r.getAttribute("aria-label") === "线路 alpha");
  assert.ok(routeCard, "alpha route card found");
  const lineAlpha = nodes.get(JSON.stringify(["l", "api", "alpha"])).el;
  env.click(lineAlpha, { detail: 1 });
  env.dblclick(lineAlpha);
  await env.settle(4);
  assert.equal(routeCard.classList.contains("flash"), true, "double-click line flashes its card");
  assert.ok((routeCard._scrollCalls || 0) >= 1, "route card scrolled into view");
  await new Promise(r => setTimeout(r, 340));
  canvas = flowCanvasIn(scope); nodes = byId(flowNodes(scope));
  assert.equal(nodes.get(JSON.stringify(["l", "api", "alpha"])).locked, false, "dblclick cancels pending lock clickTimer");

  // Enter on a focused line node also jumps (focus + keydown)
  const cards = () => Array.from(scope.parentNode.querySelectorAll(".route"));
  const alphaCard = cards().find(r => r.getAttribute("aria-label") === "线路 alpha");
  const lineAlpha2 = byId(flowNodes(scope)).get(JSON.stringify(["l", "api", "alpha"])).el;
  const scrollBefore = alphaCard._scrollCalls || 0;
  lineAlpha2.focus();
  env.keyOn(lineAlpha2, "Enter");
  await env.settle(4);
  assert.ok((alphaCard._scrollCalls || 0) > scrollBefore, "Enter on line node locates card (fresh scrollIntoView)");
  assert.equal(flowCanvasIn(scope) !== null, true);

  // poll updates counts, fresh dots appear, focus stays on the same node id after redraw
  const oldEl = byId(flowNodes(scope)).get(JSON.stringify(["c", "claude-code"])).el;
  oldEl.focus(); // focusin sets keyboard hover on canvas
  canvas = flowCanvasIn(scope);
  assert.equal(oldEl === env.doc.activeElement, true);
  assert.equal(canvas.querySelector(".flow-detail").textContent.includes("悬停 = 预览"), true);
  const next = fixtureDetail();
  next.stats.groups[0].ua_lines[0] = { ua: "claude-code", line: "alpha", count: 32, failed: 2, last_at: RECENT };
  next.stats.groups[0].ua_lines.splice(1, 1); // drop stale cell too
  env.stats = next.stats;
  await env.poll(() => byId(flowNodes(scope)).get(JSON.stringify(["c", "claude-code"]))?.num === "32");
  canvas = flowCanvasIn(scope); nodes = byId(flowNodes(scope));
  const active = env.doc.activeElement;
  assert.ok(active && active.dataset && active.dataset.id === JSON.stringify(["c", "claude-code"]), "focus restored to same node id after redraw");
  assert.equal(scope.contains(active), true, "focus stays inside the flow section");
  assert.equal(nodes.get(JSON.stringify(["c", "claude-code"])).num, "32");
  assert.equal(nodes.get(JSON.stringify(["l", "api", "alpha"])).num, "36", "alpha = 32 + 4 (undelivered excluded)");
  // fresh dots: +2 completed / +1 failed → 2 dots, first red
  paths = flowPaths(canvas);
  const fresh = paths.find(p => p.ids[0][1] === "claude-code" && p.ids[1][2] === "alpha");
  assert.ok(fresh, "updated claude path");
  assert.equal(fresh.visCls.includes("fresh"), true, "delta count moves path to fresh tier: " + fresh.visCls);
  assert.equal(fresh.dots.length, 2, "two completed requests → two dots");
  assert.equal(fresh.dots[0].classList.contains("bad"), true, "first dot red when a failure arrived");
  assert.ok(fresh.dots[0].querySelector("animateMotion"), "dots animate along path");
  const other = paths.find(p => p.ids[0][1] === "chrome" && p.ids[1][2] === "beta");
  assert.equal(other.dots.length, 0, "unchanged path gets no fresh dots");
  assert.deepEqual(env.errors, []);
});

// --- 全局图：调用方→服务→线路、同名隔离（codex/codex/codex）、每服务同名线路、未送达 ---
test("全局流向：三列聚合、同名调用方/服务/线路隔离、每服务同名线路", async () => {
  const f = fixtureGlobal();
  const env = await bootPanel(f);
  const scope = env.doc.querySelector(".dash-flow-section"); assert.ok(scope, "dashboard flow section missing");
  assert.equal(env.doc.querySelector(".dash-flow-section h2#dashFlowTitle").textContent, "调用方 → 服务 → 线路");
  assert.ok(env.doc.querySelector(".dash-flow-section .caption").textContent.includes("自启动以来 · 22 次请求"), "dashboard caption");
  const canvas = flowCanvasIn(scope);
  const cols = flowCols(scope);
  assert.equal(cols.length, 3);
  assert.deepEqual(cols.map(c => c.title), ["调用方", "服务", "线路"]);
  assert.deepEqual(cols.map(c => c.count), ["3", "2", "4"], "callers=3 classes, services=2, lines=4 configured (virtual excluded)");

  const callers = byId(cols[0].nodes);
  assert.equal(callers.size, 3);
  assert.equal(numOf(callers, JSON.stringify(["c", "codex"])), "12", "codex caller 7+2+3 across services");
  assert.equal(numOf(callers, JSON.stringify(["c", "claude-code"])), "9");
  assert.equal(numOf(callers, JSON.stringify(["c", "unknown"])), "1");
  assert.equal(callers.get(JSON.stringify(["c", "codex"])).type, "caller");
  assert.equal(callers.get(JSON.stringify(["c", "codex"])).label, "codex");

  const services = byId(cols[1].nodes);
  assert.equal(services.size, 2);
  assert.equal(numOf(services, JSON.stringify(["s", "codex"])), "10", "codex service 7+2+1");
  assert.equal(numOf(services, JSON.stringify(["s", "web"])), "12", "web service 5+3+4");
  assert.equal(services.get(JSON.stringify(["s", "codex"])).type, "service");
  assert.equal(services.get(JSON.stringify(["s", "codex"])).label, "codex", "service and caller may share label but not id");
  assert.equal(callers.has(JSON.stringify(["s", "codex"])), false);

  const lines = byId(cols[2].nodes);
  assert.equal(lines.size, 5, "4 configured lines + virtual 未送达");
  assert.equal(numOf(lines, JSON.stringify(["l", "codex", "codex"])), "7");
  assert.equal(numOf(lines, JSON.stringify(["l", "codex", "shared"])), "2", "codex service's shared line keeps its own count");
  assert.equal(numOf(lines, JSON.stringify(["l", "web", "shared"])), "8", "web service's shared line keeps its own count (5+3)");
  assert.equal(numOf(lines, JSON.stringify(["l", "web", "edge"])), "4");
  assert.equal(numOf(lines, JSON.stringify(["l", "codex", ""])), "1");
  assert.equal(lines.get(JSON.stringify(["l", "codex", "codex"])).label, "codex", "line shares label with caller/service");
  assert.equal(lines.get(JSON.stringify(["l", "codex", "codex"])).type, "line");
  assert.equal(lines.get(JSON.stringify(["l", "codex", "codex"])).active, true, "active line highlighted");
  assert.equal(lines.get(JSON.stringify(["l", "web", "shared"])).active, true);
  assert.equal(lines.get(JSON.stringify(["l", "codex", "shared"])).active, false);
  assert.equal(lines.get(JSON.stringify(["l", "codex", ""])).virtual, true);
  assert.equal(lines.get(JSON.stringify(["l", "codex", ""])).label, "未取得上游响应记录", "old data must fall back conservatively");
  assert.equal(scope.textContent.includes("未送达"), false, "retired wording absent from global graph");
  assert.ok(lines.get(JSON.stringify(["l", "codex", "shared"])).aria.startsWith("codex / shared：2 次"), "owner-prefixed aria for duplicate line name");
  assert.ok(lines.get(JSON.stringify(["l", "web", "shared"])).aria.startsWith("web / shared：8 次"));

  const paths = flowPaths(canvas);
  assert.equal(paths.length, 6, "6 distinct caller→service→line paths");
  const find = (caller, svc, line) => paths.find(p => p.ids[0][1] === caller && p.ids[1][1] === svc && (p.ids[2][2] ?? "") === line && p.ids[2][1] === svc);
  const p1 = find("codex", "codex", "codex"); assert.ok(p1, "codex→codex→codex path exists as three distinct ids");
  assert.deepEqual(p1.ids, [["c", "codex"], ["s", "codex"], ["l", "codex", "codex"]]);
  assert.equal(p1.visCls.includes("failed"), true, "1/7 failed path is red");
  const p2 = find("codex", "codex", "shared"); assert.ok(p2); assert.deepEqual(p2.ids[2], ["l", "codex", "shared"]);
  const p3 = find("unknown", "codex", ""); assert.ok(p3); assert.equal(p3.visCls.includes("undeliv"), true);
  const p4 = find("claude-code", "web", "shared"); assert.ok(p4);
  const p5 = find("claude-code", "web", "edge"); assert.ok(p5);
  const p6 = find("codex", "web", "shared"); assert.ok(p6); assert.equal(p6.ids[2][1], "web", "same line name resolves to web's line");
  assert.equal(p4.ids[2][1], "web", "same line name resolves to web's line");
  const hasCls = (p, c) => p.visCls.split(/\s+/).includes(c);
  assert.equal(hasCls(p1, "failed"), true); assert.equal(hasCls(p1, "recent"), true);
  assert.equal(hasCls(p2, "recent"), true); assert.equal(hasCls(p2, "failed"), false);
  assert.equal(hasCls(p6, "recent"), true); assert.equal(hasCls(p6, "failed"), false);
  assert.equal(hasCls(p3, "undeliv"), true); assert.equal(hasCls(p3, "failed"), false);
  // node totals equal sums over their paths
  assert.equal(numOf(callers, JSON.stringify(["c", "codex"])), String(7 + 2 + 3));
  assert.deepEqual(env.errors, []);
});

// --- 全局流向里的同名服务详情 + 各服务小图 ---
test("各服务小图与同名详情、点击进入服务", async () => {
  const f = fixtureGlobal();
  const env = await bootPanel(f);
  const scope = env.doc.querySelector(".dash-flow-section");
  const seg = scope.querySelector(".segmented"); assert.ok(seg, "dash flow segmented control");
  const servicesBtn = Array.from(seg.querySelectorAll("button")).find(b => b.dataset.mode === "services");
  env.click(servicesBtn);
  await env.waitFor(() => env.doc.querySelectorAll(".dash-flow-card").length === 2 && !env.doc.querySelector(".dash-flow-section .flow-canvas:not(.compact)"), 2000);
  await env.settle(8);
  assert.equal(env.getPref("dashFlowView"), "services", "view preference persisted");
  assert.equal(env.doc.querySelectorAll(".dash-flow-section .flow-canvas").length, 2, "one mini graph per service");
  const cards = Array.from(env.doc.querySelectorAll(".dash-flow-card"));
  assert.deepEqual(cards.map(c => c.querySelector("h3").textContent), ["codex", "web"]);
  assert.ok(cards[0].querySelector(".caption").textContent.includes("10 次"));
  assert.ok(cards[1].querySelector(".caption").textContent.includes("12 次"));
  const codexNodes = byId(flowNodes(cards[0]));
  assert.equal(codexNodes.size, 5, "codex mini: 2 callers + 2 lines + 未送达");
  assert.equal(numOf(codexNodes, JSON.stringify(["c", "codex"])), "9");
  assert.equal(numOf(codexNodes, JSON.stringify(["l", "codex", "codex"])), "7");
  assert.equal(numOf(codexNodes, JSON.stringify(["l", "codex", ""])), "1");
  const webNodes = byId(flowNodes(cards[1]));
  assert.equal(webNodes.size, 4, "web mini: 2 callers + 2 lines");
  assert.equal(numOf(webNodes, JSON.stringify(["l", "web", "shared"])), "8");
  // clicking any mini node opens that service
  env.click(codexNodes.get(JSON.stringify(["c", "codex"])).el);
  await env.waitFor(() => env.doc.getElementById("breadcrumb").textContent === "codex" && env.doc.querySelector("#flowSection .flow-canvas"), 2000);
  await env.settle(10);
  const detailScope = env.doc.getElementById("flowSection");
  const dcols = flowCols(detailScope);
  assert.deepEqual(dcols.map(c => c.title), ["调用方", "线路"]);
  const dc = byId(dcols[0].nodes), dl = byId(dcols[1].nodes);
  assert.equal(dc.has(JSON.stringify(["c", "codex"])), true);
  assert.equal(dl.has(JSON.stringify(["l", "codex", "codex"])), true, "caller and line with same label stay separate ids");
  assert.equal(numOf(dc, JSON.stringify(["c", "codex"])), "9");
  assert.equal(numOf(dl, JSON.stringify(["l", "codex", "codex"])), "7", "detail of codex service must not borrow web's shared counts");
  assert.equal(numOf(dl, JSON.stringify(["l", "codex", "shared"])), "2");
  assert.equal(numOf(dl, JSON.stringify(["l", "codex", ""])), "1");
  assert.equal(dl.get(JSON.stringify(["l", "codex", "codex"])).active, true);
  assert.equal(flowPaths(flowCanvasIn(detailScope)).length, 3);
  // back to dashboard keeps services view
  await goDashboard(env);
  assert.equal(env.doc.querySelectorAll(".dash-flow-card").length, 2, "services view retained after returning to dashboard");
  // clicking a web mini path also navigates
  const webCard = Array.from(env.doc.querySelectorAll(".dash-flow-card"))[1];
  const path = flowPaths(webCard.querySelector(".flow-canvas"))[0];
  env.click(path.hit);
  await env.waitFor(() => env.doc.getElementById("breadcrumb").textContent === "web" && env.doc.querySelector("#flowSection .flow-canvas"), 2000);
  assert.deepEqual(env.errors, []);
});

// --- 表格切换、窄屏、空态 ---
test("图表/表格切换、窄屏强制表格、无请求空态", async () => {
  const f = fixtureDetail();
  const env = await bootPanel(f);
  const scope = await openService(env, "api");
  assert.ok(flowCanvasIn(scope), "default is graph");
  assert.equal(flowTable(scope), null);
  const segBtns = Array.from(scope.querySelectorAll(".segmented button"));
  assert.deepEqual(segBtns.map(b => b.dataset.mode), ["graph", "table"]);
  env.click(segBtns.find(b => b.dataset.mode === "table"));
  await env.waitFor(() => flowTable(scope) && !flowCanvasIn(scope), 1500);
  assert.equal(env.getPref("flowMode"), "table");
  assert.equal(scope.querySelector(".flow-color").hidden, true, "color toggle hidden in table mode");
  assert.equal(Array.from(scope.querySelectorAll(".segmented button")).find(b => b.dataset.mode === "table").getAttribute("aria-pressed"), "true");
  const tbl = flowTable(scope);
  assert.equal(tbl.heads.length, 6);
  assert.deepEqual([tbl.heads[0], tbl.heads[1], tbl.heads[3], tbl.heads[4], tbl.heads[5]], ["调用方", "UA 规则", "请求", "失败", "最近出现"]);
  assert.match(tbl.heads[2], /最终(线路|落点)/, "final landing column wording");
  assert.equal(tbl.rows.length, 5, "table lists raw ua_lines rows including stale line cell");
  assert.deepEqual(tbl.rows.map(r => r[0].text), ["claude-code", "claude-code", "codex", "chrome", "无 UA"], "sorted by count desc; unknown labelled 无 UA");
  assert.equal(tbl.rows[0][2].text, "alpha");
  assert.equal(tbl.rows[0][1].pin, "beta", "rule column shows inferred target even when final line differs");
  assert.equal(tbl.rows[1][2].text, "removed", "stale line appears in raw table");
  assert.equal(tbl.rows[2][1].text, "—");
  assert.equal(tbl.rows[2][4].text, "2"); assert.equal(tbl.rows[2][4].cls.includes("bad"), true);
  assert.equal(tbl.rows[3][4].text, "0"); assert.equal(tbl.rows[3][4].cls.includes("bad"), false);
  assert.equal(tbl.rows[4][2].text.startsWith("未取得上游响应记录"), true, "old empty landing falls back conservatively in table");
  assert.ok(tbl.rows[4][2].text.includes("可能已处理，请先确认结果，不要直接重发"), "table carries conservative advice");
  assert.equal(tbl.rows[4][2].title.includes("可能已处理"), true);
  assert.equal(tbl.rows[4][2].cls.includes("bad"), true);
  assert.equal(scope.textContent.includes("未送达"), false, "retired wording absent from table view");
  assert.equal(tbl.rows[4][4].text, "2");
  assert.deepEqual(tbl.rows.map(r => r[3].text), ["30", "5", "4", "3", "2"]);
  assert.ok(/^\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}$/.test(tbl.rows[0][5].text), "last seen formatted dateTime");
  // swap back to graph
  env.click(Array.from(scope.querySelectorAll(".segmented button")).find(b => b.dataset.mode === "graph"));
  await env.waitFor(() => flowCanvasIn(scope) && !flowTable(scope), 1500);
  assert.equal(env.getPref("flowMode"), "graph");
  assert.equal(scope.querySelector(".flow-color").hidden, false);

  // narrow viewport defaults to table without overwriting saved preference, and still lets user view & interact with graph
  const narrow = await bootPanel({ ...fixtureDetail(), width: 640, prefs: { flowMode: "graph" } });
  const nScope = await openService(narrow, "api");
  assert.equal(narrow.doc.querySelector("#flowSection .flow-table") !== null, true, "narrow defaults to table");
  assert.equal(flowCanvasIn(nScope), null, "table mode shows table instead of canvas");
  assert.equal(nScope.querySelector(".flow-color").hidden, true, "color toggle hidden in table mode");
  assert.equal(narrow.getPref("flowMode"), "graph", "narrow default table does not overwrite saved preference");
  // Switch to graph explicitly on narrow -> graph renders inside inner horizontal scroller with interactions & color toggle
  envSwitch(narrow, nScope, "graph");
  await narrow.waitFor(() => flowCanvasIn(nScope), 1500);
  await narrow.settle(6);
  assert.ok(flowCanvasIn(nScope).parentNode.classList.contains("flow-scroll"), "narrow graph sits inside inner horizontal scroll container");
  assert.ok(nScope.querySelector(".flow-color").hidden === false, "按调用方着色 available in narrow graph mode");
  assert.ok(flowNodes(nScope).length >= 2, "narrow graph renders real nodes");
  // Exact 680px boundary also behaves identically (no off-by-one gap between CSS max-width:680 and JS)
  const exact680 = await bootPanel({ ...fixtureDetail(), width: 680, prefs: { flowMode: "graph" } });
  const edgeScope = await openService(exact680, "api");
  assert.ok(exact680.doc.querySelector("#flowSection .flow-table") !== null, "exact 680px matches CSS max-width boundary and defaults to table");
  envSwitch(exact680, edgeScope, "graph");
  await exact680.waitFor(() => flowCanvasIn(edgeScope), 1500);
  assert.ok(flowCanvasIn(edgeScope), "680px boundary also allows viewing graph");

  // empty state (service with no requests), even when table mode saved
  const quietGroup = service("quiet", [upstream("alpha")]);
  const quietStats = statsGroup("quiet", []);
  const emptyEnv = await bootPanel({ status: statusOf([quietGroup]), stats: statsOf([quietStats], { line_count: 1 }), prefs: { flowMode: "table" } });
  const eScope = await openService(emptyEnv, "quiet");
  assert.ok(eScope.querySelector(".flow-empty"), "empty state shown");
  assert.ok(eScope.querySelector(".flow-empty").textContent.includes("尚无请求"));
  assert.equal(eScope.querySelector(".flow-table"), null, "empty state beats table");
  assert.deepEqual(env.errors, []);
});

// --- 顶部 7 类截断：其他 N 类、失败/锁定优先保留、hover 合并名单 ---
test("调用方截断：其他 N 类与失败优先保留", async () => {
  const alpha = upstream("alpha", { priority: 10 });
  const group = service("many", [alpha], { active: "alpha" });
  const lines = [
    { ua: "a1", line: "alpha", count: 700 }, { ua: "a2", line: "alpha", count: 600 },
    { ua: "a3", line: "alpha", count: 500 }, { ua: "a4", line: "alpha", count: 400 },
    { ua: "a5", line: "alpha", count: 300 }, { ua: "a6", line: "alpha", count: 200 },
    { ua: "a7", line: "alpha", count: 100 }, { ua: "aaa-low", line: "alpha", count: 5, failed: 1 },
  ];
  const st = statsGroup("many", lines);
  const env = await bootPanel({ status: statusOf([group]), stats: statsOf([st], { line_count: 1 }) });
  const scope = await openService(env, "many");
  const cols = flowCols(scope);
  assert.equal(cols[0].count, "8", "header count = all caller classes");
  const nodes = cols[0].nodes;
  assert.equal(nodes.length, 7, "6 visible + one folded node");
  const map = byId(nodes);
  assert.equal(map.has(JSON.stringify(["more", "c"])), true);
  const more = map.get(JSON.stringify(["more", "c"]));
  assert.equal(more.label, "其他 2 类");
  assert.equal(more.merged, true);
  assert.equal(more.num, "300", "merged node = a6(200)+a7(100)");
  assert.equal(more.small, "a6、a7", "merged node tooltip/name list");
  assert.equal(map.has(JSON.stringify(["c", "a6"])), false, "a6 folded");
  assert.equal(map.has(JSON.stringify(["c", "a7"])), false, "a7 folded");
  assert.equal(map.has(JSON.stringify(["c", "aaa-low"])), true, "failing low-volume caller is kept visible");
  assert.equal(map.get(JSON.stringify(["c", "aaa-low"])).num, "5");
  assert.deepEqual(Array.from(map.values()).filter(n => n.type === "caller" && !n.merged).map(n => n.label), ["a1", "a2", "a3", "a4", "a5", "aaa-low"], "visible callers keep initial volume order; new/failing appended");
  const paths = flowPaths(flowCanvasIn(scope));
  assert.equal(paths.length, 7, "a1..a5, aaa-low, merged path; folded members not drawn individually");
  assert.equal(paths.some(p => p.ids[0][1] === "a6" || p.ids[0][1] === "a7"), false);
  const mergedPath = paths.find(p => p.ids[0][0] === "more");
  assert.ok(mergedPath, "folded callers route through 其他 node");
  assert.deepEqual(mergedPath.ids[0], ["more", "c"]);
  assert.equal(mergedPath.visCls.includes("failed"), false, "merged path has no failures (a6,a7 clean)");
  const lowPath = paths.find(p => p.ids[0][1] === "aaa-low");
  assert.ok(lowPath);
  assert.equal(lowPath.visCls.includes("failed"), true, "failing kept caller path red");
  assert.equal(mergedPath.visCls.includes("recent"), true);
  const lineAlpha = byId(cols[1].nodes).get(JSON.stringify(["l", "many", "alpha"]));
  assert.equal(lineAlpha.num, "2805");
  // hover merged shows merged list
  env.emit(more.el, "mouseover", { clientX: 100, clientY: 100 });
  const tip = env.doc.querySelector(".flow-tip");
  assert.ok(tip.textContent.includes("其他 2 类") && tip.textContent.includes("合并了：a6、a7"), "merged tooltip lists hidden callers: " + tip.textContent);
  assert.deepEqual(env.errors, []);
});

// --- 全局截断：服务/线路折叠、活动线路优先、合并数与路径 ---
test("全局截断：其他 N 个服务与线路、总请求保持", async () => {
  const groups = []; const stGroups = [];
  const volumes = { l1: 110, l2: 100, l3: 90, l4: 80, l5: 70, l6: 60, l7: 50, l8: 40, l9: 30, l10: 20, l11: 10 };
  const svcDefs = [
    ["s1", ["l1", "l2"]], ["s2", ["l3"]], ["s3", ["l4"]], ["s4", ["l5"]], ["s5", ["l6"]],
    ["s6", ["l7"]], ["s7", ["l8"]], ["s8", ["l9"]], ["s9", ["l10", "l11"]],
  ];
  for (const [name, lineNames] of svcDefs) {
    const ups = lineNames.map((l, i) => upstream(l, { priority: (i + 1) * 10 }));
    groups.push(service(name, ups, { active: lineNames[0] }));
    stGroups.push(statsGroup(name, lineNames.map(l => ({ ua: "curl", line: l, count: volumes[l] }))));
  }
  const status = statusOf(groups), stats = statsOf(stGroups, { line_count: 11 });
  const env = await bootPanel({ status, stats });
  const scope = env.doc.querySelector(".dash-flow-section");
  assert.ok(env.doc.querySelector(".dash-flow-section .caption").textContent.includes("660 次请求"), "grand total preserved after folding");
  const cols = flowCols(scope);
  assert.deepEqual(cols.map(c => c.title), ["调用方", "服务", "线路"]);
  assert.deepEqual(cols.map(c => c.count), ["1", "9", "11"]);
  const services = byId(cols[1].nodes), lines = byId(cols[2].nodes), callers = byId(cols[0].nodes);
  assert.equal(services.size, 8, "7 kept services + merged");
  assert.equal(lines.size, 10, "9 kept lines + merged");
  assert.equal(numOf(callers, JSON.stringify(["c", "curl"])), "660");
  const moreSvc = services.get(JSON.stringify(["more", "个服务"]));
  assert.ok(moreSvc, "merged services node");
  assert.equal(moreSvc.label, "其他 2 个服务");
  assert.equal(moreSvc.merged, true);
  assert.equal(moreSvc.num, "60", "s8(30)+s9(30)");
  assert.equal(services.has(JSON.stringify(["s", "s8"])), false);
  assert.equal(services.has(JSON.stringify(["s", "s9"])), false);
  for (let i = 1; i <= 7; i++) assert.equal(services.has(JSON.stringify(["s", "s" + i])), true, "top-volume services kept: s" + i);
  const moreLine = lines.get(JSON.stringify(["more", "条线路"]));
  assert.ok(moreLine, "merged lines node");
  assert.equal(moreLine.label, "其他 2 条线路");
  assert.equal(moreLine.num, "110", "folded l2(100) + l11(10)");
  assert.equal(lines.has(JSON.stringify(["l", "s1", "l2"])), false, "inactive l2 folded despite volume");
  assert.equal(lines.has(JSON.stringify(["l", "s9", "l11"])), false);
  assert.equal(lines.get(JSON.stringify(["l", "s9", "l10"])).active, true, "active line l10 stays visible");
  assert.equal(lines.get(JSON.stringify(["l", "s1", "l1"])).active, true);
  assert.equal(lines.get(JSON.stringify(["l", "s2", "l3"])).active, true);
  const paths = flowPaths(flowCanvasIn(scope));
  assert.equal(paths.length, 11, "11 distinct folded paths");
  const idsKey = p => p.ids.map(id => id.join("/")).join(">");
  const byKey = new Map(paths.map(p => [idsKey(p), p]));
  assert.ok(byKey.has("c/curl>s/s1>l/s1/l1"), "curl→s1→l1 kept");
  assert.ok(byKey.has("c/curl>s/s1>more/条线路"), "curl→s1→folded l2 becomes more-line path");
  assert.ok(byKey.has("c/curl>more/个服务>l/s8/l9"), "folded s8 keeps line l9 under more-service");
  assert.ok(byKey.has("c/curl>more/个服务>l/s9/l10"), "folded s9 keeps active line l10");
  assert.ok(byKey.has("c/curl>more/个服务>more/条线路"), "folded s9→l11 routes into more-line");
  const foldedSum = paths.filter(p => p.ids.some(id => id[0] === "more")).reduce((n, p) => n + Number(p.vis.getAttribute("stroke-width")) * 0 + 0, 0); // widths only; counts checked via nodes
  void foldedSum;
  // hover merged nodes reveals merged list in tooltip
  env.emit(moreSvc.el, "mouseover", { clientX: 100, clientY: 100 });
  const tip = env.doc.querySelector(".flow-tip");
  assert.ok(tip.textContent.includes("合并了：s8、s9"), "merged services tooltip: " + tip.textContent);
  env.emit(moreLine.el, "mouseover", { clientX: 100, clientY: 100 });
  assert.ok(tip.textContent.includes("合并了：s1 / l2、s9 / l11"), "merged lines tooltip: " + tip.textContent);
  assert.deepEqual(env.errors, []);
});

// --- 未归类：other / unknown / 空 UA 独立节点、不吃规则图钉 ---
test("未归类调用方：其他/无 UA 独立节点与规则不命中", async () => {
  const alpha = upstream("alpha", { priority: 10 });
  const beta = upstream("beta", { priority: 20 });
  const group = service("u", [alpha, beta], { active: "alpha", rules: [{ match: "regex:.*", line: "alpha", comment: "任何真实调用方" }] });
  const st = statsGroup("u", [
    { ua: "curl", line: "alpha", count: 4 },
    { ua: "python", line: "beta", count: 2, failed: 1 },
    { ua: "other", line: "alpha", count: 1 },
    { ua: "unknown", line: "beta", count: 1 },
    { ua: "", line: "beta", count: 1 },
  ]);
  const env = await bootPanel({ status: statusOf([group]), stats: statsOf([st], { line_count: 2 }) });
  const scope = await openService(env, "u");
  const cols = flowCols(scope);
  assert.equal(cols[0].count, "5");
  assert.equal(cols[0].nodes.length, 5);
  const map = byId(cols[0].nodes);
  const curl = map.get(JSON.stringify(["c", "curl"])); assert.ok(curl); assert.equal(curl.num, "4"); assert.equal(curl.pin, "→ alpha", "real caller pinned by regex rule");
  const python = map.get(JSON.stringify(["c", "python"])); assert.ok(python); assert.equal(python.num, "2"); assert.equal(python.pin, "→ alpha");
  const other = map.get(JSON.stringify(["c", "other"])); assert.ok(other, "other bucket is its own caller node");
  assert.equal(other.label, "其他"); assert.equal(other.num, "1"); assert.equal(other.pin, "", "other bucket is not pinned by UA rules");
  const unknown = map.get(JSON.stringify(["c", "unknown"])); assert.ok(unknown);
  assert.equal(unknown.label, "无 UA"); assert.equal(unknown.num, "1"); assert.equal(unknown.pin, "");
  const blank = map.get(JSON.stringify(["c", ""])); assert.ok(blank, "empty ua is its own bucket, not merged with unknown");
  assert.equal(blank.label, "无 UA"); assert.equal(blank.num, "1"); assert.equal(blank.pin, "");
  const lines = byId(cols[1].nodes);
  assert.equal(numOf(lines, JSON.stringify(["l", "u", "alpha"])), "5");
  assert.equal(numOf(lines, JSON.stringify(["l", "u", "beta"])), "4");
  assert.equal(lines.get(JSON.stringify(["l", "u", "alpha"])).pin, "1", "one rule targets alpha");
  assert.equal(lines.get(JSON.stringify(["l", "u", "beta"])).pin, "");
  const paths = flowPaths(flowCanvasIn(scope));
  assert.equal(paths.length, 5);
  const py = paths.find(p => p.ids[0][1] === "python");
  assert.equal(py.visCls.includes("failed"), true, "python 1/2 failed");
  assert.equal(py.visCls.includes("cc"), false);
  // table also marks unclassified UA rule cell as —
  env.click(Array.from(scope.querySelectorAll(".segmented button")).find(b => b.dataset.mode === "table"));
  await env.waitFor(() => flowTable(scope), 1000);
  const tbl = flowTable(scope);
  const rowOf = ua => tbl.rows.find(r => r[0].text === (ua === "unknown" || ua === "" ? "无 UA" : ua === "other" ? "其他" : ua));
  assert.equal(rowOf("other")[1].text, "—");
  assert.equal(rowOf("unknown")[1].text, "—");
  assert.equal(rowOf("curl")[1].pin, "alpha");
  assert.deepEqual(env.errors, []);
});

// --- 轮询：新调用方追加、顺序粘性、"+N 新" 确认、光点/失败、首轮无光点 ---
test("轮询更新：新调用方粘性追加、+N 新确认、光点与基线", async () => {
  const alpha = upstream("alpha", { priority: 10 });
  const group = service("live", [alpha], { active: "alpha" });
  const st = statsGroup("live", [
    { ua: "codex", line: "alpha", count: 10, failed: 0 },
    { ua: "claude-code", line: "alpha", count: 8, failed: 0 },
  ]);
  const env = await bootPanel({ status: statusOf([group]), stats: statsOf([st], { line_count: 1 }) });
  const scope = await openService(env, "live");
  let cols = flowCols(scope);
  assert.deepEqual(cols[0].nodes.map(n => n.label), ["codex", "claude-code"], "initial order by volume");
  assert.equal(cols[0].nodes.some(n => n.newTag), false, "first poll callers are baseline, not new");
  assert.equal(cols[0].newc, null);
  assert.equal(flowPaths(flowCanvasIn(scope)).reduce((n, p) => n + p.dots.length, 0), 0, "first poll has no fresh dots");

  // second poll: a high-volume newcomer appears after baseline; counts increase
  const st2 = statsGroup("live", [
    { ua: "codex", line: "alpha", count: 12, failed: 1 },
    { ua: "claude-code", line: "alpha", count: 9, failed: 0 },
    { ua: "z-new", line: "alpha", count: 100, failed: 0 },
  ]);
  env.stats = statsOf([st2], { line_count: 1 });
  await env.poll(() => flowCols(scope)[0].nodes.length === 3);
  cols = flowCols(scope);
  assert.deepEqual(cols[0].nodes.map(n => n.label), ["codex", "claude-code", "z-new"], "newcomer appended, existing order not reshuffled by volume");
  assert.equal(cols[0].newc, "+1 新", "column head shows +1 新");
  const zNode = byId(cols[0].nodes).get(JSON.stringify(["c", "z-new"]));
  assert.ok(zNode, "new caller node");
  assert.equal(zNode.newTag, "新", "new caller carries 新 badge");
  assert.equal(zNode.num, "100");
  let canvas = flowCanvasIn(scope);
  let paths = flowPaths(canvas);
  const codexPath = paths.find(p => p.ids[0][1] === "codex"); assert.ok(codexPath);
  assert.equal(codexPath.visCls.includes("fresh"), true, "incremented path is fresh");
  assert.equal(codexPath.dots.length, 2, "+2 completed → 2 dots");
  assert.equal(codexPath.dots[0].classList.contains("bad"), true, "first dot red (one failure arrived)");
  assert.ok(codexPath.dots[0].querySelector("animateMotion"), "dot carries animateMotion");
  assert.equal(codexPath.visCls.includes("failed"), true, "1/12=8.3% ≥5% path red");
  const claudePath = paths.find(p => p.ids[0][1] === "claude-code"); assert.ok(claudePath);
  assert.equal(claudePath.visCls.includes("fresh"), true);
  assert.equal(claudePath.dots.length, 1);
  const zPath = paths.find(p => p.ids[0][1] === "z-new"); assert.ok(zPath);
  assert.equal(zPath.visCls.includes("fresh"), true);
  assert.equal(zPath.dots.length, 3, "capped at 3 dots");
  const legend = canvas.querySelector(".flow-legend").textContent;
  assert.ok(legend.includes("光点 = 刚完成的请求"), "legend explains dots");

  // acknowledge by hovering the newcomer: badge and head count disappear; later polls do not resurface it
  env.emit(zNode.el, "mouseover", { clientX: 150, clientY: 150 });
  await env.settle(4);
  cols = flowCols(scope);
  const zAck = byId(cols[0].nodes).get(JSON.stringify(["c", "z-new"]));
  assert.equal(zAck.newTag, null, "hover acknowledges 新 badge");
  assert.equal(cols[0].newc, null, "column +N 新 cleared after ack");
  env.emit(flowCanvasIn(scope), "mouseleave", {});
  await env.poll(() => true);
  cols = flowCols(scope);
  const zAfter = byId(cols[0].nodes).get(JSON.stringify(["c", "z-new"]));
  assert.ok(zAfter, "acknowledged caller remains");
  assert.equal(zAfter.newTag, null, "ack persists across redraw");
  assert.equal(cols[0].newc, null);
  assert.deepEqual(cols[0].nodes.map(n => n.label), ["codex", "claude-code", "z-new"], "order still sticky after polls");
  assert.deepEqual(env.errors, []);
});

// --- 按调用方着色开关（仅浏览器偏好）---
test("按调用方着色开关：仅正常近期线路着色，红色仍只表示失败", async () => {
  const f = fixtureDetail();
  const env = await bootPanel(f);
  const scope = await openService(env, "api");
  let canvas = flowCanvasIn(scope);
  const box = scope.querySelector(".flow-color input");
  assert.ok(box, "color toggle present");
  assert.equal(box.checked, false);
  assert.ok(canvas.querySelector(".flow-legend").textContent.includes("橙 = 已连通但端点异常"));
  assert.equal(flowPaths(canvas).some(p => p.visCls.includes("cc")), false, "status mode default");
  box.checked = true;
  env.emit(box, "change", {});
  await env.waitFor(() => flowPaths(flowCanvasIn(scope)).some(p => p.visCls.includes("cc")), 1500);
  canvas = flowCanvasIn(scope);
  assert.equal(env.getPref("flowColorBy"), "caller", "preference stored only in localStorage");
  assert.equal(box.checked, true);
  const paths = flowPaths(canvas);
  const claudeP = paths.find(p => p.ids[0][1] === "claude-code");
  assert.equal(claudeP.visCls.includes("cc"), true, "normal recent path gets caller hue");
  assert.ok(claudeP.hue !== "", "hue custom property set");
  const codexP = paths.find(p => p.ids[0][1] === "codex");
  assert.equal(codexP.visCls.includes("cc"), false, "failed path stays red, not caller-colored");
  const chromeP = paths.find(p => p.ids[0][1] === "chrome");
  assert.equal(chromeP.visCls.includes("cc"), false, "old path not caller-colored");
  const unknownP = paths.find(p => p.ids[0][1] === "unknown");
  assert.equal(unknownP.visCls.includes("cc"), false, "undelivered path not caller-colored");
  const legend = canvas.querySelector(".flow-legend").textContent;
  assert.ok(legend.includes("颜色 = 调用方（红色只表示失败）"));
  assert.equal(legend.includes("橙 = 已连通但端点异常"), false);
  assert.deepEqual(env.errors, []);
});


// --- 结果未知 / 明确未建连 / 超时与混合分类：单服务真实 DOM ---
test("结果未知/明确未建连/超时与混合分类：单服务图例、节点、提示、表格与失败分离", async () => {
  const f = fixtureOutcomes();
  const env = await bootPanel(f);
  const hasCls = (p, c) => p.visCls.split(/\s+/).includes(c);
  const tipText = () => env.doc.querySelector(".flow-tip").textContent;
  const legendPair = canvas => {
    const items = legendItems(canvas);
    const failed = items.find(i => i.text === "红 = 失败 ≥5%");
    const undeliv = items.find(i => i.text.includes("红虚线 = 未取得上游响应记录"));
    assert.ok(failed && failed.cls.includes("failed"), "legend failed sample present");
    assert.ok(undeliv && undeliv.cls.includes("undeliv"), "legend undelivered sample present");
    assert.notEqual(failed.el, undeliv.el, "failed and missing-response legend entries must be distinct DOM items");
    assert.ok(undeliv.text.includes("结果未知") && undeliv.text.includes("勿盲目重发"));
    assert.equal(undeliv.cls.includes("failed"), false);
    return { failed, undeliv };
  };

  // 1) result_unknown with failed counts + real line failed 80%
  let scope = await openService(env, "ru");
  let canvas = flowCanvasIn(scope);
  let nodes = byId(flowCols(scope)[1].nodes);
  let virt = nodes.get(JSON.stringify(["l", "ru", ""]));
  assert.ok(virt, "ru virtual landing node");
  assert.equal(virt.label, "结果未知", "result_unknown must not degrade to generic 未取得上游响应记录");
  assert.equal(virt.virtual, true); assert.equal(virt.num, "2");
  assert.equal(/\b(failed|unhealthy|unreachable)\b/.test(virt.cls), false, "virtual node status class must not be merged into failed/unhealthy");
  assert.equal(virt.small, "没有收到上游响应，处理结果未知。可能已处理，请先确认结果，不要直接重发。");
  assert.ok(virt.aria.includes("结果未知：2 次，失败 2"), virt.aria);
  const alphaRu = nodes.get(JSON.stringify(["l", "ru", "alpha"])); assert.ok(alphaRu); assert.equal(alphaRu.active, true);
  assert.ok(alphaRu.small.includes("可用"), "real line healthy status is untouched by missing-response classification");
  legendPair(canvas);
  let paths = flowPaths(canvas);
  const pRuFail = paths.find(p => p.ids[1][2] === "alpha"); assert.ok(pRuFail);
  const pRuVirt = paths.find(p => p.ids[1][2] === ""); assert.ok(pRuVirt);
  assert.equal(hasCls(pRuFail, "failed"), true, "80% failed real line is failed-red");
  assert.equal(hasCls(pRuVirt, "undeliv"), true, "result_unknown path stays missing-response");
  assert.equal(hasCls(pRuVirt, "failed"), false, "failed count must not turn result_unknown into failed-red");
  assert.equal(paths.filter(p => hasCls(p, "failed")).length, 1);
  env.emit(virt.el, "mouseover", { clientX: 120, clientY: 120 });
  const ruTitle = env.doc.querySelector(".flow-tip").querySelector("h4").textContent;
  assert.equal(ruTitle, "结果未知");
  assert.ok(tipText().includes("没有收到上游响应，处理结果未知。可能已处理，请先确认结果，不要直接重发。"));
  assert.ok(tipText().includes("客户端主动取消不计入此列"));
  env.emit(canvas, "mouseleave", {});
  assert.equal(scope.textContent.includes("未送达"), false, "retired 未送达 wording absent from result_unknown view");
  await switchFlowMode(env, scope, "table");
  let tbl = flowTable(scope);
  assert.ok(tbl.heads.includes("最终落点") && tbl.heads.includes("失败"));
  assert.equal(tbl.rows.length, 2);
  const rowRuVirt = tbl.rows.find(r => r[0].text === "claude-code"); assert.ok(rowRuVirt);
  assert.equal(rowRuVirt[2].label, "结果未知");
  assert.ok(rowRuVirt[2].text.includes("可能已处理，请先确认结果，不要直接重发"), rowRuVirt[2].text);
  assert.ok(rowRuVirt[2].title.includes("可能已处理"));
  assert.equal(rowRuVirt[4].text, "2");
  assert.equal(rowRuVirt[2].cls.includes("bad"), true); assert.equal(rowRuVirt[4].cls.includes("bad"), true);
  assert.notEqual(rowRuVirt[2].label, rowRuVirt[4].text, "outcome label and failed count stay separate in table");
  assert.equal(scope.textContent.includes("未送达"), false);
  await switchFlowMode(env, scope, "graph");

  // 2) explicit connect_failed
  scope = await openService(env, "cf");
  canvas = flowCanvasIn(scope);
  nodes = byId(flowCols(scope)[1].nodes);
  virt = nodes.get(JSON.stringify(["l", "cf", ""])); assert.ok(virt);
  assert.equal(virt.label, "连接未建立", "explicit connect_failed must use exact label");
  assert.equal(virt.small, "到上游的连接未建立，没有收到上游响应。");
  assert.ok(virt.aria.includes("连接未建立：3 次，失败 3"), virt.aria);
  legendPair(canvas);
  paths = flowPaths(canvas);
  const pCfVirt = paths.find(p => p.ids[1][2] === ""); assert.ok(pCfVirt);
  assert.equal(hasCls(pCfVirt, "undeliv"), true);
  assert.equal(hasCls(pCfVirt, "failed"), false, "connect_failed with failed count must not merge into failed-red");
  assert.equal(paths.filter(p => hasCls(p, "failed")).length, 0, "no real failed line here");
  env.emit(virt.el, "mouseover", { clientX: 120, clientY: 120 });
  assert.equal(env.doc.querySelector(".flow-tip").querySelector("h4").textContent, "连接未建立");
  assert.ok(tipText().includes("到上游的连接未建立，没有收到上游响应。"));
  assert.equal(tipText().includes("可能已处理"), false, "connect_failed advice must not borrow result-unknown advice");
  env.emit(canvas, "mouseleave", {});
  await switchFlowMode(env, scope, "table");
  tbl = flowTable(scope);
  const rowCfVirt = tbl.rows.find(r => r[0].text === "codex"); assert.ok(rowCfVirt);
  assert.equal(rowCfVirt[2].label, "连接未建立");
  assert.ok(rowCfVirt[2].text.startsWith("连接未建立到上游的连接未建立，没有收到上游响应。"), rowCfVirt[2].text);
  assert.equal(rowCfVirt[2].text.includes("结果未知"), false);
  assert.equal(rowCfVirt[2].text.includes("可能已处理"), false);
  assert.equal(rowCfVirt[2].text.includes("未取得上游响应记录"), false);
  assert.equal(rowCfVirt[4].text, "3");
  assert.equal(rowCfVirt[2].cls.includes("bad"), true);
  await switchFlowMode(env, scope, "graph");

  // 3) mixed categories (inside one cell and between cells) → conservative fallback
  scope = await openService(env, "mx");
  canvas = flowCanvasIn(scope);
  nodes = byId(flowCols(scope)[1].nodes);
  virt = nodes.get(JSON.stringify(["l", "mx", ""])); assert.ok(virt);
  assert.match(virt.label, /^结果不一/, "disagreeing categories aggregate to an explicit mixed label, never one single category");
  for (const one of ["结果未知", "连接未建立", "未取得上游响应记录", "本地拒绝", "应答后中断", "有上游响应记录", "未送达", "已失败"]) assert.notEqual(virt.label, one, "mixed aggregation must not be merged into single outcome " + one);
  assert.equal(virt.num, "3");
  assert.ok(virt.small.includes("部分请求没有收到上游响应，处理结果未知。可能已处理，请先确认结果，不要直接重发。"), virt.small);
  assert.ok(virt.aria.startsWith(virt.label + "：3 次，失败 3"), virt.aria);
  assert.equal(/\b(failed|unhealthy)\b/.test(virt.cls), false);
  paths = flowPaths(canvas);
  assert.equal(paths.length, 2);
  assert.equal(paths.every(p => hasCls(p, "undeliv") && !hasCls(p, "failed")), true);
  env.emit(virt.el, "mouseover", { clientX: 120, clientY: 120 });
  assert.equal(env.doc.querySelector(".flow-tip").querySelector("h4").textContent, virt.label);
  assert.ok(tipText().includes("部分请求没有收到上游响应，处理结果未知。可能已处理，请先确认结果，不要直接重发。"));
  assert.equal(tipText().includes("连接未建立"), false, "mixed node must not borrow the single connect_failed label");
  env.emit(canvas, "mouseleave", {});
  await switchFlowMode(env, scope, "table");
  tbl = flowTable(scope);
  assert.equal(tbl.rows.length, 2);
  const rowMxMix = tbl.rows.find(r => r[0].text === "curl"); assert.ok(rowMxMix);
  const rowMxRu = tbl.rows.find(r => r[0].text === "python"); assert.ok(rowMxRu);
  assert.equal(rowMxMix[2].label, "未取得上游响应记录", "mixed cell inside table falls back conservatively");
  assert.ok(rowMxMix[2].text.includes("可能已处理，请先确认结果，不要直接重发"), rowMxMix[2].text);
  assert.equal(rowMxRu[2].label, "结果未知", "pure result_unknown row keeps its own label in table");
  assert.ok(rowMxRu[2].text.includes("可能已处理，请先确认结果，不要直接重发"), rowMxRu[2].text);
  assert.notEqual(rowMxMix[2].label, rowMxRu[2].label, "table must not flatten mixed rows into one label");
  assert.equal(tbl.el.textContent.includes("连接未建立"), false, "mixed rows do not advertise connect_failed as a whole-page label");
  assert.equal(tbl.el.textContent.includes("未送达"), false);
  assert.equal(tbl.el.textContent.includes("已失败"), false);
  await switchFlowMode(env, scope, "graph");

  // 4) unsupported timeout key → conservative fallback, not mislabeled connect_failed or plain 超时
  scope = await openService(env, "to");
  canvas = flowCanvasIn(scope);
  nodes = byId(flowCols(scope)[1].nodes);
  virt = nodes.get(JSON.stringify(["l", "to", ""])); assert.ok(virt);
  assert.equal(virt.label, "未取得上游响应记录");
  assert.ok(virt.small.includes("可能已处理") && virt.small.includes("不要直接重发"));
  assert.ok(virt.aria.includes("未取得上游响应记录：1 次，失败 1"), virt.aria);
  env.emit(virt.el, "mouseover", { clientX: 120, clientY: 120 });
  assert.equal(env.doc.querySelector(".flow-tip").querySelector("h4").textContent, "未取得上游响应记录");
  assert.ok(tipText().includes("可能已处理") && tipText().includes("不要直接重发"));
  env.emit(canvas, "mouseleave", {});
  await switchFlowMode(env, scope, "table");
  tbl = flowTable(scope);
  const rowTo = tbl.rows.find(r => r[0].text === "chrome"); assert.ok(rowTo);
  assert.equal(rowTo[2].label, "未取得上游响应记录", "timeout outcome key falls back conservatively");
  assert.equal(rowTo[2].text.startsWith("超时"), false, "timeout key is not guessed as a display label");
  assert.ok(rowTo[2].text.includes("可能已处理，请先确认结果，不要直接重发"));
  assert.equal(rowTo[4].text, "1");
  assert.deepEqual(env.errors, []);
});

// --- 全局 outcome 分类：每服务隔离、图例、路径不与失败合并 ---
test("结果未知/未建连/混合：全局图例、每服务虚拟节点与路径不误合并", async () => {
  const f = fixtureOutcomes();
  const env = await bootPanel(f);
  const scope = env.doc.querySelector(".dash-flow-section");
  const canvas = flowCanvasIn(scope);
  const hasCls = (p, c) => p.visCls.split(/\s+/).includes(c);
  assert.ok(scope.querySelector(".caption").textContent.includes("16 次请求"));
  const cols = flowCols(scope);
  assert.deepEqual(cols.map(c => c.title), ["调用方", "服务", "线路"]);
  assert.deepEqual(cols.map(c => c.count), ["5", "4", "4"]);
  const callers = byId(cols[0].nodes), services = byId(cols[1].nodes), lines = byId(cols[2].nodes);
  assert.equal(numOf(callers, JSON.stringify(["c", "codex"])), "8");
  assert.equal(numOf(callers, JSON.stringify(["c", "claude-code"])), "4");
  assert.equal(numOf(callers, JSON.stringify(["c", "curl"])), "2");
  assert.equal(numOf(callers, JSON.stringify(["c", "python"])), "1");
  assert.equal(numOf(callers, JSON.stringify(["c", "chrome"])), "1");
  assert.equal(numOf(services, JSON.stringify(["s", "ru"])), "7");
  assert.equal(numOf(services, JSON.stringify(["s", "cf"])), "5");
  assert.equal(numOf(services, JSON.stringify(["s", "mx"])), "3");
  assert.equal(numOf(services, JSON.stringify(["s", "to"])), "1");
  assert.equal(lines.size, 8, "4 configured lines + 4 per-service virtual landing nodes");
  const ruVirt = lines.get(JSON.stringify(["l", "ru", ""])); assert.ok(ruVirt);
  const cfVirt = lines.get(JSON.stringify(["l", "cf", ""])); assert.ok(cfVirt);
  const mxVirt = lines.get(JSON.stringify(["l", "mx", ""])); assert.ok(mxVirt);
  const toVirt = lines.get(JSON.stringify(["l", "to", ""])); assert.ok(toVirt);
  assert.equal(ruVirt.label, "结果未知"); assert.equal(ruVirt.num, "2"); assert.equal(ruVirt.small, "ru · 结果未知");
  assert.ok(ruVirt.aria.startsWith("ru / 结果未知：2 次，失败 2"), ruVirt.aria);
  assert.equal(cfVirt.label, "连接未建立"); assert.equal(cfVirt.num, "3"); assert.equal(cfVirt.small, "cf · 连接未建立");
  assert.ok(cfVirt.aria.startsWith("cf / 连接未建立：3 次，失败 3"), cfVirt.aria);
  assert.match(mxVirt.label, /^结果不一/, "global mixed node uses an explicit mixed label");
  assert.equal(mxVirt.num, "3"); assert.equal(mxVirt.small, "mx · " + mxVirt.label);
  assert.ok(mxVirt.aria.startsWith("mx / " + mxVirt.label + "：3 次，失败 3"), mxVirt.aria);
  for (const id of [ruVirt, cfVirt, mxVirt, toVirt]) assert.equal(/\b(failed|unhealthy|unreachable)\b/.test(id.cls), false, "virtual status class must not merge failed/unhealthy");
  assert.equal(toVirt.label, "未取得上游响应记录"); assert.equal(toVirt.num, "1"); assert.equal(toVirt.small, "to · 未取得上游响应记录");
  assert.ok(toVirt.aria.startsWith("to / 未取得上游响应记录：1 次，失败 1"), toVirt.aria);
  assert.notEqual(mxVirt.id, toVirt.id, "same fallback label in different services must not share a virtual node");
  assert.ok(mxVirt.el !== toVirt.el);
  assert.equal(scope.textContent.includes("未送达"), false, "retired 未送达 wording absent from global graph");
  assert.equal(flowNodes(scope).some(n => n.label === "未送达"), false);
  // legend entries distinct
  const items = legendItems(canvas);
  const failItem = items.find(i => i.text === "红 = 失败 ≥5%");
  const undelivItem = items.find(i => i.text.includes("红虚线 = 未取得上游响应记录"));
  assert.ok(failItem && failItem.cls.includes("failed"));
  assert.ok(undelivItem && undelivItem.cls.includes("undeliv"));
  assert.notEqual(failItem.el, undelivItem.el);
  assert.equal(undelivItem.text.includes("未送达"), false);
  // paths: one failed real line, virtual paths undeliv only
  const paths = flowPaths(canvas);
  assert.equal(paths.length, 7);
  assert.equal(paths.filter(p => hasCls(p, "failed")).length, 1, "only the 80% failed real line is failed-red");
  assert.equal(paths.filter(p => hasCls(p, "undeliv")).length, 5, "five undelivered caller paths (ru, cf, mx×2, to) stay undeliv");
  assert.equal(paths.some(p => hasCls(p, "failed") && hasCls(p, "undeliv")), false, "failed and missing-response tiers never combine");
  const findPath = (caller, svc, line) => paths.find(p => p.ids[0][1] === caller && p.ids[1][1] === svc && (p.ids[2][2] ?? "") === line);
  const pRuFail = findPath("codex", "ru", "alpha"); assert.ok(pRuFail); assert.equal(hasCls(pRuFail, "failed"), true);
  const pRuVirt = findPath("claude-code", "ru", ""); assert.ok(pRuVirt); assert.deepEqual(pRuVirt.ids[2], ["l", "ru", ""]); assert.equal(hasCls(pRuVirt, "failed"), false);
  const pCfVirt = findPath("codex", "cf", ""); assert.ok(pCfVirt); assert.deepEqual(pCfVirt.ids[2], ["l", "cf", ""]); assert.equal(hasCls(pCfVirt, "undeliv"), true); assert.equal(hasCls(pCfVirt, "failed"), false);
  const pMx1 = findPath("curl", "mx", ""); const pMx2 = findPath("python", "mx", ""); assert.ok(pMx1 && pMx2); assert.deepEqual(pMx1.ids[2], ["l", "mx", ""]); assert.deepEqual(pMx2.ids[2], ["l", "mx", ""]);
  const pTo = findPath("chrome", "to", ""); assert.ok(pTo); assert.deepEqual(pTo.ids[2], ["l", "to", ""]);
  // hover tooltips per service
  const tip = env.doc.querySelector(".flow-tip");
  env.emit(ruVirt.el, "mouseover", { clientX: 200, clientY: 120 });
  assert.equal(tip.querySelector("h4").textContent, "ru / 结果未知");
  assert.ok(tip.textContent.includes("可能已处理，请先确认结果，不要直接重发。"));
  assert.ok(tip.textContent.includes("客户端主动取消不计入此列"));
  env.emit(canvas, "mouseleave", {});
  env.emit(cfVirt.el, "mouseover", { clientX: 200, clientY: 120 });
  assert.equal(tip.querySelector("h4").textContent, "cf / 连接未建立");
  assert.ok(tip.textContent.includes("到上游的连接未建立，没有收到上游响应。"));
  assert.equal(tip.querySelector(".foot").textContent.includes("可能已处理"), false, "connect_failed tooltip must not borrow result-unknown advice");
  env.emit(canvas, "mouseleave", {});
  env.emit(mxVirt.el, "mouseover", { clientX: 200, clientY: 120 });
  assert.equal(tip.querySelector("h4").textContent, "mx / " + mxVirt.label);
  assert.ok(tip.textContent.includes("部分请求没有收到上游响应，处理结果未知。可能已处理，请先确认结果，不要直接重发。"));
  assert.equal(tip.querySelector(".foot").textContent.includes("连接未建立"), false, "mixed global tooltip must not borrow connect_failed advice/label");
  env.emit(canvas, "mouseleave", {});
  env.emit(toVirt.el, "mouseover", { clientX: 200, clientY: 120 });
  assert.equal(tip.querySelector("h4").textContent, "to / 未取得上游响应记录");
  assert.ok(tip.textContent.includes("可能已处理，请先确认结果，不要直接重发。"));
  env.emit(canvas, "mouseleave", {});
  assert.deepEqual(env.errors, []);
});

// ---------------------------------------------------------------------------
// Runner
// ---------------------------------------------------------------------------
if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const shownIndex = process.env.LINKGATE_INDEX_FILE || INDEX;
  console.log(`Linkgate 桑基图行为守卫 · ${path.relative(process.cwd(), shownIndex) || shownIndex}`);
  let passed = 0, failed = 0; const failures = [];
  for (const t of TESTS) {
    try {
      await t.fn(); passed++; console.log("✓ " + t.name);
    } catch (err) {
      failed++; failures.push({ name: t.name, err });
      console.log("✗ " + t.name);
      console.log(String(err && err.stack || err).split("\n").slice(0, 7).map(l => "    " + l).join("\n"));
    }
  }
  console.log(`\n通过 ${passed} / ${TESTS.length}${failed ? `，失败 ${failed}` : ""}`);
  if (failed) process.exitCode = 1;
}
