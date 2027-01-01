#!/usr/bin/env node
/*
 * Global settings fields, read-only guards, nullableBool 3-state, and shared
 * ui.sort_mode editor tests. Pure offline Node vm + DOM harness (no server,
 * browser or network). Run from repo root: node internal/ui/global_fields_test.mjs
 */
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { bootPanel, service, upstream, statusOf, statsOf, click } from "../../scripts/flow-regression.mjs";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const INDEX = process.env.LINKGATE_INDEX_FILE || path.join(HERE, "assets", "index.html");

let passed = 0, failed = 0;
async function test(name, fn) {
  try {
    await fn();
    passed++;
    console.log("ok - " + name);
  } catch (err) {
    failed++;
    console.log("not ok - " + name);
    console.log(String(err && err.stack || err).split("\n").slice(0, 10).map(l => "    " + l).join("\n"));
  }
}

const NEW_WRITABLE = {
  bufferMax: "buffer.max_request_bytes", bufferSpill: "buffer.spill_threshold",
  bufferGlobal: "buffer.global_max_concurrent", bufferReadTO: "buffer.read_idle_timeout",
  httpIdle: "http.max_idle_conns_per_host", httpComp: "http.disable_compression",
};
const READ_ONLY_PATHS = ["version", "admin.disabled", "buffer.temp_dir"];

function settingsFixture(suppress = null) {
  const settings = {
    version: 1,
    log: { level: "info", ring_size: 300, file: "", format: "text", max_size_bytes: 10485760, max_backups: 3 },
    data_dir: "/tmp/linkgate-data",
    admin: { listen: "127.0.0.1:8766", token_file: "/tmp/linkgate-token", disabled: false },
    buffer: {
      max_concurrent: 64, max_request_bytes: 134217728, spill_threshold: 8388608,
      global_max_concurrent: 64, temp_dir: "", read_idle_timeout: "2m0s",
    },
    retry: { mode: "connect", max_attempts: 3, backoff: "100ms" },
    health: {
      enabled: true, interval: "15s", fail_threshold: 2, recover_threshold: 2, cooldown: "30s",
      suppress_on_recent_success: false, expect_status: 0,
      timeout: "3s", probe_path: "/legacy-health", probe_method: "GET",
      probe: { type: "http", path: "/health", method: "GET", timeout: "", expect_status: 0, suppress_on_recent_success: suppress },
    },
    http: {
      connect_timeout: "2s", tls_handshake_timeout: "5s", response_header_timeout: "60s",
      stream_idle_timeout: "120s", upload_idle_timeout: "30s", idle_conn_timeout: "90s",
      reconnect_after_idle: "5s", keep_alive: "30s", response_header_warn_after: "10s",
      max_idle_conns_per_host: 16, disable_compression: true,
    },
  };
  const hot = [
    "log.level", "log.ring_size", "buffer.max_concurrent",
    "buffer.max_request_bytes", "buffer.spill_threshold", "buffer.global_max_concurrent", "buffer.read_idle_timeout",
    "retry.mode", "retry.max_attempts", "retry.backoff",
    "health.enabled", "health.fail_threshold", "health.recover_threshold", "health.cooldown",
    "health.probe.type", "health.probe.path", "health.probe.method", "health.probe.timeout",
    "health.expect_status", "health.probe.expect_status", "health.probe.suppress_on_recent_success",
    "health.timeout", "health.probe_path", "health.probe_method",
    "http.connect_timeout", "http.tls_handshake_timeout", "http.response_header_timeout", "http.stream_idle_timeout",
    "http.upload_idle_timeout", "http.idle_conn_timeout", "http.reconnect_after_idle", "http.keep_alive",
    "http.response_header_warn_after", "http.max_idle_conns_per_host", "http.disable_compression",
  ].map(path => ({ path, effect: "hot" }));
  const fields = [
    ...hot,
    { path: "health.interval", effect: "next_cycle" }, { path: "health.suppress_on_recent_success", effect: "next_cycle" },
    { path: "log.file", effect: "restart" }, { path: "log.format", effect: "restart" },
    { path: "log.max_size_bytes", effect: "restart" }, { path: "log.max_backups", effect: "restart" },
    { path: "data_dir", effect: "restart" }, { path: "admin.listen", effect: "restart" }, { path: "admin.token_file", effect: "restart" },
    { path: "version", effect: "hot", read_only: true },
    { path: "admin.disabled", effect: "hot", read_only: true },
    { path: "buffer.temp_dir", effect: "hot", read_only: true },
  ];
  return { revision: '"rev-g1"', settings, active_settings: JSON.parse(JSON.stringify(settings)), fields, restart_required: {}, pending_restart: [] };
}

function makeOptions(overrides = {}) {
  const g1 = service("alpha", [upstream("r1", { kind: "zt" })], { active: "r1" });
  const g2 = service("beta", [upstream("r2", { kind: "cf" })], { active: "r2" });
  const settings = overrides.settings || settingsFixture(overrides.suppress);
  return {
    status: statusOf([g1, g2], { revision: '"inst-1"', last_seq: 0, ui: overrides.ui || { service_order: ["alpha", "beta"], sort_mode: "manual" } }),
    stats: statsOf([], { line_count: 2 }),
    settings,
    config: { revision: '"inst-1"', groups: [g1, g2], yaml: "version: 1\n" },
  };
}

