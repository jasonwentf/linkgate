#!/usr/bin/env node
/*
 * Offline regression for route (upstream) advanced editor field contract:
 * full probe controls (replacement merge), keep_client_host, tls_server_name,
 * read-only tls_ca_file, failure_statuses three-state, custom kind, explicit
 * false/0 & inheritance, changed-only PUT with draft-open If-Match ticket,
 * high-risk probe.method confirmation, and per-attempt TLS risk re-confirmation.
 *
 * Uses Node's vm + DOM/fetch harness from scripts/flow-regression.mjs.
 * No server, browser, network or real config files are touched.
 *
 * Run: node internal/ui/upstream_editor_test.mjs
 */
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { bootPanel, openService, service, statusOf, statsOf } from "../../scripts/flow-regression.mjs";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const INDEX = process.env.LINKGATE_INDEX_FILE || path.join(HERE, "assets", "index.html");
const UPSTREAMS_PATH = "/groups/alpha/upstreams";

let passed = 0, failed = 0;
const failures = [];
async function test(name, fn) {
  try {
    await fn();
    passed++;
    console.log("ok - " + name);
  } catch (err) {
    failed++;
    failures.push({ name, err });
    console.log("not ok - " + name);
    console.log(String((err && err.stack) || err).split("\n").slice(0, 12).map(l => "    " + l).join("\n"));
  }
}

const resp = (data, status = 200) => ({ ok: status >= 200 && status < 300, status, text: async () => JSON.stringify(data) });

function makeUp(name, extra = {}) {
  return {
    name, kind: "direct", url: `https://${name}.example.invalid/v1`, priority: 10, enabled: true,
    ...extra,
  };
}

function fixture(groupsUpstreams, revision = '"rev-1"') {
  const g = service("alpha", groupsUpstreams, { listen: "127.0.0.1:18080", comment: "svc" });
  return {
    status: statusOf([g], { version: "0.4.16", revision }),
    stats: statsOf([]),
    settings: { revision, settings: {}, fields: [] },
    config: { yaml: "# yaml\n", revision, groups: [{ name: "alpha", listen: "127.0.0.1:18080", protocol: "http", upstreams: groupsUpstreams }] },
  };
}

async function bootUpEditor(up, opts = {}) {
  const upList = Array.isArray(up) ? up : [up];
  const prefs = "prefs" in opts ? opts.prefs : { lang: "zh" };
  const bootOpts = fixture(upList, opts.revision || '"rev-1"');
  if (opts.globalHealth !== undefined || opts.settingsRevision !== undefined || opts.extraSettings) {
    const sRev = opts.settingsRevision !== undefined ? opts.settingsRevision : bootOpts.settings.revision;
    bootOpts.settings = { revision: sRev, settings: { health: opts.globalHealth || {}, ...(opts.extraSettings || {}) }, fields: [] };
  }
  const env = await bootPanel({ ...bootOpts, prefs });
  const writes = [], configGets = [], settingsGets = [];
  const baseFetch = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    const p = String(url).replace(/^.*\/__linkgate\/v1/, "").split("?")[0];
    const method = String(init.method || "GET").toUpperCase();
    if (method === "GET" && p === "/config") configGets.push({ url: String(url), headers: init.headers || {} });
    if (method === "GET" && p === "/settings") {
      settingsGets.push({ url: String(url) });
      if (opts.failSettingsGet) return resp({ error: "settings temporarily unavailable" }, 500);
    }
    if (method !== "GET") {
      let body = init.body;
      try { body = body ? JSON.parse(body) : null; } catch (_) {}
      const rec = { path: p, method, body, headers: init.headers || {}, url: String(url) };
      writes.push(rec);
      if (opts.onWrite) {
        const out = await opts.onWrite(rec, writes);
        if (out !== undefined) return out;
      }
    }
    return baseFetch(url, init);
  };
  const $ = id => env.doc.getElementById(id);
  await openService(env, "alpha");
  return { env, $, writes, configGets, settingsGets };
}

async function openEdit(env, $, routeName) {
  const label = (env.window.LinkgateI18n.lang === "en" ? "Edit route " : "编辑线路 ") + routeName;
  const btn = Array.from($("serviceDetailPane").querySelectorAll("button")).find(b => b.getAttribute("aria-label") === label)
    || Array.from(env.doc.querySelectorAll("button")).find(b => b.getAttribute("aria-label") === label);
  assert.ok(btn, "route edit button found: " + label);
  env.click(btn);
  await env.waitFor(() => $("editor").open && !!$("field-url") && !$("editorSave").disabled, 2000);
  await env.settle(10);
}

async function openAdd(env, $) {
  env.click($("addRoute"));
  await env.waitFor(() => $("editor").open && !!$("field-url") && !$("editorSave").disabled, 2000);
  await env.settle(10);
}

const putEditor = (env, $) => { env.emit($("editorForm"), "submit", {}); return env.settle(40); };
const clickAcceptRisk = async (env, $) => { env.click($("riskAccept")); await env.settle(40); };
const clickAcceptConfirm = async (env, $) => { env.click($("confirmDelete")); await env.settle(50); };
const setVal = (env, $, id, v) => { const el = $(id) || $("field-" + id); assert.ok(el, "field element exists for " + id); el.value = v; env.emit(el, "input", {}); env.emit(el, "change", {}); };
const setCheck = (env, el, checked) => { el.checked = checked; };
const upstreamWrites = writes => writes.filter(w => w.path === UPSTREAMS_PATH && (w.method === "PUT" || w.method === "POST"));

// ---------------------------------------------------------------------------

await test("线路高级表单字段齐备：probe 全部控件、keep_client_host、tls_server_name、tls_ca_file 只读且无文件上传", async () => {
  const up = makeUp("main", {
    host: "override.internal", keep_client_host: true, tls_server_name: "sni.example.com", tls_ca_file: "/etc/linkgate/private-ca.pem",
    probe: { type: "http", path: "/ready", method: "GET", timeout: "4s", expect_status: 204, suppress_on_recent_success: false },
  });
  const { env, $, writes } = await bootUpEditor(up);
  await openEdit(env, $, "main");

  assert.equal($("field-keep_client_host").checked, true);
  assert.equal($("field-host").value, "override.internal");
  assert.equal($("field-tls_server_name").value, "sni.example.com");
  const ca = $("field-tls_ca_file");
  assert.equal(ca.value, "/etc/linkgate/private-ca.pem");
  assert.equal(ca.readOnly, true, "tls_ca_file input readOnly property");
  assert.notEqual(ca.getAttribute("readonly"), null, "tls_ca_file readonly attribute reflected");
  assert.equal($("editorFields").querySelector('input[type="file"]'), null, "no PEM/file upload input in form");

  assert.equal($("field-probe_type").tagName, "SELECT");
  assert.deepEqual(Array.from($("field-probe_type").querySelectorAll("option")).map(o => o.value), ["", "http", "tcp_connect"]);
  assert.equal($("field-probe_type").value, "http");
  assert.equal($("field-probe_path").value, "/ready");
  assert.equal($("field-probe_method").value, "GET");
  assert.equal($("field-probe_timeout").value, "4s");
  assert.equal($("field-probe_expect_status").value, "204");
  assert.equal($("field-probe_suppress_on_recent_success").value, "false", "explicit false baseline shown as false option");

  // Custom kind is a combobox (input + datalist), not a closed select
  const kind = $("field-kind");
  assert.equal(kind.tagName, "INPUT", "kind editable input allows arbitrary custom tag");
  const listId = kind.getAttribute("list");
  assert.ok(listId && $(listId) && $(listId).tagName === "DATALIST", "kind input linked to preset datalist");
  assert.deepEqual(Array.from($(listId).querySelectorAll("option")).map(o => o.value), ["zt", "ts", "cf", "frp", "direct"]);

  // Unchanged save on edit closes without PUT (只写变更 / 无变更不发写请求)
  await putEditor(env, $);
  assert.equal(writes.filter(w => w.method === "PUT").length, 0, "no PUT when nothing changed");
  assert.equal($("editor").open, false, "unchanged edit closes cleanly");
});

