#!/usr/bin/env node
/*
 * Settings save guard regressions: while a section PUT /settings is in flight the user must not
 * leave settings (sidebar, dashboard, breadcrumb toolbar, mobile topnav, master switcher,
 * cancel button, Escape, section nav) or submit a duplicate write; on finish or re-mount all
 * busy/inert state must reset so settings never becomes permanently inoperable.
 *
 * Offline DOM/fetch harness from scripts/flow-regression.mjs. No server, browser or network.
 * Run: node internal/ui/settings_guard_test.mjs
 */
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { bootPanel, click, service, upstream, statusOf, statsOf, statsGroup } from "../../scripts/flow-regression.mjs";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const INDEX = process.env.LINKGATE_INDEX_FILE || path.join(HERE, "assets", "index.html");

let passed = 0, failed = 0;
async function test(name, fn) {
  try { await fn(); passed++; console.log("ok - " + name); }
  catch (err) {
    failed++;
    console.log("not ok - " + name);
    console.log(String(err && err.stack || err).split("\n").slice(0, 12).map(l => "    " + l).join("\n"));
  }
}

const resp = (data, status = 200) => ({ ok: status >= 200 && status < 300, status, text: async () => JSON.stringify(data) });
function deferred() { let resolve, reject; const promise = new Promise((res, rej) => { resolve = res; reject = rej; }); return { promise, resolve, reject }; }

function settingsFixture(rev = '"rev-1"') {
  const settings = {
    retry: { mode: "connect", max_attempts: 3, backoff: "100ms" },
    http: { connect_timeout: "2s", tls_handshake_timeout: "5s", response_header_timeout: "60s" },
    log: { level: "info", ring_size: 300 },
  };
  const fields = [
    ["retry.mode", "hot"], ["retry.max_attempts", "hot"], ["retry.backoff", "hot"],
    ["http.connect_timeout", "hot"], ["http.tls_handshake_timeout", "hot"], ["http.response_header_timeout", "hot"],
    ["log.level", "hot"], ["log.ring_size", "hot"],
  ].map(([path, effect]) => ({ path, effect }));
  return { settings, active_settings: settings, fields, pending_restart: [], revision: rev };
}

async function bootWithSettings(settings = settingsFixture()) {
  const upsA = [upstream("a-main", { url: "https://a.example.com/v1" })];
  const upsB = [upstream("b-main", { url: "https://b.example.com/v1" })];
  const gA = service("alpha", upsA, { listen: "127.0.0.1:18081" }), gB = service("beta", upsB, { listen: "127.0.0.1:18082" });
  const env = await bootPanel({
    indexFile: INDEX,
    status: statusOf([gA, gB], { revision: '"inst-1"' }),
    stats: statsOf([statsGroup("alpha", []), statsGroup("beta", [])]),
    config: { revision: '"inst-1"', groups: [gA, gB], yaml: "version: 1\ngroups: []\n" },
    settings,
  });
  return env;
}

function interceptPutSettings(env, handler) {
  const puts = [], base = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    const p = String(url).replace(/^.*\/__linkgate\/v1/, "");
    if (p === "/settings" && String(init.method || "GET").toUpperCase() === "PUT") {
      puts.push({ body: JSON.parse(init.body), headers: init.headers || {} });
      return handler(puts.length, puts[puts.length - 1]);
    }
    return base(url, init);
  };
  return puts;
}

async function enterConnectSection(env) {
  click(env, env.doc.getElementById("settingsButton"));
  await env.waitFor(() => env.doc.querySelectorAll(".settings-nav-item").length === 6, 2000);
  await env.settle(15);
  const nav = Array.from(env.doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "connect");
  click(env, nav); await env.settle(12);
  const input = env.doc.getElementById("setting-retry-backoff");
  assert.ok(input, "connect section backoff input rendered");
  return input;
}

function makeDraft(env, value = "275ms") {
  const input = env.doc.getElementById("setting-retry-backoff");
  input.value = value; env.emit(input, "input", {}); env.emit(input, "change", {});
  return input;
}

function stillInConnect(env, ctx = "") {
  assert.equal(env.doc.getElementById("breadcrumb").textContent, "设置", ctx + ": breadcrumb stays 设置");
  assert.equal(env.doc.getElementById("settingsPage").parentNode, env.doc.getElementById("serviceDetail"), ctx + ": settings page still mounted in main pane");
  assert.ok(env.doc.getElementById("setting-retry-backoff"), ctx + ": connect section fields still shown");
}