async function openSection(env, key) {
  click(env, env.doc.getElementById("settingsButton"));
  await env.waitFor(() => env.doc.querySelectorAll(".settings-nav-item").length === 6, 2000);
  await env.settle(12);
  await switchSection(env, key);
}
async function switchSection(env, key) {
  const btn = Array.from(env.doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === key);
  click(env, btn);
  await env.settle(12);
}
function edit(env, id, value, event = "input") {
  const el = env.doc.getElementById(id);
  assert.ok(el, "missing input " + id);
  if (el.type === "checkbox") el.checked = !!value; else el.value = String(value);
  env.emit(el, event);
  return el;
}
async function saveSection(env) {
  click(env, env.doc.getElementById("settingsSave"));
  await env.settle(20);
}
function captureWrites(env, handler) {
  const writes = [];
  const base = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    const method = (init.method || "GET").toUpperCase();
    const pathOnly = String(url).replace(/^.*\/__linkgate\/v1/, "");
    if (method === "PUT" && (pathOnly === "/settings" || pathOnly === "/ui/order")) {
      const rec = { path: pathOnly, method, body: JSON.parse(init.body || "{}"), ifMatch: (init.headers || {})["If-Match"] || null };
      writes.push(rec);
      const out = handler ? handler(rec, writes.length) : undefined;
      const payload = out && out.body !== undefined ? out.body : (out || { ok: true, revision: '"rev-next"', pending_restart: [] });
      const status = out && out.status ? out.status : 200;
      return { ok: status >= 200 && status < 300, status, text: async () => JSON.stringify(payload) };
    }
    return base(url, init);
  };
  return writes;
}

await test("全局设置补齐控件与只读字段：位置分区正确、类型正确、只读字段 disabled", async () => {
  const env = await bootPanel({ ...makeOptions(), indexFile: INDEX });
  const doc = env.doc;
  await openSection(env, "logs");
  for (const id of ["setting-buffer-max_request_bytes", "setting-buffer-spill_threshold", "setting-buffer-global_max_concurrent", "setting-buffer-read_idle_timeout"]) {
    const el = doc.getElementById(id);
    assert.ok(el && !el.disabled, id + " editable control rendered in logs");
  }
  assert.equal(doc.getElementById("setting-buffer-max_request_bytes").type, "number");
  assert.equal(doc.getElementById("setting-buffer-read_idle_timeout").value, "2m0s");
  const tempDir = doc.getElementById("setting-buffer-temp_dir");
  assert.ok(tempDir && tempDir.disabled, "buffer.temp_dir disabled read-only input");
  assert.equal(doc.getElementById("setting-buffer-temp_dir").parentNode.querySelector(".field-name").textContent, "临时落盘目录（只读）");

  await switchSection(env, "connect");
  assert.equal(doc.getElementById("setting-http-max_idle_conns_per_host").type, "number");
  const comp = doc.getElementById("setting-http-disable_compression");
  assert.ok(comp && comp.type === "checkbox" && comp.checked === true, "disable_compression checkbox default true");

  await switchSection(env, "config");
  assert.ok(doc.getElementById("setting-version")?.disabled, "version read-only disabled in config");
  assert.ok(doc.getElementById("setting-admin-disabled")?.disabled, "admin.disabled read-only disabled in config");
});