await test("PUT 只写变更字段并带初读 If-Match；保存前不重读 /config 也不覆盖其他线路设置", async () => {
  const u1 = makeUp("main", { host: "h.internal", priority: 10, comment: "旧备注", probe: { type: "http", path: "/ready", method: "GET", timeout: "3s", expect_status: 204, suppress_on_recent_success: false } });
  const u2 = makeUp("second", { priority: 20 });
  const { env, $, writes, configGets } = await bootUpEditor([u1, u2]);
  await openEdit(env, $, "main");
  const configReadsAtOpen = configGets.length;

  // Change only keep_client_host and probe_timeout; sibling probe keys must survive via baseline merge
  setCheck(env, $("field-keep_client_host"), true);
  setVal(env, $, "probe_timeout", "6s");
  await putEditor(env, $);

  const puts = writes.filter(w => w.method === "PUT");
  assert.equal(puts.length, 1, "exactly one PUT sent");
  const put = puts[0];
  assert.equal(put.path, UPSTREAMS_PATH);
  assert.equal(put.headers["If-Match"], '"rev-1"', "If-Match carries draft-open revision");
  assert.equal(configGets.length, configReadsAtOpen, "no fresh GET /config before save to rebase ticket");
  assert.deepEqual(Object.keys(put.body).sort(), ["keep_client_host", "name", "probe"].sort(), "only changed fields + name + merged probe sent");
  assert.equal(put.body.keep_client_host, true);
  assert.equal(Object.prototype.hasOwnProperty.call(put.body, "host"), false, "untouched host omitted even though keep_client_host set");
  assert.equal(Object.prototype.hasOwnProperty.call(put.body, "priority"), false, "untouched priority omitted");
  assert.deepEqual(put.body.probe, { type: "http", path: "/ready", method: "GET", timeout: "6s", expect_status: 204, suppress_on_recent_success: false }, "probe baseline merged with changed timeout only; explicit false preserved");
  assert.equal($("editor").open, false);
  assert.equal(env.mutations.filter(m => m.path === "/config" || m.path === "/config/preview").length, 0);
});

await test("probe 各控件清空回继承与显式值：type/method/path 空串、timeout 0s、expect_status 0、suppress null/true/false 布尔", async () => {
  const mkBaseline = () => makeUp("main", { health_path: "/legacy-hp", probe: { type: "tcp_connect", path: "/custom", method: "HEAD", timeout: "2s", expect_status: 201, suppress_on_recent_success: true } });
  // A: clearing type to inherit keeps other baseline probe keys
  const a = await bootUpEditor(mkBaseline());
  await openEdit(a.env, a.$, "main");
  setVal(a.env, a.$, "probe_type", "");
  await putEditor(a.env, a.$);
  assert.deepEqual(a.writes.filter(w => w.method === "PUT")[0].body.probe, {
    type: "", path: "/custom", method: "HEAD", timeout: "2s", expect_status: 201, suppress_on_recent_success: true,
  });

  // B: clear path/method/timeout/expect to inherit and suppress true -> explicit false
  const b = await bootUpEditor(mkBaseline());
  await openEdit(b.env, b.$, "main");
  setVal(b.env, b.$, "probe_path", "");
  setVal(b.env, b.$, "probe_method", "");
  setVal(b.env, b.$, "probe_timeout", "");
  setVal(b.env, b.$, "probe_expect_status", "");
  setVal(b.env, b.$, "probe_suppress_on_recent_success", "false");
  await putEditor(b.env, b.$);
  const putsB = b.writes.filter(w => w.method === "PUT");
  assert.equal(putsB.length, 1);
  assert.deepEqual(putsB[0].body.probe, { type: "tcp_connect", path: "", method: "", timeout: "0s", expect_status: 0, suppress_on_recent_success: false }, "explicit inherit values normalized (timeout 0s, expect 0, suppress boolean false)");
  assert.equal(Object.prototype.hasOwnProperty.call(putsB[0].body, "health_path"), false, "health_path untouched stays omitted");
  assert.equal(Object.prototype.hasOwnProperty.call(putsB[0].body, "probe_timeout"), false, "no flat probe_* keys leaked to top level");

  // C: false -> true explicit boolean true, and null restore inherit on suppress null baseline
  const c1 = await bootUpEditor(mkBaseline());
  await openEdit(c1.env, c1.$, "main");
  setVal(c1.env, c1.$, "probe_suppress_on_recent_success", "false");
  await putEditor(c1.env, c1.$);
  assert.equal(c1.writes.filter(w => w.method === "PUT")[0].body.probe.suppress_on_recent_success, false);

  const c2 = await bootUpEditor(makeUp("main", { probe: { timeout: "0s", suppress_on_recent_success: false } }));
  await openEdit(c2.env, c2.$, "main");
  setVal(c2.env, c2.$, "probe_suppress_on_recent_success", "true");
  await putEditor(c2.env, c2.$);
  assert.equal(c2.writes.filter(w => w.method === "PUT")[0].body.probe.suppress_on_recent_success, true, "explicit true boolean, preserving sibling false/true types");

  const c3 = await bootUpEditor(mkBaseline());
  await openEdit(c3.env, c3.$, "main");
  setVal(c3.env, c3.$, "probe_suppress_on_recent_success", "");
  await putEditor(c3.env, c3.$);
  assert.equal(c3.writes.filter(w => w.method === "PUT")[0].body.probe.suppress_on_recent_success, null, "null inside merged probe restores inherit");
});