function outerNavDisabled(env, expected) {
  assert.equal(env.doc.getElementById("settingsCancel").disabled, expected, "settingsCancel disabled=" + expected);
  assert.equal(env.doc.getElementById("dashboardButton").disabled, expected, "dashboardButton disabled=" + expected);
  assert.equal(env.doc.getElementById("topnavOverview").disabled, expected, "topnavOverview disabled=" + expected);
  assert.equal(env.doc.getElementById("settingsFields").inert, expected, "settingsFields.inert=" + expected);
  for (const b of env.doc.querySelectorAll(".settings-nav-item")) assert.equal(b.disabled, expected, "section nav disabled=" + expected);
  for (const b of env.doc.querySelectorAll("#serviceList .service-item")) assert.equal(b.disabled, expected, "sidebar service item disabled=" + expected);
}

await test("保存中侧栏/概览/移动导航/master/取消/Esc/分区均无法离开或弹放弃框；完成后全部复位且可正常离开", async () => {
  const env = await bootWithSettings();
  const gate = deferred(), puts = interceptPutSettings(env, () => gate.promise);
  const input = await enterConnectSection(env);
  makeDraft(env, "275ms");

  click(env, env.doc.getElementById("settingsSave"));
  await env.settle(12);
  assert.equal(puts.length, 1, "one PUT started");
  assert.equal(env.doc.getElementById("settingsFields").inert, true, "fields inert during save");
  outerNavDisabled(env, true);

  const byText = (root, sel, txt) => Array.from(root.querySelectorAll(sel)).find(el => el.textContent.includes(txt));
  const svcBtn = byText(env.doc.getElementById("serviceList"), ".service-item", "beta");
  const topBeta = Array.from(env.doc.getElementById("topnavServices").querySelectorAll(".topnav-item")).find(b => b.textContent.includes("beta"));
  const masterBtn = byText(env.doc.getElementById("serviceDetail"), ".svc-master-item", "beta");
  const logsNav = Array.from(env.doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "logs");
  const connNav = Array.from(env.doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "connect");

  // Fire all navigation & leave attempts mid-save (shim fires handlers even on disabled nodes -> tests JS guards too).
  env.click(svcBtn);
  env.click(env.doc.getElementById("dashboardButton"));
  env.click(env.doc.getElementById("topnavOverview"));
  if (topBeta) env.click(topBeta);
  if (masterBtn) env.click(masterBtn);
  env.click(env.doc.getElementById("settingsButton"));
  env.click(env.doc.getElementById("settingsCancel"));
  env.click(env.doc.getElementById("openYaml"));
  env.click(logsNav);
  env.keyOn(connNav, "ArrowDown");
  const esc = env.emit(env.window, "keydown", { key: "Escape", repeat: false });
  await env.settle(10);

  assert.equal(esc.defaultPrevented, true, "Escape default prevented during save");
  assert.equal(env.doc.getElementById("discard").open, false, "no unsaved-discard confirm dialog opens mid-save");
  assert.equal(env.doc.getElementById("yamlDialog").open, false, "YAML dialog not opened mid-save");
  assert.equal(env.doc.getElementById("confirmation").open, false, "no confirmation dialog opened mid-save");
  stillInConnect(env, "after all mid-save leave attempts");
  assert.equal(puts.length, 1, "still exactly one PUT in flight");

  // Complete save successfully.
  gate.resolve(resp({ ok: true, revision: '"rev-2"', pending_restart: [], message: "已保存" }));
  await env.waitFor(() => !env.doc.getElementById("settingsFields").inert && !env.doc.getElementById("settingsCancel").disabled, 2000);
  await env.settle(16);
  outerNavDisabled(env, false);
  assert.equal(env.doc.getElementById("settingsFields").inert, false, "inert cleared after save");
  assert.deepEqual(env.errors, [], "no async handler errors during save guards");

  // Post-save (now clean) leaving settings works normally without confirmation.
  env.click(svcBtn);
  await env.waitFor(() => env.doc.getElementById("breadcrumb").textContent === "beta", 2000);
});

await test("保存中重复点击/表单提交只发一次 PUT /settings（重入保护）", async () => {
  const env = await bootWithSettings();
  const gate = deferred(), puts = interceptPutSettings(env, () => gate.promise);
  await enterConnectSection(env);
  makeDraft(env, "220ms");

  const saveBtn = env.doc.getElementById("settingsSave"), form = env.doc.getElementById("settingsForm");
  click(env, saveBtn);
  await env.settle(6);
  env.click(saveBtn);
  env.emit(form, "submit", { cancelable: true });
  env.emit(form, "submit", { cancelable: true });
  await env.settle(10);
  assert.equal(puts.length, 1, "exactly one PUT despite repeated clicks and submits");
  gate.resolve(resp({ ok: true, revision: '"rev-2"', pending_restart: [] }));
  await env.waitFor(() => !env.doc.getElementById("settingsFields").inert, 2000);
  assert.deepEqual(Object.keys(puts[0].body), ["retry"], "PUT patch only carries retry section key");
  assert.equal(puts[0].body.retry.backoff, "220ms");
  assert.equal(puts[0].headers["If-Match"], '"rev-1"');
});