await test("nullableBool 任意基线支持 true/false/null：继承写 null、显式写布尔，回执不变成 false 且票据推进", async () => {
  // true baseline -> inherit(null) -> explicit false chain
  const env = await bootPanel({ ...makeOptions({ suppress: true }), indexFile: INDEX });
  const doc = env.doc;
  const writes = captureWrites(env);
  await openSection(env, "health");
  const optsOf = () => Array.from(doc.getElementById("setting-health-probe-suppress_on_recent_success").querySelectorAll("option")).map(o => o.value);
  assert.deepEqual(optsOf(), ["", "true", "false"], "all 3 states selectable from true baseline");
  assert.equal(doc.getElementById("setting-health-probe-suppress_on_recent_success").value, "true");

  edit(env, "setting-health-probe-suppress_on_recent_success", "", "change");
  await saveSection(env);
  assert.equal(writes.length, 1, "one PUT sent for null reset");
  assert.ok(Object.prototype.hasOwnProperty.call(writes[0].body.health.probe, "suppress_on_recent_success"), "null key present in PUT");
  assert.equal(writes[0].body.health.probe.suppress_on_recent_success, null, "inherit sends JSON null, never false");
  assert.equal(writes[0].ifMatch, '"rev-g1"', "null reset carries initial If-Match");
  assert.equal(doc.getElementById("setting-health-probe-suppress_on_recent_success").value, "", "after receipt select stays on 跟随全局设置 (not false)");
  assert.equal(doc.getElementById("settingsResult").dataset.dirty, "0", "clean after receipt");
});
await test("nullableBool 连续两次保存（true->null->false 与 false->null->true）回执与 If-Match 精确", async () => {
  const env = await bootPanel({ ...makeOptions({ suppress: true }), indexFile: INDEX });
  const doc = env.doc;
  let revCounter = 1;
  const base = env.sandbox.fetch;
  const puts = [];
  env.sandbox.fetch = async (url, init = {}) => {
    if ((init.method || "GET").toUpperCase() === "PUT" && String(url).endsWith("/settings")) {
      puts.push({ body: JSON.parse(init.body), ifMatch: (init.headers || {})["If-Match"] });
      revCounter++;
      return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true, revision: '"rev-g' + revCounter + '"', pending_restart: [] }) };
    }
    return base(url, init);
  };
  await openSection(env, "health");
  edit(env, "setting-health-probe-suppress_on_recent_success", "", "change");
  await saveSection(env);
  edit(env, "setting-health-probe-suppress_on_recent_success", "false", "change");
  await saveSection(env);
  assert.equal(puts.length, 2);
  assert.strictEqual(puts[0].body.health.probe.suppress_on_recent_success, null);
  assert.strictEqual(puts[1].body.health.probe.suppress_on_recent_success, false, "second explicit false stays boolean false");
  assert.equal(puts[0].ifMatch, '"rev-g1"');
  assert.equal(puts[1].ifMatch, '"rev-g2"', "second save uses revision from null-reset receipt");
  assert.equal(doc.getElementById("setting-health-probe-suppress_on_recent_success").value, "false");

  // Baseline false -> inherit null; baseline null -> explicit true
  for (const [baseVal, target, expected] of [[false, "", null], [null, "true", true], [false, "true", true]]) {
    const e2 = await bootPanel({ ...makeOptions({ suppress: baseVal }), indexFile: INDEX });
    const p2 = [];
    const b2 = e2.sandbox.fetch;
    e2.sandbox.fetch = async (url, init = {}) => {
      if ((init.method || "GET").toUpperCase() === "PUT" && String(url).endsWith("/settings")) {
        p2.push({ body: JSON.parse(init.body), ifMatch: (init.headers || {})["If-Match"] });
        return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true, revision: '"rev-b2"', pending_restart: [] }) };
      }
      return b2(url, init);
    };
    await openSection(e2, "health");
    const sel = e2.doc.getElementById("setting-health-probe-suppress_on_recent_success");
    assert.deepEqual(Array.from(sel.querySelectorAll("option")).map(o => o.value), ["", "true", "false"], "3 options from baseline " + String(baseVal));
    edit(e2, "setting-health-probe-suppress_on_recent_success", target, "change");
    await saveSection(e2);
    assert.equal(p2.length, 1);
    assert.strictEqual(p2[0].body.health.probe.suppress_on_recent_success, expected);
    assert.equal(p2[0].ifMatch, '"rev-g1"');
  }
});

await test("提交只改本分区内有变化且可写的字段：跨分区草稿保留、只读/禁用注入不进入 PUT", async () => {
  const f = settingsFixture(null);
  f.fields.find(x => x.path === "buffer.max_concurrent").read_only = true; // metadata-only read_only flag
  const env = await bootPanel({ ...makeOptions({ settings: f }), indexFile: INDEX });
  const doc = env.doc;
  const writes = captureWrites(env);
  await openSection(env, "logs");
  assert.equal(doc.getElementById("setting-buffer-max_concurrent").disabled, true, "metadata read_only honored");
  edit(env, "setting-buffer-max_request_bytes", "268435456");
  // Try to inject dirty changes through disabled inputs
  edit(env, "setting-buffer-temp_dir", "/evil", "change");
  edit(env, "setting-buffer-max_concurrent", "999", "change");
  // Also stage a connect section draft
  await switchSection(env, "connect");
  edit(env, "setting-http-max_idle_conns_per_host", "0"); // explicit 0 is a real value
  await switchSection(env, "logs");
  await saveSection(env);

  assert.equal(writes.length, 1, "one PUT for current section only");
  assert.deepEqual(Object.keys(writes[0].body), ["buffer"], "only buffer section touched");
  assert.equal(writes[0].body.buffer.temp_dir, undefined, "read-only temp_dir omitted");
  assert.equal(writes[0].body.buffer.max_concurrent, undefined, "metadata read-only max_concurrent omitted");
  assert.equal(writes[0].body.buffer.max_request_bytes, 268435456);
  assert.equal(writes[0].body.buffer.spill_threshold, 8388608, "coupled spill_threshold sent together with max_request_bytes");
  assert.equal(writes[0].ifMatch, '"rev-g1"');
  assert.ok(doc.querySelector('.settings-nav-item[data-section="connect"] .dirty-dot'), "connect draft kept after logs save");

  await switchSection(env, "connect");
  assert.equal(doc.getElementById("setting-http-max_idle_conns_per_host").value, "0", "connect draft 0 preserved across save");
  await saveSection(env);
  assert.equal(writes.length, 2);
  assert.deepEqual(writes[1].body, { http: { max_idle_conns_per_host: 0 } }, "only changed http.max_idle_conns_per_host sent as numeric 0");
});