await test("显式 false / 0 与 priority 0 写入、enabled false 写入与省略保留", async () => {
  const up = makeUp("main", { priority: 0, enabled: true, max_body_bytes: 4096, keep_client_host: false });
  const { env, $, writes } = await bootUpEditor(up);
  await openEdit(env, $, "main");
  assert.equal($("field-priority").value, "0", "priority 0 preserved in form, not replaced by suggested priority");

  // Change enabled to false and keep priority 0 untouched -> only enabled false sent
  setCheck(env, $("field-enabled"), false);
  await putEditor(env, $);
  assert.deepEqual(writes.filter(w => w.method === "PUT")[0].body, { name: "main", enabled: false });

  // Change priority to 0 from 30 and keep_client_host true -> false: both explicit 0 and explicit false written
  const up2 = makeUp("main", { priority: 30, max_body_bytes: 0, keep_client_host: true });
  const ctx2 = await bootUpEditor(up2);
  await openEdit(ctx2.env, ctx2.$, "main");
  setVal(ctx2.env, ctx2.$, "priority", "0");
  setCheck(ctx2.env, ctx2.$("field-keep_client_host"), false);
  await putEditor(ctx2.env, ctx2.$);
  assert.deepEqual(ctx2.writes.filter(w => w.method === "PUT")[0].body, { name: "main", priority: 0, keep_client_host: false }, "priority -> 0 and keep_client_host -> false explicit, unchanged max_body_bytes 0 omitted");
});

await test("tls_ca_file 即使脚本改值也绝不写入 PUT/POST；tls_server_name 清空写空串", async () => {
  const up = makeUp("main", { tls_server_name: "old.example.com", tls_ca_file: "/etc/ca.pem" });
  const { env, $, writes } = await bootUpEditor(up);
  await openEdit(env, $, "main");
  // Simulate programmatic tamper of read-only field; must still be excluded from structured CRUD body
  $("field-tls_ca_file").value = "/tmp/evil.pem";
  setVal(env, $, "tls_server_name", "");
  await putEditor(env, $);
  const body = writes.find(w => w.method === "PUT").body;
  assert.equal(body.tls_server_name, "", "tls_server_name cleared to explicit empty string");
  assert.equal(Object.prototype.hasOwnProperty.call(body, "tls_ca_file"), false, "tampered tls_ca_file never sent on PUT");

  // POST new route also never sends tls_ca_file, keeps explicit false/0 and custom probe values
  await openAdd(env, $);
  setVal(env, $, "name", "new-custom");
  setVal(env, $, "url", "https://new.example.com/api");
  $("field-tls_ca_file").value = "/tmp/ca2.pem";
  setVal(env, $, "kind", "my-wireguard");
  setVal(env, $, "priority", "0");
  setVal(env, $, "probe_type", "http");
  setVal(env, $, "probe_path", "/ping");
  setVal(env, $, "probe_timeout", "1500ms");
  setVal(env, $, "probe_expect_status", "202");
  await putEditor(env, $);
  const post = writes.find(w => w.method === "POST" && w.path === UPSTREAMS_PATH);
  assert.ok(post, "POST new upstream sent");
  assert.equal(post.headers["If-Match"], '"rev-1"');
  assert.equal(post.body.kind, "my-wireguard", "custom kind written verbatim");
  assert.equal(post.body.priority, 0);
  assert.equal(post.body.enabled, true);
  assert.equal(Object.prototype.hasOwnProperty.call(post.body, "tls_ca_file"), false, "tls_ca_file never sent on POST either");
  assert.deepEqual(post.body.probe, { type: "http", path: "/ping", method: "", timeout: "1500ms", expect_status: 202, suppress_on_recent_success: null }, "new route probe carries explicit controls with inherit defaults");
  assert.equal(writes.filter(w => w.path.includes("/probe") || w.path.includes("/config/preview")).length, 0, "never sends real probe or config preview");
});

await test("failure_statuses 三态：继承(null/省略)、显式关闭([]) 与自定义列表互转，非法码就地拦截", async () => {
  // Case 1: baseline inherit (omitted)
  const { env, $, writes } = await bootUpEditor(makeUp("main", { kind: "cf", failure_statuses: undefined }));
  await openEdit(env, $, "main");
  assert.equal($("field-failure_statuses_off").checked, false);
  await putEditor(env, $);
  assert.equal(upstreamWrites(writes).length, 0, "inherit unchanged -> no PUT");

  // inherit -> custom list (custom kind text input typing cf also triggers CF hint path)
  await openEdit(env, $, "main");
  setVal(env, $, "failure_statuses", "502, 503");
  await putEditor(env, $);
  assert.deepEqual(writes.filter(w => w.method === "PUT")[0].body.failure_statuses, [502, 503]);

  // custom list -> explicit [] off
  await openEdit(env, $, "main");
  // Simulate baseline list by fresh fixture below; within current env fixture baseline inherit, [] is still a change
  const offBox = $("field-failure_statuses_off");
  setCheck(env, offBox, true);
  env.emit(offBox, "change", {});
  assert.equal($("field-failure_statuses").disabled, true, "status text input disabled when explicit off");
  await putEditor(env, $);
  assert.deepEqual(writes.filter(w => w.method === "PUT")[1].body.failure_statuses, [], "explicit [] sent");

  // Baseline [] off -> unchanged PUT must omit failure_statuses (preserved on server); unchecking -> null inherit
  const ctxOff = await bootUpEditor(makeUp("main", { failure_statuses: [] }));
  await openEdit(ctxOff.env, ctxOff.$, "main");
  assert.equal(ctxOff.$("field-failure_statuses_off").checked, true);
  setVal(ctxOff.env, ctxOff.$, "comment", "仅改备注");
  await putEditor(ctxOff.env, ctxOff.$);
  const offPut = ctxOff.writes.find(w => w.method === "PUT").body;
  assert.equal(Object.prototype.hasOwnProperty.call(offPut, "failure_statuses"), false, "baseline explicit [] omitted from PUT so server preserves []");

  await openEdit(ctxOff.env, ctxOff.$, "main");
  setCheck(ctxOff.env, ctxOff.$("field-failure_statuses_off"), false);
  ctxOff.env.emit(ctxOff.$("field-failure_statuses_off"), "change", {});
  await putEditor(ctxOff.env, ctxOff.$);
  assert.equal(ctxOff.writes.filter(w => w.method === "PUT")[1].body.failure_statuses, null, "unchecking [] with blank codes sends null to restore channel default");

  // Invalid codes blocked locally with field error, draft kept, no PUT
  const ctxBad = await bootUpEditor(makeUp("main", { failure_statuses: [500] }));
  await openEdit(ctxBad.env, ctxBad.$, "main");
  setVal(ctxBad.env, ctxBad.$, "failure_statuses", "99, 600");
  await putEditor(ctxBad.env, ctxBad.$);
  assert.equal(ctxBad.$("error-failure_statuses").hidden, false);
  assert.equal(ctxBad.$("editor").open, true);
  assert.equal(ctxBad.$("field-failure_statuses").value, "99, 600");
  assert.equal(ctxBad.writes.filter(w => w.method === "PUT").length, 0);
});

await test("自定义 kind：预设外标签编辑原样回显、可改新自定义标签、清 kind 写空串且不发配置外请求", async () => {
  const up = makeUp("main", { kind: "tailscale-custom-mesh" });
  const { env, $, writes } = await bootUpEditor(up);
  await openEdit(env, $, "main");
  assert.equal($("field-kind").value, "tailscale-custom-mesh", "existing custom kind preserved verbatim in input");

  setVal(env, $, "kind", "专线-BGP");
  await putEditor(env, $);
  const body = writes.find(w => w.method === "PUT").body;
  assert.equal(body.kind, "专线-BGP");
  assert.deepEqual(Object.keys(body).sort(), ["kind", "name"].sort(), "only kind changed");
  assert.equal(writes.filter(w => w.path.includes("/config/preview")).length, 0);
});