await test("保存失败（500）后解除禁用、保留草稿与分区位置，空闲后可正常取消确认离开", async () => {
  const env = await bootWithSettings();
  const gate = deferred(), puts = interceptPutSettings(env, () => gate.promise);
  await enterConnectSection(env);
  makeDraft(env, "310ms");

  click(env, env.doc.getElementById("settingsSave"));
  await env.settle(10);
  outerNavDisabled(env, true);

  gate.resolve(resp({ error: "disk write failed for unit test" }, 500));
  await env.waitFor(() => !env.doc.getElementById("settingsFields").inert && !env.doc.getElementById("settingsCancel").disabled, 2000);
  await env.settle(16);
  outerNavDisabled(env, false);
  stillInConnect(env, "after failed save");
  assert.equal(env.doc.getElementById("settingsError").hidden, false, "error shown after failed save");
  assert.ok(env.doc.getElementById("settingsError").textContent.includes("disk write failed"), "backend error surfaced");
  assert.equal(env.doc.getElementById("setting-retry-backoff").value, "310ms", "draft value preserved");

  // Now idle and dirty: normal cancel asks discard confirmation and allows leaving.
  click(env, env.doc.getElementById("settingsCancel"));
  await env.settle(8);
  assert.equal(env.doc.getElementById("discard").open, true, "idle dirty cancel opens discard confirm");
  click(env, env.doc.getElementById("discardAccept"));
  await env.waitFor(() => env.doc.getElementById("breadcrumb").textContent !== "设置", 2000);
  assert.equal(env.doc.getElementById("settingsFields").inert, false);
  assert.equal(puts.length, 1, "no extra PUT after cancel");
});

await test("412 冲突保存后同样恢复非忙外壳与可用字段，草稿保留", async () => {
  const env = await bootWithSettings();
  const puts = interceptPutSettings(env, () => resp({ error: "config revision mismatch" }, 412));
  await enterConnectSection(env);
  makeDraft(env, "190ms");
  click(env, env.doc.getElementById("settingsSave"));
  await env.waitFor(() => !env.doc.getElementById("settingsFields").inert && !env.doc.getElementById("settingsCancel").disabled, 2000);
  await env.settle(16);
  assert.equal(puts.length, 1);
  outerNavDisabled(env, false);
  assert.ok(env.doc.getElementById("conflictDialog").open, "conflict dialog shown on 412");
  click(env, env.doc.getElementById("conflictKeepBtn"));
  await env.settle(10);
  assert.equal(env.doc.getElementById("conflictDialog").open, false);
  assert.equal(env.doc.getElementById("setting-retry-backoff").value, "190ms", "draft kept after closing conflict");
});

await test("挂载复位：缓存 settingsPage 残留 inert/禁用 时重进设置自动清零并可保存", async () => {
  const env = await bootWithSettings();
  const input = await enterConnectSection(env);
  // Simulate residue on the cached DOM node before leaving while idle (e.g. older failed teardown).
  env.doc.getElementById("settingsFields").inert = true;
  env.doc.getElementById("settingsCancel").disabled = true;
  env.doc.getElementById("dashboardButton").disabled = true;
  const nav = Array.from(env.doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "connect");
  nav.disabled = true;
  click(env, Array.from(env.doc.getElementById("serviceList").querySelectorAll(".service-item")).find(b => b.textContent.includes("alpha")));
  await env.waitFor(() => env.doc.getElementById("breadcrumb").textContent === "alpha", 2000);

  // Re-enter settings (cached #settingsPage is reused).
  await enterConnectSection(env);
  assert.equal(env.doc.getElementById("settingsFields").inert, false, "mount resets stale settingsFields.inert");
  assert.equal(env.doc.getElementById("settingsCancel").disabled, false, "cancel button enabled after re-mount");
  assert.equal(env.doc.getElementById("dashboardButton").disabled, false, "dashboard enabled after re-mount");
  for (const b of env.doc.querySelectorAll(".settings-nav-item")) assert.equal(b.disabled, false, "section nav enabled after re-mount");

  const puts = interceptPutSettings(env, () => resp({ ok: true, revision: '"rev-5"', pending_restart: [] }));
  makeDraft(env, "410ms");
  click(env, env.doc.getElementById("settingsSave"));
  await env.waitFor(() => puts.length === 1 && !env.doc.getElementById("settingsFields").inert, 2000);
  assert.equal(puts[0].body.retry.backoff, "410ms", "re-mounted settings can actually submit edits");
  assert.deepEqual(env.errors, []);
});

console.log(`\n通过 ${passed} / ${passed + failed}`);
if (failed > 0) process.exit(1);