await test("本地校验：spill<=max 耦合校验与正整数、非负时长、非负整数拦截，不发 PUT 且保草稿", async () => {
  const env = await bootPanel({ ...makeOptions(), indexFile: INDEX });
  const doc = env.doc;
  const writes = captureWrites(env);
  await openSection(env, "logs");

  // spill > max blocked
  edit(env, "setting-buffer-spill_threshold", "999999999");
  await saveSection(env);
  assert.equal(writes.length, 0, "invalid coupled pair never PUT");
  assert.equal(doc.getElementById("settingsError").hidden, false);
  assert.ok(doc.getElementById("settingsError").textContent.includes("落盘阈值"), "coupled error message shown");
  assert.equal(doc.getElementById("setting-buffer-spill_threshold").value, "999999999", "invalid draft value kept for fixing");
  edit(env, "setting-buffer-spill_threshold", "16777216");
  await saveSection(env);
  assert.equal(writes.length, 1, "valid coupled pair saved");
  assert.deepEqual(writes[0].body.buffer, { spill_threshold: 16777216, max_request_bytes: 134217728 }, "both coupled fields submitted together");

  for (const bad of ["0", "-3", "2.5"]) {
    edit(env, "setting-buffer-global_max_concurrent", bad);
    await saveSection(env);
  }
  assert.equal(writes.length, 1, "zero/negative/non-integer positive fields rejected");
  edit(env, "setting-buffer-global_max_concurrent", "128");
  edit(env, "setting-buffer-read_idle_timeout", "-1s");
  await saveSection(env);
  assert.equal(writes.length, 1, "negative duration rejected");
  edit(env, "setting-buffer-read_idle_timeout", "abc");
  await saveSection(env);
  assert.equal(writes.length, 1, "garbage duration rejected");
  edit(env, "setting-buffer-read_idle_timeout", "0s");
  await saveSection(env);
  assert.equal(writes.length, 2, "0s default duration accepted");
  assert.deepEqual(writes[1].body.buffer, { global_max_concurrent: 128, read_idle_timeout: "0s" }, "earlier unsaved draft kept after failed validation and submitted with timeout once valid");

  await switchSection(env, "connect");
  edit(env, "setting-http-max_idle_conns_per_host", "-1");
  await saveSection(env);
  assert.equal(writes.length, 2, "negative max_idle_conns_per_host rejected");
});

await test("http.disable_compression 显式 false 提交、不带未改兄弟超时字段，回执后保持 false", async () => {
  const env = await bootPanel({ ...makeOptions(), indexFile: INDEX });
  const doc = env.doc;
  const writes = captureWrites(env);
  await openSection(env, "connect");
  edit(env, "setting-http-disable_compression", false, "change");
  await saveSection(env);
  assert.equal(writes.length, 1);
  assert.deepEqual(writes[0].body, { http: { disable_compression: false } }, "explicit false sent alone under http");
  assert.equal(writes[0].ifMatch, '"rev-g1"');
  assert.equal(doc.getElementById("setting-http-disable_compression").checked, false, "unchecked state survives receipt re-render");
  await switchSection(env, "health");
  await switchSection(env, "connect");
  assert.equal(doc.getElementById("setting-http-disable_compression").checked, false, "false persisted across section switches");
  assert.equal(doc.getElementById("settingsResult").dataset.dirty, "0");
});

await test("旧版本后台 fields 不含新字段时不渲染不提交；缺初读版本时新字段草稿走 428 拒发", async () => {
  const f = settingsFixture(null);
  const newPaths = new Set([...Object.values(NEW_WRITABLE), ...READ_ONLY_PATHS]);
  f.fields = f.fields.filter(x => !newPaths.has(x.path));
  const env = await bootPanel({ ...makeOptions({ settings: f }), indexFile: INDEX });
  const doc = env.doc;
  const writes = captureWrites(env);
  await openSection(env, "logs");
  assert.equal(doc.getElementById("setting-buffer-max_request_bytes"), null, "old kernel without field metadata renders no new buffer input");
  assert.equal(doc.getElementById("setting-buffer-temp_dir"), null, "old kernel renders no temp_dir input");
  edit(env, "setting-buffer-max_concurrent", "90");
  await saveSection(env);
  assert.equal(writes.length, 1);
  assert.deepEqual(writes[0].body, { buffer: { max_concurrent: 90 } }, "only known old field PUT, nothing unknown injected");

  // Missing revision -> new-field/null reset refuses blind PUT
  const g = settingsFixture(false);
  delete g.revision;
  const env2 = await bootPanel({ ...makeOptions({ settings: g }), indexFile: INDEX });
  const writes2 = captureWrites(env2);
  await openSection(env2, "health");
  edit(env2, "setting-health-probe-suppress_on_recent_success", "", "change");
  await saveSection(env2);
  assert.equal(writes2.length, 0, "no revision => null reset never sent without If-Match");
  assert.equal(env2.doc.getElementById("conflictDialog").open, true, "428 conflict dialog opened");
});