await test("非 GET/HEAD 高风险探针方法新增/修改需确认、取消保留草稿不发送、失败后再保存需重新确认且不触发真实探测", async () => {
  const up = makeUp("main", { probe: { method: "GET", path: "/health", timeout: "2s" } });
  let failNext = false;
  const { env, $, writes } = await bootUpEditor(up, {
    onWrite: (rec) => {
      if (rec.method === "PUT" && failNext) { failNext = false; return resp({ error: "probe config rejected" }, 400); }
      return undefined;
    },
  });
  await openEdit(env, $, "main");

  setVal(env, $, "probe_method", "POST");
  await putEditor(env, $);
  assert.equal(writes.filter(w => w.method === "PUT").length, 0, "no PUT before high-risk method confirm");
  assert.equal($("confirmation").open, true, "high-risk method confirm dialog opened");
  assert.ok($("confirmCopy").textContent.includes("不会立即发起真实探测") || $("confirmCopy").textContent.includes("does not run a probe"));

  // Cancel keeps draft and editor open, nothing sent
  env.click($("confirmCancel"));
  await env.settle(10);
  assert.equal($("confirmation").open, false);
  assert.equal($("editor").open, true);
  assert.equal($("field-probe_method").value, "POST", "draft method kept after cancel");
  assert.equal(writes.filter(w => w.method === "PUT").length, 0);

  // Submit -> confirm -> backend 400 -> retry without further edit must confirm AGAIN
  await putEditor(env, $);
  assert.equal($("confirmation").open, true);
  failNext = true;
  await clickAcceptConfirm(env, $);
  assert.equal(writes.filter(w => w.method === "PUT").length, 1, "first attempt sent PUT");
  assert.equal($("editor").open, true, "400 keeps editor open");
  assert.equal($("field-probe_method").value, "POST", "method draft kept after 400");

  await putEditor(env, $);
  assert.equal(writes.filter(w => w.method === "PUT").length, 1, "retry after failed save does not PUT without fresh confirm");
  assert.equal($("confirmation").open, true, "fresh method confirmation required after failed save");
  await clickAcceptConfirm(env, $);
  assert.equal(writes.filter(w => w.method === "PUT").length, 2, "second attempt PUT sent after fresh confirm");
  assert.equal(writes.find(w => w.method === "PUT").body.probe.method, "POST");

  // GET / HEAD / lowercase get (case-insensitive safe) do not need confirmation on change
  await openEdit(env, $, "main");
  setVal(env, $, "probe_method", "head");
  await putEditor(env, $);
  assert.equal($("confirmation").open, false, "HEAD (case-insensitive) needs no risk confirm");
  assert.equal(writes.filter(w => w.method === "PUT").length, 3);

  // Probe create with DELETE also requires confirmation on POST create
  await openAdd(env, $);
  setVal(env, $, "name", "probe-risk-new");
  setVal(env, $, "url", "http://b.example.com/v1");
  setVal(env, $, "probe_method", "DELETE");
  await putEditor(env, $);
  assert.equal($("confirmation").open, true);
  assert.equal(writes.filter(w => w.method === "POST" && w.path === UPSTREAMS_PATH).length, 0);
  await clickAcceptConfirm(env, $);
  const createPost = writes.filter(w => w.method === "POST" && w.path === UPSTREAMS_PATH)[0];
  assert.equal(createPost.body.probe.method, "DELETE");
  assert.equal(writes.filter(w => w.path.includes("/probe") || w.path.includes("/config/preview")).length, 0, "real probe and preview endpoints never called");
});

await test("失效 TLS 授权再确认：tls_server_name / keep_client_host / URL 变更、勾选后再改目标、失败重试与重新启用均重弹风险确认", async () => {
  // 1) Existing insecure HTTPS: changing tls_server_name alone requires risk confirm
  const u = makeUp("main", { url: "https://127.0.0.1:19011/v1", tls_insecure_skip_verify: true, tls_server_name: "a.internal", keep_client_host: false });
  let failNext = false;
  const { env, $, writes } = await bootUpEditor([u], {
    onWrite: (rec) => {
      if (rec.method === "PUT" && failNext) { failNext = false; return resp({ error: "invalid tls_server_name or target" }, 400); }
      return undefined;
    },
  });
  await openEdit(env, $, "main");
  setVal(env, $, "tls_server_name", "b.internal");
  await putEditor(env, $);
  assert.equal($("riskDialog").open, true, "tls_server_name change on insecure route opens risk dialog");
  assert.equal(writes.filter(w => w.method === "PUT").length, 0);
  await clickAcceptRisk(env, $);
  assert.equal(writes.filter(w => w.method === "PUT").length, 1);
  assert.equal(writes.find(w => w.method === "PUT").body.tls_server_name, "b.internal");

  // 2) Changing keep_client_host alone on insecure route also re-prompts; failed save invalidates auth even if retried unchanged
  await openEdit(env, $, "main");
  setCheck(env, $("field-keep_client_host"), true);
  failNext = true;
  await putEditor(env, $);
  assert.equal($("riskDialog").open, true, "keep_client_host change on insecure route opens risk dialog");
  await clickAcceptRisk(env, $);
  assert.equal(writes.filter(w => w.method === "PUT").length, 2, "PUT attempted and failed");
  await putEditor(env, $); // retry WITHOUT changing anything
  assert.equal(writes.filter(w => w.method === "PUT").length, 2, "failed save invalidated TLS authorization -> no immediate PUT");
  assert.equal($("riskDialog").open, true, "retry after failed save re-opens TLS risk dialog");
  await clickAcceptRisk(env, $);
  assert.equal(writes.filter(w => w.method === "PUT").length, 3);

  // 3) Newly checking skip-verify box prompts once at checkbox time; editing target afterwards re-prompts at save
  const clean = makeUp("secure", { url: "https://s.example.com/v1", tls_insecure_skip_verify: false });
  const ctx2 = await bootUpEditor(clean);
  await openEdit(ctx2.env, ctx2.$, "secure");
  const box = ctx2.$("field-tls_insecure_skip_verify");
  setCheck(ctx2.env, box, true);
  ctx2.env.click(box);
  await ctx2.env.settle(10);
  assert.equal(ctx2.$("riskDialog").open, true, "checking skip-verify prompts risk dialog");
  await clickAcceptRisk(ctx2.env, ctx2.$);
  assert.equal(ctx2.$("field-tls_insecure_skip_verify").checked, true);

  // Now edit tls_server_name after checkbox authorization -> target changed since authorization
  setVal(ctx2.env, ctx2.$, "tls_server_name", "unexpected.example.com");
  await putEditor(ctx2.env, ctx2.$);
  assert.equal(ctx2.$("riskDialog").open, true, "target edit after checkbox risk auth requires fresh confirmation");
  assert.equal(ctx2.writes.filter(w => w.method === "PUT").length, 0);
  await clickAcceptRisk(ctx2.env, ctx2.$);
  assert.equal(ctx2.writes.filter(w => w.method === "PUT").length, 1);

  // 4) Checkbox enable without subsequent target edits saves without a duplicate second risk dialog
  const ctx3 = await bootUpEditor(makeUp("secure3", { url: "https://s3.example.com/v1", tls_insecure_skip_verify: false }));
  await openEdit(ctx3.env, ctx3.$, "secure3");
  const box3 = ctx3.$("field-tls_insecure_skip_verify");
  setCheck(ctx3.env, box3, true);
  ctx3.env.click(box3);
  await ctx3.env.settle(10);
  await clickAcceptRisk(ctx3.env, ctx3.$);
  await putEditor(ctx3.env, ctx3.$);
  assert.equal(ctx3.$("riskDialog").open, false, "no redundant second risk dialog when identity unchanged since checkbox consent");
  assert.equal(ctx3.writes.filter(w => w.method === "PUT").length, 1);
  assert.equal(ctx3.writes.find(w => w.method === "PUT").body.tls_insecure_skip_verify, true);
});

await test("组合确认链：同一保存同时命中高风险方法与 TLS 目标变更时依次确认后只发一次 PUT", async () => {
  const u = makeUp("main", { url: "https://insecure.example.com/v1", tls_insecure_skip_verify: true, probe: { method: "GET" } });
  const { env, $, writes } = await bootUpEditor(u);
  await openEdit(env, $, "main");
  setVal(env, $, "probe_method", "PUT");
  setVal(env, $, "url", "https://new-insecure.example.com/v1");
  await putEditor(env, $);
  // One of the two confirmation dialogs opens first; whichever opens, accept it then accept the next
  assert.equal($("confirmation").open || $("riskDialog").open, true, "first confirmation shown");
  assert.equal($("confirmation").open && $("riskDialog").open, false, "dialogs shown sequentially, not stacked");
  if ($("confirmation").open) await clickAcceptConfirm(env, $);
  else await clickAcceptRisk(env, $);
  assert.equal($("confirmation").open || $("riskDialog").open, true, "second confirmation shown in chain");
  assert.equal(writes.filter(w => w.method === "PUT").length, 0, "no PUT until both confirmed");
  if ($("confirmation").open) await clickAcceptConfirm(env, $);
  else await clickAcceptRisk(env, $);
  const puts = writes.filter(w => w.method === "PUT");
  assert.equal(puts.length, 1, "exactly one PUT after completing both confirmations");
  assert.equal(puts[0].body.probe.method, "PUT");
  assert.equal(puts[0].body.url, "https://new-insecure.example.com/v1");
  assert.equal(writes.filter(w => w.path.includes("/probe") || w.path.includes("/config/preview")).length, 0);
});

await test("旧票 If-Match、412/428 保稿冲突框与缺失版本拒绝写入；TLS 字段与自定义头值不外泄到存储/提示/预览", async () => {
  const SECRET_HEADER_VAL = "sk-header-secret-do-not-echo-9f8e7d";
  const up = makeUp("main", { headers: { "X-Api-Key": SECRET_HEADER_VAL }, tls_insecure_skip_verify: false });
  let mode = "412";
  const { env, $, writes, configGets } = await bootUpEditor(up, {
    onWrite: (rec) => {
      if (rec.method === "PUT" && mode === "412") return resp({ error: "revision mismatch for header X-Api-Key" }, 412);
      return undefined;
    },
  });
  // Replace header value in baseline via config fixture before open? Fixture already loaded; verify initial headers value present in form inputs
  await openEdit(env, $, "main");
  const headerVals = Array.from($("editorFields").querySelectorAll("input")).map(i => i.value);
  assert.ok(headerVals.includes(SECRET_HEADER_VAL), "baseline custom header value loaded into header editor");

  setVal(env, $, "tls_server_name", "new-sni.example.com");
  setVal(env, $, "probe_timeout", "7s");
  const getsBefore = configGets.length;
  await putEditor(env, $);

  const puts = writes.filter(w => w.method === "PUT");
  assert.equal(puts.length, 1);
  assert.equal(puts[0].headers["If-Match"], '"rev-1"', "old draft-open ticket sent as If-Match");
  assert.equal(configGets.length, getsBefore, "save does not re-read /config to mint a new ticket");
  assert.equal($("editor").open, true, "412 keeps editor open");
  assert.equal($("conflictDialog").open, true, "412 opens conflict dialog");
  assert.equal($("field-tls_server_name").value, "new-sni.example.com", "tls_server_name draft preserved after 412");
  assert.equal($("field-probe_timeout").value, "7s", "probe draft preserved after 412");
  assert.equal($("editorError").textContent.includes(SECRET_HEADER_VAL), false, "header value never echoed in editor error");

  env.click($("conflictKeepBtn"));
  await env.settle(10);
  assert.equal($("conflictDialog").open, false);
  assert.equal($("editor").open, true);

  // Mode 428 with If-Match rejected as missing baseline
  mode = "428";
  env.sandbox.fetch = (() => {
    const prev = env.sandbox.fetch;
    return async (url, init = {}) => {
      if (String(url).includes("/upstreams") && String(init.method || "").toUpperCase() === "PUT") return resp({ error: "missing precondition" }, 428);
      return prev(url, init);
    };
  })();
  await putEditor(env, $);
  assert.equal($("editor").open, true);
  assert.equal($("conflictDialog").open, true, "428 opens conflict dialog and keeps draft");
  assert.equal($("field-tls_server_name").value, "new-sni.example.com");
  env.click($("conflictKeepBtn")); await env.settle(10);

  // Nothing persisted to localStorage: no form drafts or header values
  const allStorage = Array.from(env.storage.entries()).map(([k, v]) => k + "=" + v).join("\n");
  assert.equal(allStorage.includes(SECRET_HEADER_VAL), false, "header value never written to localStorage");
  assert.equal(allStorage.includes("new-sni.example.com"), false, "form draft values never written to localStorage");
  assert.equal(writes.filter(w => w.path.includes("/config/preview") || w.path.includes("/probe")).length, 0, "no whole-config preview or real probe request sent");
});

await test("缺失初读版本时前端拒发 PUT 并保留草稿；服务端 428 走冲突保稿", async () => {
  const env = await bootPanel({ ...fixture([makeUp("main")], ""), prefs: { lang: "zh" } });
  // Force config revision absent
  const baseFetch = env.sandbox.fetch;
  const puts = [];
  env.sandbox.fetch = async (url, init = {}) => {
    const p = String(url).replace(/^.*\/__linkgate\/v1/, "");
    if (p === "/config" && String(init.method || "GET") === "GET") return resp({ yaml: "", groups: fixture([makeUp("main")]).config.groups, revision: "" });
    if (String(init.method || "").toUpperCase() === "PUT") { puts.push(init); return resp({ error: "428" }, 428); }
    return baseFetch(url, init);
  };
  await openService(env, "alpha");
  await openEdit(env, id => env.doc.getElementById(id), "main");
  const $ = id => env.doc.getElementById(id);
  setVal(env, $, "comment", "缺版本草稿");
  env.emit($("editorForm"), "submit", {});
  await env.settle(40);
  assert.equal(puts.length, 0, "no PUT without revision baseline");
  assert.equal($("editor").open, true);
  assert.equal($("field-comment").value, "缺版本草稿");
  assert.equal($("editorError").hidden, false);
});