await test("共享 ui.sort_mode 在调整共享顺序中可正确编辑：只提交变更项、带 If-Match、不污染个人排序", async () => {
  const env = await bootPanel({ ...makeOptions({ ui: { service_order: ["alpha", "beta"], sort_mode: "manual" } }), indexFile: INDEX });
  const doc = env.doc;
  const orderWrites = [];
  const base = env.sandbox.fetch;
  let fail412 = false;
  env.sandbox.fetch = async (url, init = {}) => {
    if ((init.method || "GET").toUpperCase() === "PUT" && String(url).endsWith("/ui/order")) {
      orderWrites.push({ body: JSON.parse(init.body), ifMatch: (init.headers || {})["If-Match"] });
      if (fail412) return { ok: false, status: 412, text: async () => JSON.stringify({ error: "revision mismatch" }) };
      return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true }) };
    }
    return base(url, init);
  };
  // Personal local sort preference = volume
  const localSel = doc.getElementById("serviceSort");
  localSel.value = "volume"; localSel.onchange();
  assert.equal(env.getPref("sort"), "volume");

  const enterAdjust = async () => {
    if (!doc.getElementById("stagedOrderBar").hidden) { click(env, doc.getElementById("stagedOrderCancel")); await env.settle(8); }
    click(env, doc.getElementById("editSharedOrder"));
    await env.settle(5);
    click(env, doc.getElementById("confirmDelete"));
    await env.settle(12);
    assert.equal(doc.getElementById("stagedOrderBar").hidden, false, "adjust bar visible");
  };

  await enterAdjust();
  const modeSel = doc.getElementById("sharedSortModeSelect");
  assert.ok(modeSel, "shared sort mode editor present in adjust bar");
  assert.equal(modeSel.value, "manual", "initial shared sort_mode from status ui.sort_mode");
  assert.equal(doc.getElementById("stagedOrderSave").disabled, true, "save disabled while nothing changed");

  // Edit shared sort_mode only -> omits unchanged service_order
  modeSel.value = "recent"; modeSel.onchange();
  await env.settle(6);
  assert.equal(doc.getElementById("stagedOrderSave").disabled, false, "mode change alone enables save");
  assert.equal(env.getPref("sort"), "volume", "editing shared sort_mode never writes personal linkgate.sort");
  click(env, doc.getElementById("stagedOrderSave"));
  await env.settle(5);
  click(env, doc.getElementById("confirmDelete")); // confirm 保存共享服务顺序
  await env.settle(20);
  assert.equal(orderWrites.length, 1);
  assert.deepEqual(orderWrites[0].body, { sort_mode: "recent" }, "sort_mode-only change omits unchanged service_order");
  assert.equal(orderWrites[0].ifMatch, '"inst-1"', "If-Match sent on /ui/order");
  assert.equal(env.getPref("sort"), "volume", "saving shared sort_mode never persists personal sort preference");

  // Update server status ui.sort_mode to added; cancel restores baseline next time
  env.status.ui.sort_mode = "added";
  await env.poll();
  await enterAdjust();
  assert.equal(modeSel.value, "added", "cancel/new adjust starts at server sort_mode baseline");
  modeSel.value = "recent"; modeSel.onchange();
  click(env, doc.getElementById("stagedOrderCancel"));
  await env.settle(10);
  assert.equal(orderWrites.length, 1, "cancelled sort_mode edit writes nothing");

  // Reorder + explicit mode together, then reorder-only default manual, then 412 no blind retry
  await enterAdjust();
  const ups = Array.from(doc.querySelectorAll(".ov-row button")).filter(b => (b.getAttribute("aria-label") || "").startsWith("服务上移"));
  assert.ok(ups.length > 0);
  click(env, ups[1]); // move beta above alpha
  await env.settle(8);
  modeSel.value = "recent"; modeSel.onchange();
  click(env, doc.getElementById("stagedOrderSave"));
  await env.settle(5);
  click(env, doc.getElementById("confirmDelete"));
  await env.settle(20);
  assert.equal(orderWrites.length, 2);
  assert.deepEqual(orderWrites[1].body, { service_order: ["beta", "alpha"], sort_mode: "recent" }, "order + explicit mode both sent");

  fail412 = true;
  await enterAdjust();
  const ups2 = Array.from(doc.querySelectorAll(".ov-row button")).filter(b => (b.getAttribute("aria-label") || "").startsWith("服务上移"));
  click(env, ups2[1]);
  await env.settle(8);
  click(env, doc.getElementById("stagedOrderSave"));
  await env.settle(5);
  click(env, doc.getElementById("confirmDelete"));
  await env.settle(25);
  assert.equal(orderWrites.length, 3, "stale order PUT attempted once");
  assert.equal(doc.getElementById("conflictDialog").open, true, "412 opens conflict dialog");
  click(env, doc.getElementById("conflictRetryBtn"));
  await env.settle(25);
  assert.equal(orderWrites.length, 3, "conflict refresh never resends stale order with a new ticket");
});