await test("新词条中英文安全：英文界面下字段、提示、错误与高风险方法确认框无未译中文，用户输入不翻译", async () => {
  const up = makeUp("main", { tls_ca_file: "/etc/私有路径/ca.pem", tls_server_name: "", probe: { timeout: "0s" } });
  const { env, $, writes } = await bootUpEditor(up, { prefs: { lang: "en" } });
  await openEdit(env, $, "main");

  assert.equal($("field-tls_ca_file").readOnly, true);
  assert.equal($("field-tls_ca_file").value, "/etc/私有路径/ca.pem", "local path value never translated");
  assert.equal($("field-probe_type").previousSibling?.textContent || "", "");
  const labels = Array.from($("editorFields").querySelectorAll("label")).map(l => l.textContent);
  assert.ok(labels.some(t => t.includes("Probe type")), "probe labels translated to English: " + labels.join(" | "));
  assert.ok(labels.some(t => t.includes("Keep client Host")), "keep_client_host label translated");

  // Invalid probe timeout shows English error
  setVal(env, $, "probe_timeout", "not-a-duration");
  setVal(env, $, "tls_server_name", "bad sni space");
  await putEditor(env, $);
  assert.ok($("error-probe_timeout").textContent.length > 0 && !/[\u4e00-\u9fff]/.test($("error-probe_timeout").textContent), "timeout error translated: " + $("error-probe_timeout").textContent);
  assert.ok(!/[\u4e00-\u9fff]/.test($("error-tls_server_name").textContent), "sni error translated: " + $("error-tls_server_name").textContent);
  assert.equal(writes.filter(w => w.method === "PUT").length, 0);

  // Clear invalids and set high-risk method: confirmation copy/buttons English, draft preserved
  setVal(env, $, "probe_timeout", "");
  setVal(env, $, "tls_server_name", "");
  setVal(env, $, "probe_method", "PATCH");
  await putEditor(env, $);
  assert.equal($("confirmation").open, true);
  assert.ok(!/[\u4e00-\u9fff]/.test($("confirmTitle").textContent), "method confirm title English: " + $("confirmTitle").textContent);
  assert.ok(!/[\u4e00-\u9fff]/.test($("confirmCopy").textContent), "method confirm copy English: " + $("confirmCopy").textContent);
  assert.ok(!/[\u4e00-\u9fff]/.test($("confirmDelete").textContent), "method confirm button English: " + $("confirmDelete").textContent);
  assert.equal(env.window.LinkgateI18n.t("constructor"), "constructor", "dictionary prototype keys remain safe");
  assert.equal(env.window.LinkgateI18n.stats().protoless, true);
  assert.equal(env.window.LinkgateI18n.stats().frozen, true);
  assert.deepEqual(env.errors, []);
});

await test("近期线路字段收短标签与低价值静态 hint：无括号键名与常驻解释，改由 title 承载并中英可译", async () => {
  const up = makeUp("main", { keep_client_host: true, tls_server_name: "sni.example.com", tls_ca_file: "/etc/ca.pem" });
  const { env, $ } = await bootUpEditor(up, { prefs: { lang: "zh" } });
  await openEdit(env, $, "main");
  const labelOf = inp => ((inp.parentNode.tagName === "LABEL" ? inp.parentNode : inp.parentNode.querySelector("label"))?.textContent || "");
  assert.equal(labelOf($("field-keep_client_host")), "保留客户端 Host", "keep_client_host label has no key suffix");
  assert.equal(labelOf($("field-tls_server_name")), "证书服务器名", "tls_server_name label has no key suffix");
  assert.equal(labelOf($("field-tls_ca_file")), "私有 CA 文件", "tls_ca_file label has no key suffix");
  const allText = $("editorFields").textContent;
  assert.ok(!allText.includes("开启后优先于上方 Host 覆盖") && !allText.includes("非 GET/HEAD 保存前需确认") && !allText.includes("别名连接填预期证书名") && !allText.includes("可选预设或直接填写自定义标签"), "low-value hints not rendered as persistent text");
  assert.equal($("field-tls_server_name").title, "别名连接填预期证书名，清空即恢复默认");
  assert.equal($("field-tls_ca_file").title, "仅本地 YAML 配置路径，此处只读");

  $("langSelect").value = "en";
  env.emit($("langSelect"), "change", {});
  await env.settle(10);
  assert.equal(labelOf($("field-keep_client_host")), "Keep client Host");
  assert.equal(labelOf($("field-tls_server_name")), "TLS server name");
  assert.equal(labelOf($("field-tls_ca_file")), "Private CA file");
  assert.equal($("field-tls_server_name").title, "Expected cert name for alias connections; clear to reset");
  assert.equal($("field-tls_ca_file").title, "Local YAML file path; read-only here");
  assert.equal($("field-keep_client_host").title, "Overrides the Host override above when enabled");
});

const checkTlsBoxConfirm = async (env, $) => {
  const box = $("field-tls_insecure_skip_verify");
  setCheck(env, box, true);
  env.click(box);
  await env.settle(10);
  assert.equal($("riskDialog").open, true, "checking skip-verify checkbox opens risk confirm");
  await clickAcceptRisk(env, $);
  assert.equal(box.checked, true);
};

await test("反例1 新建线路：勾选确认后再改 URL/Host/keep_client_host/SNI 必须重新确认，失败重试也必须重新确认", async () => {
  const baseNew = name => makeUp("placeholder", { name, url: `https://${name}.example.invalid/v1` });
  // 1) Sanity: checkbox consent with NO target change afterwards creates with one confirm and no second prompt
  {
    const ctx = await bootUpEditor(makeUp("existing", { name: "existing" }));
    await openAdd(ctx.env, ctx.$);
    setVal(ctx.env, ctx.$, "name", "tls-new-clean"); setVal(ctx.env, ctx.$, "url", "https://clean.example.invalid/v1");
    await checkTlsBoxConfirm(ctx.env, ctx.$);
    await putEditor(ctx.env, ctx.$);
    assert.equal(ctx.$("riskDialog").open, false, "unchanged identity after checkbox consent needs no duplicate prompt");
    const posts = upstreamWrites(ctx.writes).filter(w => w.method === "POST");
    assert.equal(posts.length, 1);
    assert.equal(posts[0].body.tls_insecure_skip_verify, true);
    assert.equal(posts[0].headers["If-Match"], '"rev-1"');
  }

  // 2) Target edits after checkbox consent on CREATE: URL, Host, keep_client_host, SNI each re-prompt risk dialog
  const cases = [
    async (env, $) => setVal(env, $, "url", "https://changed-after-risk.example.invalid/v1"),
    async (env, $) => setVal(env, $, "host", "other-host.internal"),
    async (env, $) => setCheck(env, $("field-keep_client_host"), true),
    async (env, $) => setVal(env, $, "tls_server_name", "sni-changed.example.com"),
  ];
  for (let i = 0; i < cases.length; i++) {
    const ctx = await bootUpEditor(makeUp("existing"));
    const { env, $, writes } = ctx;
    await openAdd(env, $);
    setVal(env, $, "name", "tls-new-target-" + i); setVal(env, $, "url", "https://initial.example.invalid/v1");
    await checkTlsBoxConfirm(env, $);
    await cases[i](env, $);
    await putEditor(env, $);
    assert.equal(writes.filter(w => w.method === "POST" && w.path === UPSTREAMS_PATH).length, 0, `target change #${i} after checkbox consent must not POST before re-confirm`);
    assert.equal($("riskDialog").open, true, `target change #${i} after checkbox consent re-opens TLS risk dialog on create`);
    await clickAcceptRisk(env, $);
    const posts = writes.filter(w => w.method === "POST" && w.path === UPSTREAMS_PATH);
    assert.equal(posts.length, 1, `POST sent once after fresh risk confirm #${i}`);
    assert.equal(posts[0].body.tls_insecure_skip_verify, true);
    assert.equal(posts[0].headers["If-Match"], '"rev-1"');
    assert.equal(writes.filter(w => w.path.includes("/probe") || w.path.includes("/config/preview")).length, 0, "no real probe or whole-config preview");
  }

  // 3) Create POST fails -> retry Save WITHOUT further edits re-opens risk dialog before second POST, keeps draft-open ticket
  let failPost = true;
  const { env, $, writes, configGets } = await bootUpEditor(makeUp("existing"), {
    onWrite: rec => {
      if (rec.method === "POST" && rec.path === UPSTREAMS_PATH && failPost) { failPost = false; return resp({ error: "backend rejected new route" }, 400); }
      return undefined;
    },
  });
  await openAdd(env, $);
  setVal(env, $, "name", "retry-create"); setVal(env, $, "url", "https://retry.example.invalid/v1");
  await checkTlsBoxConfirm(env, $);
  const cfgReadsOpen = configGets.length;
  await putEditor(env, $);
  assert.equal($("riskDialog").open, false, "first attempt uses checkbox consent directly");
  assert.equal(writes.filter(w => w.method === "POST" && w.path === UPSTREAMS_PATH).length, 1, "first POST attempted and failed");
  assert.equal($("editor").open, true, "failed POST keeps new-route form open");

  await putEditor(env, $); // retry unchanged after failure
  assert.equal(writes.filter(w => w.method === "POST" && w.path === UPSTREAMS_PATH).length, 1, "retry after failed create does not POST before fresh risk confirm");
  assert.equal($("riskDialog").open, true, "failed create invalidates checkbox risk authorization -> re-prompts");
  await clickAcceptRisk(env, $);
  const posts = writes.filter(w => w.method === "POST" && w.path === UPSTREAMS_PATH);
  assert.equal(posts.length, 2, "second POST sent after fresh risk accept");
  assert.ok(posts.every(p => p.headers["If-Match"] === '"rev-1"'), "all create attempts keep draft-open /config ticket");
  assert.equal(configGets.length, cfgReadsOpen, "no re-read /config to mint a fresh ticket during retries");
});

await test("反例2 有效探测方法继承（Go effectiveProbe）：全局POST清空线路GET继承需确认；原TCP的POST改HTTP需确认", async () => {
  const globalPost = { probe: { type: "http", method: "POST", path: "/g", timeout: "3s" } };

  // A. Global method POST, route method GET -> clear to inherit -> must confirm; merged probe sends method ""
  {
    const { env, $, writes, settingsGets } = await bootUpEditor(makeUp("main", { probe: { type: "http", method: "GET", path: "/ready" } }), { globalHealth: globalPost });
    await openEdit(env, $, "main");
    const afterOpenCount = settingsGets.length;
    assert.equal(afterOpenCount, 1, "route editor reads /settings exactly once at draft open");
    await env.poll(); await env.settle(20); // let pre-existing initial fail-threshold meta refresh settle once
    const settledBaseline = settingsGets.length;
    setVal(env, $, "probe_method", "");
    await putEditor(env, $);
    assert.equal($("confirmation").open, true, "clearing GET to inherit global POST opens method risk confirm");
    assert.equal(writes.filter(w => w.method === "PUT").length, 0, "no PUT before inherited POST confirm");

    // Cancel preserves cleared draft and sends nothing; repeated polls and re-submit never re-read /settings
    env.click($("confirmCancel")); await env.settle(10);
    assert.equal($("editor").open, true);
    assert.equal($("field-probe_method").value, "");
    assert.equal(writes.filter(w => w.method === "PUT").length, 0);
    await env.poll(); await env.poll();
    assert.equal(settingsGets.length, settledBaseline, "poll rounds and cancel/re-submit never re-fetch /settings for inheritance");

    // Confirm -> PUT sent with method "" in merged probe, If-Match is /config revision
    await putEditor(env, $);
    await clickAcceptConfirm(env, $);
    const puts = writes.filter(w => w.method === "PUT");
    assert.equal(puts.length, 1);
    assert.equal(puts[0].body.probe.method, "", "probe.method sent as empty string to inherit global method");
    assert.equal(puts[0].body.probe.path, "/ready", "untouched sibling probe.path preserved in replacement");
    assert.equal(puts[0].headers["If-Match"], '"rev-1"');
    // Successful save invalidates pre-existing fail_threshold meta cache (refreshThreshold), which may read /settings at most once;
    // subsequent steady polls never poll /settings per round.
    const afterSaveReads = settingsGets.length;
    assert.ok(afterSaveReads <= settledBaseline + 1, "no extra /settings reads beyond pre-existing throttled fail-threshold refresh");
    await env.poll(); await env.poll();
    assert.equal(settingsGets.length, afterSaveReads, "steady polls never poll /settings every round");
    assert.equal(writes.filter(w => w.path.includes("/probe") || w.path.includes("/config/preview")).length, 0, "real probe endpoint never called");
  }

  // B1. Route TCP with method POST -> switch probe_type to http -> must confirm even though probe_method untouched
  {
    const { env, $, writes } = await bootUpEditor(makeUp("main", { probe: { type: "tcp_connect", method: "POST", timeout: "2s" } }), { globalHealth: { probe: { type: "http", method: "GET" } } });
    await openEdit(env, $, "main");
    setVal(env, $, "probe_type", "http");
    await putEditor(env, $);
    assert.equal($("confirmation").open, true, "TCP -> HTTP switch with route POST method requires confirm");
    assert.equal(writes.filter(w => w.method === "PUT").length, 0);
    await clickAcceptConfirm(env, $);
    const put = writes.filter(w => w.method === "PUT")[0].body;
    assert.equal(put.probe.type, "http");
    assert.equal(put.probe.method, "POST");
    assert.equal(put.probe.timeout, "2s");
  }

  // B2. Negative control: TCP route method POST staying TCP while editing timeout does NOT need method confirm (Go tcpConnectProbe)
  {
    const { env, $, writes } = await bootUpEditor(makeUp("main", { probe: { type: "tcp_connect", method: "POST", timeout: "2s" } }), { globalHealth: globalPost });
    await openEdit(env, $, "main");
    setVal(env, $, "probe_timeout", "5s");
    await putEditor(env, $);
    assert.equal($("confirmation").open, false, "staying tcp_connect never triggers HTTP method side-effect confirm");
    assert.equal(writes.filter(w => w.method === "PUT").length, 1);
  }

  // C. Route probe_type "" inherits global http with global POST while line method empty -> switching TCP->inherit http confirms
  {
    const { env, $, writes } = await bootUpEditor(makeUp("main", { probe: { type: "tcp_connect", method: "" } }), { globalHealth: globalPost });
    await openEdit(env, $, "main");
    setVal(env, $, "probe_type", "");
    await putEditor(env, $);
    assert.equal($("confirmation").open, true, "inheriting global http type with global POST method requires confirm");
    await clickAcceptConfirm(env, $);
    assert.equal(writes.filter(w => w.method === "PUT")[0].body.probe.type, "");
  }

  // D1/D2. Go method precedence: health.probe.method beats legacy health.probe_method; legacy used only when probe.method empty
  {
    const d1 = await bootUpEditor(makeUp("main", { probe: { method: "GET" } }), { globalHealth: { probe: { method: "GET" }, probe_method: "POST" } });
    await openEdit(d1.env, d1.$, "main");
    setVal(d1.env, d1.$, "probe_method", "");
    await putEditor(d1.env, d1.$);
    assert.equal(d1.$("confirmation").open, false, "global probe.method GET beats legacy probe_method POST -> inherited method safe, no confirm");
    assert.equal(d1.writes.filter(w => w.method === "PUT").length, 1);

    const d2 = await bootUpEditor(makeUp("main", { probe: { method: "GET" } }), { globalHealth: { probe: { method: "" }, probe_method: "POST" } });
    await openEdit(d2.env, d2.$, "main");
    setVal(d2.env, d2.$, "probe_method", "");
    await putEditor(d2.env, d2.$);
    assert.equal(d2.$("confirmation").open, true, "global probe.method empty falls back to legacy probe_method POST -> confirm required");
    await clickAcceptConfirm(d2.env, d2.$);
    assert.equal(d2.writes.filter(w => w.method === "PUT")[0].body.probe.method, "");
  }

  // E. Clearing line POST to inherit global GET (safe effective method) does NOT nag
  {
    const { env, $, writes } = await bootUpEditor(makeUp("main", { probe: { method: "POST" } }), { globalHealth: { probe: { method: "GET" } } });
    await openEdit(env, $, "main");
    setVal(env, $, "probe_method", "");
    await putEditor(env, $);
    assert.equal($("confirmation").open, false, "inheriting global GET yields safe effective method -> saves directly");
    assert.equal(writes.filter(w => w.method === "PUT")[0].body.probe.method, "");
  }
});