await test("新增控件文案中英双语：英文无 CJK 残留、值与草稿不受切换影响", async () => {
  const env = await bootPanel({ ...makeOptions(), indexFile: INDEX, prefs: { lang: "zh" } });
  const doc = env.doc;
  await openSection(env, "logs");
  edit(env, "setting-buffer-max_request_bytes", "555555");
  env.window.LinkgateI18n.setLang("en");
  await env.settle(12);
  const expected = {
    "setting-buffer-max_request_bytes": "Max request body (bytes)",
    "setting-buffer-global_max_concurrent": "Global max concurrent requests",
    "setting-buffer-temp_dir": "Spill temp directory (read-only)",
  };
  for (const [id, text] of Object.entries(expected)) {
    const label = doc.getElementById(id).parentNode.querySelector("label");
    assert.ok(label.textContent.includes(text), id + " English label: " + label.textContent);
    assert.ok(!/[\u4e00-\u9fff]/.test(label.querySelector(".field-name").textContent), id + " field-name has no CJK in English");
  }
  assert.equal(doc.getElementById("setting-buffer-max_request_bytes").value, "555555", "language switch keeps draft input");
  await switchSection(env, "connect");
  assert.equal(doc.getElementById("setting-http-max_idle_conns_per_host").parentNode.querySelector(".field-name").textContent, "Max idle connections per host (0 = default)");
  assert.equal(doc.getElementById("sharedSortModeLabel").textContent, "Shared sort mode");
  assert.deepEqual(Array.from(doc.getElementById("sharedSortModeSelect").querySelectorAll("option")).map(o => o.textContent), ["Manual order", "Recent calls", "Added order"]);
});

await test("health.timeout 兼容字段只读生效与提示挂载：非默认旧值与新版真实优先级、0s 回落不误报、英文无 CJK", async () => {
  const f = settingsFixture(null);
  f.settings.health.timeout = "5s";
  const env = await bootPanel({ ...makeOptions({ settings: f }), indexFile: INDEX });
  const doc = env.doc;
  const writes = captureWrites(env);
  await openSection(env, "health");
  const legacyInput = doc.getElementById("setting-health-timeout"), nextInput = doc.getElementById("setting-health-probe-timeout");
  assert.equal(legacyInput.readOnly, true, "legacy health.timeout input is readOnly");
  assert.equal(nextInput.parentNode.querySelector(".field-hint"), null, "probe timeout keeps no persistent gray hint line (tooltip carries detail)");
  const nextTipBtn = nextInput.parentNode.querySelector(".setting-info-btn");
  assert.ok(nextTipBtn, "probe timeout has info button");
  const nextNote = () => {
    env.emit(nextTipBtn, "mouseenter");
    const tipEl = doc.getElementById("settingInfoTip");
    const txt = tipEl && !tipEl.hidden ? tipEl.textContent : "";
    env.emit(nextTipBtn, "mouseleave");
    return txt;
  };
  const legacyNote = () => legacyInput.parentNode.querySelector(".field-hint").textContent;
  assert.ok(legacyNote().includes("5s") && legacyNote().includes("生效"), "legacy note rendered with real input ref and active legacy value: " + legacyNote());
  assert.ok(nextNote().includes("5s") && nextNote().includes("不走通道默认"), "next note warns 0s falls back to legacy 5s not channel default: " + nextNote());

  edit(env, "setting-health-probe-timeout", "4s");
  assert.ok(legacyNote().includes("4s") && legacyNote().includes("重新生效"), "legacy note explains override and revival on 0s: " + legacyNote());
  assert.ok(nextNote().includes("4s") && nextNote().includes("5s") && nextNote().includes("而非通道默认"), "next note states new-over-legacy priority and 0s fallback: " + nextNote());

  // English live translation of dynamic notes -> no CJK
  env.window.LinkgateI18n.setLang("en");
  await env.settle(10);
  assert.ok(!/[\u4e00-\u9fff]/.test(legacyNote()) && !/[\u4e00-\u9fff]/.test(nextNote()), "dynamic notes fully translated in English: " + legacyNote() + " | " + nextNote());
  env.window.LinkgateI18n.setLang("zh");
  await env.settle(8);

  // 填入新字段 copies legacy into new field; legacy value itself never enters PUT
  const copyBtn = Array.from(legacyInput.parentNode.querySelectorAll(".field-hint button")).find(b => b.textContent === "填入新字段");
  assert.ok(copyBtn, "copy-to-new button rendered");
  click(env, copyBtn);
  assert.equal(nextInput.value, "5s");
  edit(env, "setting-health-timeout", "9s"); // programmatic write to readonly must not create draft
  await saveSection(env);
  assert.equal(writes.length, 1, "one save PUT");
  assert.equal(writes[0].body.health.probe.timeout, "5s");
  assert.ok(!Object.prototype.hasOwnProperty.call(writes[0].body.health, "timeout"), "legacy health.timeout never included in PUT");

  // Default legacy 3s + new blank -> channel default note; blank new probe timeout saves as "0s" never ""
  const f2 = settingsFixture(null); f2.settings.health.timeout = "3s"; f2.settings.health.probe.timeout = "2s";
  const env2 = await bootPanel({ ...makeOptions({ settings: f2 }), indexFile: INDEX });
  const w2 = captureWrites(env2);
  await openSection(env2, "health");
  const n2btn = env2.doc.getElementById("setting-health-probe-timeout").parentNode.querySelector(".setting-info-btn");
  env2.emit(n2btn, "mouseenter");
  const n2text = env2.doc.getElementById("settingInfoTip").textContent;
  env2.emit(n2btn, "mouseleave");
  assert.ok(n2text.includes("通道默认（CF 8s，其余 3s）"), "channel default tooltip when legacy is 3s inert");
  edit(env2, "setting-health-probe-timeout", "");
  await saveSection(env2);
  assert.equal(w2.length, 1);
  assert.equal(w2[0].body.health.probe.timeout, "0s", "blank new global probe timeout normalized to 0s string");
});

await test("所有全局时长字段空值与负值核对：普通时长留空拦截，health.probe.timeout 空映射 0s", async () => {
  const env = await bootPanel({ ...makeOptions(), indexFile: INDEX });
  const doc = env.doc;
  const writes = captureWrites(env);
  await openSection(env, "connect");
  edit(env, "setting-http-connect_timeout", "");
  await saveSection(env);
  assert.equal(writes.length, 0, "blank http.connect_timeout blocked locally (backend would 400)");
  assert.ok(doc.getElementById("settingsError").textContent.includes("不能为空"));
  edit(env, "setting-http-connect_timeout", "-2s");
  await saveSection(env);
  assert.equal(writes.length, 0, "negative http.connect_timeout blocked");
  edit(env, "setting-http-connect_timeout", "0s");
  await saveSection(env);
  assert.equal(writes.length, 1, "0s accepted for http.connect_timeout");
  assert.deepEqual(writes[0].body, { http: { connect_timeout: "0s" } });

  edit(env, "setting-retry-backoff", "");
  await saveSection(env);
  assert.equal(writes.length, 1, "blank retry.backoff blocked");
});

await test("共享排序反例①：A 在 R1 改 recent 后 B 提交 R2(added)，A 拖拽保存仍用 R1 旧票且票/模式/顺序为一份草稿", async () => {
  const g1 = service("alpha", [upstream("r1", { kind: "zt" })], { active: "r1" });
  const g2 = service("beta", [upstream("r2", { kind: "cf" })], { active: "r2" });
  const env = await bootPanel({ ...makeOptions(), status: statusOf([g1, g2], { revision: '"R1"', last_seq: 0, ui: { service_order: ["alpha", "beta"], sort_mode: "manual" } }), indexFile: INDEX });
  const doc = env.doc;
  const localSel = doc.getElementById("serviceSort");
  localSel.value = "volume"; localSel.onchange(); // personal pref = volume
  assert.equal(env.getPref("sort"), "volume");

  let serverRev = '"R1"', serverMode = "manual", serverOrder = ["alpha", "beta"];
  const orderPuts = [];
  const baseFetch = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    if ((init.method || "GET").toUpperCase() === "PUT" && String(url).endsWith("/ui/order")) {
      const body = JSON.parse(init.body), ifMatch = (init.headers || {})["If-Match"];
      orderPuts.push({ body, ifMatch });
      if (ifMatch !== serverRev) return { ok: false, status: 412, text: async () => JSON.stringify({ error: "revision mismatch" }) };
      if (body.sort_mode !== undefined) serverMode = body.sort_mode;
      if (body.service_order) serverOrder = body.service_order;
      return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true }) };
    }
    return baseFetch(url, init);
  };
  void serverMode; void serverOrder;

  // A enters shared adjust at R1 and changes draft mode to recent
  click(env, doc.getElementById("editSharedOrder")); await env.settle(5);
  click(env, doc.getElementById("confirmDelete")); await env.settle(12);
  const modeSel = doc.getElementById("sharedSortModeSelect");
  assert.equal(modeSel.value, "manual");
  modeSel.value = "recent"; modeSel.onchange();
  assert.equal(modeSel.value, "recent");
  assert.equal(env.getPref("sort"), "volume", "shared mode draft never writes personal linkgate.sort");

  // B commits at R2 setting sort_mode=added; A polls and sees R2
  serverRev = '"R2"';
  env.status.revision = '"R2"';
  env.status.ui = { service_order: ["alpha", "beta"], sort_mode: "added" };
  await env.poll();
  assert.equal(modeSel.value, "recent", "A's uncommitted mode draft not wiped by poll");

  // A drags/reorders (up arrow on beta) after B's R2 commit -> explicit manual switch on dropdown, ticket must still be R1
  const ups = Array.from(doc.querySelectorAll(".ov-row button")).filter(b => (b.getAttribute("aria-label") || "").startsWith("服务上移"));
  click(env, ups[1]); await env.settle(8);
  assert.equal(modeSel.value, "manual", "dragging under non-manual draft switches shared mode dropdown to manual");
  click(env, doc.getElementById("stagedOrderSave")); await env.settle(5);
  click(env, doc.getElementById("confirmDelete")); await env.settle(25);

  assert.equal(orderPuts.length, 1, "exactly one PUT attempted");
  assert.equal(orderPuts[0].ifMatch, '"R1"', "A never borrows polled R2 ticket for its R1 draft");
  assert.equal(orderPuts[0].body.sort_mode, "manual", "submitted sort_mode matches manual dropdown at drag");
  assert.deepEqual(orderPuts[0].body.service_order, ["beta", "alpha"], "order in PUT is A's staged order draft");
  assert.equal(serverRev, '"R2"', "B's R2 state not overwritten (412 rejected)");
  assert.equal(doc.getElementById("conflictDialog").open, true, "stale ticket rejected via 412 conflict dialog");

  // Keep draft keeps ticket+mode+order together (no rebase onto R2)
  click(env, doc.getElementById("conflictKeepBtn")); await env.settle(8);
  assert.equal(doc.getElementById("conflictDialog").open, false);
  assert.equal(modeSel.value, "manual");
  assert.equal(doc.getElementById("stagedOrderBar").hidden, false, "staged order draft kept while keeping conflict draft");

  // Discard stale draft via conflict refresh -> no blind resend, draft cleared, personal view sort restored
  click(env, doc.getElementById("stagedOrderSave")); await env.settle(5);
  click(env, doc.getElementById("confirmDelete")); await env.settle(25);
  assert.ok(orderPuts.length >= 2, "second PUT attempted on draft keep retry");
  assert.ok(orderPuts.every(p => p.ifMatch === '"R1"'), "no PUT ever uses R2 ticket");
  click(env, doc.getElementById("conflictRetryBtn")); await env.settle(25);
  const afterDiscard = orderPuts.length;
  assert.equal(doc.getElementById("stagedOrderBar").hidden, true, "discarding stale draft exits adjust cleanly");
  assert.equal(env.getPref("sort"), "volume", "personal stored sort preference never polluted");
  assert.equal(doc.getElementById("serviceSort").value, env.getPref("sort"), "session personal sort restored to stored preference (not left at config)");
});