await test("全局继承基线不可靠时：对继承不确定的修改做短安全确认，写入仍只用 /config 初读票且不存无关数据", async () => {
  // A. /settings revision mismatches /config revision (different ticket): never trust its method values blindly nor use its ticket to write
  {
    const { env, $, writes, settingsGets } = await bootUpEditor(
      makeUp("main", { probe: { method: "POST" } }),
      { globalHealth: { probe: { method: "GET" } }, settingsRevision: '"other-settings-ticket"', extraSettings: { admin: { token_file: "UNRELATED-TOKEN-FILE-MARKER" } } }
    );
    await openEdit(env, $, "main");
    assert.equal(settingsGets.length, 1, "one initial /settings read");
    setVal(env, $, "probe_method", "");
    await putEditor(env, $);
    assert.equal($("confirmation").open, true, "unreliable inheritance triggers safety confirmation");
    assert.equal($("confirmTitle").textContent, "确认继承探针方法的全局设置？", "uncertainty-specific safety prompt shown");
    assert.equal(writes.filter(w => w.method === "PUT").length, 0);
    assert.equal(settingsGets.length, 1, "no extra /settings fetch before or during safety confirmation");
    await clickAcceptConfirm(env, $);
    const put = writes.filter(w => w.method === "PUT")[0];
    assert.equal(put.headers["If-Match"], '"rev-1"', "write If-Match stays /config draft-open ticket, never /settings ticket");
    assert.notEqual(put.headers["If-Match"], '"other-settings-ticket"');
    const stored = Array.from(env.storage.entries()).map(([k, v]) => k + "=" + v).join("\n") + JSON.stringify(writes.map(w => w.body));
    assert.ok(!stored.includes("UNRELATED-TOKEN-FILE-MARKER"), "unrelated /settings data never saved to storage or echoed in bodies");
    assert.equal(writes.filter(w => w.path.includes("/probe") || w.path.includes("/config/preview")).length, 0);
  }

  // B. /settings read failed (500): unknown global method -> safety prompt; but line-explicit safe http HEAD edit needs no prompt
  {
    const { env, $, writes } = await bootUpEditor(makeUp("main", { probe: { method: "GET" } }), { failSettingsGet: true });
    await openEdit(env, $, "main");
    setVal(env, $, "probe_method", "");
    await putEditor(env, $);
    assert.equal($("confirmation").open, true, "unknown inherited method after /settings 500 prompts safety confirm");
    assert.equal($("confirmTitle").textContent, "确认继承探针方法的全局设置？");
    await clickAcceptConfirm(env, $);
    assert.equal(writes.filter(w => w.method === "PUT")[0].headers["If-Match"], '"rev-1"');
  }
  {
    const { env, $, writes } = await bootUpEditor(makeUp("main", { probe: { type: "http", method: "POST" } }), { failSettingsGet: true });
    await openEdit(env, $, "main");
    // Fully line-explicit safe method + type: known safe without global values, so no unnecessary safety prompt
    setVal(env, $, "probe_type", "http");
    setVal(env, $, "probe_method", "HEAD");
    await putEditor(env, $);
    assert.equal($("confirmation").open, false, "line-explicit http HEAD is deterministically safe even without global /settings");
    assert.equal(writes.filter(w => w.method === "PUT").length, 1);
  }

  // C. English safety prompt copy and title have no CJK
  {
    const { env, $ } = await bootUpEditor(makeUp("main", { probe: { method: "POST" } }), { prefs: { lang: "en" }, settingsRevision: '"mismatch-rev"' });
    await openEdit(env, $, "main");
    setVal(env, $, "probe_method", "");
    await putEditor(env, $);
    assert.equal($("confirmation").open, true);
    assert.ok(!/[\u4e00-\u9fff]/.test($("confirmTitle").textContent) && !/[\u4e00-\u9fff]/.test($("confirmCopy").textContent) && !/[\u4e00-\u9fff]/.test($("confirmDelete").textContent), "uncertainty prompt fully translated in English");
  }
});

console.log(`\n${passed} passed, ${failed} failed`);
if (failed) process.exit(1);