await test("共享排序反例②：非 manual 返回不按旧 service_order 重排；非 manual 下拖动明确切 manual 并同步下拉", async () => {
  // Server returns recent order [beta, alpha] while stale manual service_order says [alpha, beta]
  const g1 = service("alpha", [upstream("r1", { kind: "zt" })], { active: "r1" });
  const g2 = service("beta", [upstream("r2", { kind: "cf" })], { active: "r2" });
  const ui = { service_order: ["alpha", "beta"], sort_mode: "recent" };
  const env = await bootPanel({ ...makeOptions({ ui }), status: statusOf([g1, g2], { revision: '"S1"', last_seq: 0, ui }), indexFile: INDEX });
  env.status.groups = [g2, g1]; // backend sorted by recent
  const doc = env.doc;
  const localSel = doc.getElementById("serviceSort");
  localSel.value = "config"; localSel.onchange();
  await env.poll();
  const sidebarNames = () => Array.from(doc.querySelectorAll("#serviceList .service-item strong")).map(e => e.textContent);
  const rowNames = () => Array.from(doc.querySelectorAll(".ov-row")).map(r => r.dataset.svc);
  assert.deepEqual(sidebarNames(), ["beta", "alpha"], "non-manual recent /status order kept, not re-sorted by old service_order");
  assert.deepEqual(rowNames(), ["beta", "alpha"], "overview rows keep server recent order");

  const modeSel = doc.getElementById("sharedSortModeSelect");
  click(env, doc.getElementById("editSharedOrder")); await env.settle(5);
  click(env, doc.getElementById("confirmDelete")); await env.settle(12);
  assert.equal(modeSel.value, "recent", "shared mode select reflects server recent mode");

  // Up/down move under recent: dropdown immediately manual; subsequent submit consistent
  const ups = Array.from(doc.querySelectorAll(".ov-row button")).filter(b => (b.getAttribute("aria-label") || "").startsWith("服务上移"));
  click(env, ups[1]); await env.settle(8);
  assert.equal(modeSel.value, "manual", "dragging under recent sets dropdown to manual");
  assert.equal(env.getPref("sort"), "config", "local linkgate.sort preference untouched by shared manual draft");

  // User changes mode dropdown again after drag -> dropdown and PUT still consistent (recent, not manual)
  modeSel.value = "recent"; modeSel.onchange();
  assert.equal(modeSel.value, "recent");
  const orderPuts = [];
  const baseFetch = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    if ((init.method || "GET").toUpperCase() === "PUT" && String(url).endsWith("/ui/order")) {
      orderPuts.push({ body: JSON.parse(init.body), ifMatch: (init.headers || {})["If-Match"], dropdownShown: modeSel.value });
      return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true }) };
    }
    return baseFetch(url, init);
  };
  click(env, doc.getElementById("stagedOrderSave")); await env.settle(5);
  click(env, doc.getElementById("confirmDelete")); await env.settle(25);
  assert.equal(orderPuts.length, 1);
  assert.equal(orderPuts[0].ifMatch, '"S1"');
  assert.equal(orderPuts[0].body.sort_mode, orderPuts[0].dropdownShown, "submitted sort_mode always equals dropdown value shown at submit");
  assert.deepEqual(orderPuts[0].body.service_order, ["alpha", "beta"], "staged manual order list sent in full");
  assert.equal(doc.getElementById("serviceSort").value, env.getPref("sort"), "personal view select synced back to stored preference after save");
});

console.log(`\n通过 ${passed} / ${passed + failed}${failed ? `，失败 ${failed}` : ""}`);
if (failed) process.exitCode = 1;
