#!/usr/bin/env node
/*
 * Service form (group editor) field contract guards: path_mode, full timeout_overrides
 * (including tri-state disable_compression), baseline merge preservation, open-time If-Match,
 * and single-use TLS risk re-confirmation on service path identity changes.
 *
 * Drives the real inline panel script via the offline DOM/fetch harness in
 * scripts/flow-regression.mjs. No server, browser, network or third-party packages.
 *
 * Run: node internal/ui/group_editor_test.mjs
 */
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  bootPanel, openService, service, upstream, statusOf, statsOf, statsGroup,
} from "../../scripts/flow-regression.mjs";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const INDEX = process.env.LINKGATE_INDEX_FILE || path.join(HERE, "assets", "index.html");

let passed = 0, failed = 0;
async function test(name, fn) {
  try { await fn(); passed++; console.log("ok - " + name); }
  catch (err) {
    failed++;
    console.log("not ok - " + name);
    console.log(String(err && err.stack || err).split("\n").slice(0, 10).map(l => "    " + l).join("\n"));
  }
}

const resp = (data, status = 200) => ({ ok: status >= 200 && status < 300, status, text: async () => JSON.stringify(data) });
const $ = (env, id) => env.doc.getElementById(id);
const fieldInput = (env, id) => $(env, "field-" + id);
const hasCjk = s => /[\u3400-\u9fff]/.test(String(s || ""));

function baseUpstreams() {
  return [upstream("plain", { url: "http://up.example.com/v1", tls_insecure_skip_verify: false })];
}

async function bootWithGroup(group, rev = '"rev-open"') {
  const cfgGroup = JSON.parse(JSON.stringify(group));
  const statusGroup = JSON.parse(JSON.stringify(group));
  return bootPanel({
    indexFile: INDEX,
    status: statusOf([statusGroup], { revision: rev }),
    stats: statsOf([statsGroup(group.name, [])]),
    config: { revision: rev, groups: [cfgGroup], yaml: "version: 1\ngroups: []\n" },
  });
}

function trackGroupPuts(env, onPut) {
  const puts = [], base = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    const p = String(url).replace(/^.*\/__linkgate\/v1/, "");
    if (p === "/groups" && String(init.method || "GET").toUpperCase() === "PUT") {
      const rec = { body: JSON.parse(init.body), headers: init.headers || {} };
      puts.push(rec);
      const custom = onPut && (await onPut(puts.length, rec));
      return custom || resp({ ok: true, revision: '"rev-saved"' });
    }
    return base(url, init);
  };
  return puts;
}

async function openSvcEditor(env, name = "svc-a") {
  await openService(env, name);
  const editBtn = Array.from(env.doc.querySelectorAll("button")).find(b => b.getAttribute("aria-label") === "编辑服务" || b.getAttribute("aria-label") === "Edit service");
  assert.ok(editBtn, "service edit button present in detail header");
  env.click(editBtn);
  await env.waitFor(() => $(env, "field-path_mode") && $(env, "editorSave") && !$(env, "editorSave").disabled, 2000);
  await env.settle(12);
}

async function submitEditor(env) {
  env.emit($(env, "editorForm"), "submit", { cancelable: true });
  await env.settle(30);
}

const labelText = input => input.parentNode.querySelector("label").textContent;
async function switchToEnglish(env) {
  const lang = () => env.window.LinkgateI18n?.lang || String(env.doc.documentElement.lang || "").slice(0, 2);
  if (lang() === "en") return;
  const btn = $(env, "langToggle");
  if (btn) env.click(btn);
  else {
    const sel = $(env, "langSelect");
    assert.ok(sel, "either legacy #langToggle or integrated #langSelect present");
    sel.value = "en";
    env.emit(sel, "change", {});
  }
  await env.settle(12);
  assert.equal(lang(), "en", "switched UI to English via available language control");
}

await test("服务表单提供完整 path_mode 与 11 个 timeout_overrides 字段（含三态），无常驻长说明且英文无 CJK", async () => {
  const g = service("svc-a", baseUpstreams(), {
    path_mode: "legacy",
    timeout_overrides: { connect_timeout: "2s", stream_idle_timeout: "30s", disable_compression: false, max_idle_conns_per_host: 8 },
  });
  const env = await bootWithGroup(g);
  await openSvcEditor(env);
  const pm = fieldInput(env, "path_mode"), dc = fieldInput(env, "disable_compression");
  assert.ok(pm && dc, "path_mode and disable_compression controls exist");
  assert.deepEqual(Array.from(pm.querySelectorAll("option")).map(o => o.value), ["", "legacy", "segments"]);
  assert.deepEqual(Array.from(dc.querySelectorAll("option")).map(o => o.value), ["", "true", "false"]);
  assert.equal(pm.value, "legacy", "path_mode preselected to stored value");
  assert.equal(dc.value, "false", "explicit false disable_compression shown as 关闭");
  assert.equal(fieldInput(env, "max_idle_conns_per_host").value, "8");
  assert.equal(fieldInput(env, "stream_idle_timeout").value, "30s");
  assert.equal(fieldInput(env, "connect_timeout").value, "2s");
  const toIds = ["connect_timeout", "tls_handshake_timeout", "response_header_timeout", "stream_idle_timeout", "upload_idle_timeout", "idle_conn_timeout", "reconnect_after_idle", "keep_alive", "response_header_warn_after", "max_idle_conns_per_host", "disable_compression"];
  for (const id of toIds) assert.ok(fieldInput(env, id), "timeout_overrides control present: " + id);
  assert.ok(!$(env, "editorFields").textContent.includes("兼容提示：此服务按原有普通前缀规则"), "verbose static pathNote paragraph removed");

  await switchToEnglish(env);
  assertNoCjkLabels([pm, dc, fieldInput(env, "max_idle_conns_per_host")]);
  assert.equal(dc.value, "false", "language switch preserves form draft value");
  function assertNoCjkLabels(inputs) {
    for (const inp of inputs) {
      assert.ok(!hasCjk(labelText(inp)), "label translated: " + labelText(inp));
      assert.ok(!hasCjk(inp.title), "title translated: " + inp.title);
      if (inp.tagName === "SELECT") for (const o of inp.querySelectorAll("option")) assert.ok(!hasCjk(o.textContent), "option translated: " + o.textContent);
    }
  }
});

await test("未修改字段省略且保留旧票 If-Match；无改动直接关闭不发 PUT", async () => {
  const tov = { connect_timeout: "2s", stream_idle_timeout: "30s", disable_compression: false };
  const env = await bootWithGroup(service("svc-a", baseUpstreams(), { path_mode: "legacy", timeout_overrides: tov }));
  const puts = trackGroupPuts(env);
  await openSvcEditor(env);
  // External edits happen while the form is open; editor must keep its open-time ticket.
  env.config.revision = '"rev-external"'; env.status.revision = '"rev-external"';
  fieldInput(env, "comment").value = "only note changed";
  await submitEditor(env);
  assert.equal(puts.length, 1, "one PUT sent");
  assert.deepEqual(Object.keys(puts[0].body).sort(), ["comment", "name"], "only changed comment + name sent: " + JSON.stringify(puts[0].body));
  assert.equal(puts[0].headers["If-Match"], '"rev-open"', "open-time revision sent as If-Match, not fresh revision");

  await openSvcEditor(env, "svc-a");
  await submitEditor(env);
  assert.equal(puts.length, 1, "untouched edit sends no PUT");
});

await test("path_mode 存储形态保持不强制转换，显式修改提交合法字符串（绝不为 null）", async () => {
  for (const pm of [undefined, "", "legacy", "segments"]) {
    const opts = {}; if (pm !== undefined) opts.path_mode = pm;
    const env = await bootWithGroup(service("svc-a", baseUpstreams(), opts));
    await openSvcEditor(env);
    assert.equal(fieldInput(env, "path_mode").value, pm || "", "initial select value matches stored representation");
    fieldInput(env, "comment").value = "touch-only-comment";
    const puts = trackGroupPuts(env);
    await submitEditor(env);
    assert.equal(puts.length, 1);
    assert.ok(!("path_mode" in puts[0].body), "untouched path_mode omitted from PUT so backend preserves exact stored string");
  }
  // Explicit change to segments and explicit reset to "" (legacy default, never null).
  const env = await bootWithGroup(service("svc-a", baseUpstreams(), { path_mode: "" }));
  await openSvcEditor(env);
  fieldInput(env, "path_mode").value = "segments";
  const puts = trackGroupPuts(env);
  await submitEditor(env);
  assert.equal(puts[0].body.path_mode, "segments");

  const env2 = await bootWithGroup(service("svc-a", baseUpstreams(), { path_mode: "segments" }));
  await openSvcEditor(env2);
  fieldInput(env2, "path_mode").value = "";
  const puts2 = trackGroupPuts(env2);
  await submitEditor(env2);
  assert.ok("path_mode" in puts2[0].body && puts2[0].body.path_mode === "" && typeof puts2[0].body.path_mode === "string", 'reset sends "" string, never null');
});

await test("timeout_overrides 以基线对象加变更控件合并：兄弟覆盖与未改动键完整保留且不泄露到顶层", async () => {
  const tov = {
    connect_timeout: "2s", tls_handshake_timeout: "3s", response_header_timeout: "0s",
    stream_idle_timeout: "45s", upload_idle_timeout: "0s", idle_conn_timeout: "0s",
    reconnect_after_idle: "0s", keep_alive: "30s", response_header_warn_after: "5s",
    max_idle_conns_per_host: 8, disable_compression: true,
  };
  const env = await bootWithGroup(service("svc-a", baseUpstreams(), { timeout_overrides: tov }));
  await openSvcEditor(env);
  fieldInput(env, "upload_idle_timeout").value = "12s";
  const puts = trackGroupPuts(env);
  await submitEditor(env);
  assert.equal(puts.length, 1);
  const expected = { ...tov, upload_idle_timeout: "12s" };
  assert.deepEqual(puts[0].body.timeout_overrides, expected, "all baseline siblings survive replacement object");
  assert.equal("upload_idle_timeout" in puts[0].body, false, "nested override key not sent at group top level");
  assert.equal("connect_timeout" in puts[0].body, false);
});

await test("timeout_overrides 三态与继承：disable_compression false / null / true，0s 与 0 继承，兄弟 false 不被吞", async () => {
  const baseTov = { connect_timeout: "4s", stream_idle_timeout: "45s", max_idle_conns_per_host: 8, disable_compression: true };

  // Explicit false (not omitted/null).
  const e1 = await bootWithGroup(service("svc-a", baseUpstreams(), { timeout_overrides: baseTov }));
  await openSvcEditor(e1);
  fieldInput(e1, "disable_compression").value = "false";
  const p1 = trackGroupPuts(e1); await submitEditor(e1);
  assert.strictEqual(p1[0].body.timeout_overrides.disable_compression, false);
  assert.equal(p1[0].body.timeout_overrides.connect_timeout, "4s");

  // Reset to inherit: disable_compression -> null, duration blank -> 0s, max_idle -> integer 0.
  const e2 = await bootWithGroup(service("svc-a", baseUpstreams(), { timeout_overrides: baseTov }));
  await openSvcEditor(e2);
  fieldInput(e2, "disable_compression").value = "";
  fieldInput(e2, "stream_idle_timeout").value = "";
  fieldInput(e2, "max_idle_conns_per_host").value = "0";
  const p2 = trackGroupPuts(e2); await submitEditor(e2);
  const to2 = p2[0].body.timeout_overrides;
  assert.ok("disable_compression" in to2 && to2.disable_compression === null, "inherit sends explicit null within replacement");
  assert.equal(to2.stream_idle_timeout, "0s");
  assert.ok(to2.max_idle_conns_per_host === 0 && Number.isInteger(to2.max_idle_conns_per_host));
  assert.equal(to2.connect_timeout, "4s", "untouched sibling kept");

  // Baseline disable_compression=false survives an unrelated timeout edit; explicit true round-trip.
  const e3 = await bootWithGroup(service("svc-a", baseUpstreams(), { timeout_overrides: { connect_timeout: "4s", disable_compression: false } }));
  await openSvcEditor(e3);
  fieldInput(e3, "keep_alive").value = "60s";
  fieldInput(e3, "disable_compression").value = "true";
  const p3 = trackGroupPuts(e3); await submitEditor(e3);
  assert.equal(p3[0].body.timeout_overrides.disable_compression, true);
  assert.equal(p3[0].body.timeout_overrides.keep_alive, "60s");
});

await test("timeout_overrides 输入校验：非法时长或负/小数 max_idle 拦截并内联报错，修正后保存", async () => {
  const env = await bootWithGroup(service("svc-a", baseUpstreams(), { timeout_overrides: { stream_idle_timeout: "45s" } }));
  await openSvcEditor(env);
  const puts = trackGroupPuts(env);
  fieldInput(env, "stream_idle_timeout").value = "-5s";
  fieldInput(env, "max_idle_conns_per_host").value = "-1";
  await submitEditor(env);
  assert.equal(puts.length, 0, "invalid inputs never sent");
  assert.equal($(env, "error-stream_idle_timeout").hidden, false, "duration field error shown inline");
  assert.equal($(env, "error-max_idle_conns_per_host").hidden, false, "max_idle field error shown inline");
  assert.equal($(env, "editor").open, true, "editor stays open with draft");

  fieldInput(env, "stream_idle_timeout").value = "1m30s";
  fieldInput(env, "max_idle_conns_per_host").value = "4";
  await submitEditor(env);
  assert.equal(puts.length, 1, "valid corrected form saves");
  assert.equal(puts[0].body.timeout_overrides.stream_idle_timeout, "1m30s");
  assert.equal(puts[0].body.timeout_overrides.max_idle_conns_per_host, 4);
});

await test("TLS 风险重确认：path_mode/segments strip 变更影响存量 insecure HTTPS 时先弹风险框、取消保留草稿不提交、确认后提交", async () => {
  const ups = [
    upstream("insec", { url: "https://insecure.example.com/api", tls_insecure_skip_verify: true }),
    upstream("httpflag", { url: "http://plain.example.com/api", tls_insecure_skip_verify: true }),
  ];
  const env = await bootWithGroup(service("svc-a", ups, { path_mode: "legacy", strip_prefix: "/v1" }), '"rev-tls"');
  const puts = trackGroupPuts(env);
  await openSvcEditor(env);
  fieldInput(env, "path_mode").value = "segments";
  await submitEditor(env);
  assert.equal(puts.length, 0, "no PUT before TLS risk confirmation");
  assert.equal($(env, "riskDialog").open, true, "risk dialog shown for insecure HTTPS path identity change");

  env.click($(env, "riskCancel")); await env.settle(8);
  assert.equal($(env, "riskDialog").open, false);
  assert.equal(puts.length, 0, "cancel sends nothing");
  assert.equal(fieldInput(env, "path_mode").value, "segments", "cancel keeps edited draft in form");
  assert.equal($(env, "editor").open, true);

  await submitEditor(env);
  assert.equal($(env, "riskDialog").open, true, "resubmit re-prompts confirmation");
  env.click($(env, "riskAccept")); await env.settle(30);
  assert.equal(puts.length, 1, "accept submits once");
  assert.equal(puts[0].body.path_mode, "segments");
  assert.equal(puts[0].headers["If-Match"], '"rev-tls"');

  // Segments strip_prefix change also re-triggers (mirrors previewPathScope).
  const env2 = await bootWithGroup(service("svc-a", ups, { path_mode: "segments", strip_prefix: "/api" }));
  await openSvcEditor(env2);
  const puts2 = trackGroupPuts(env2);
  fieldInput(env2, "strip_prefix").value = "/api/v2";
  await submitEditor(env2);
  assert.equal(puts2.length, 0);
  assert.equal($(env2, "riskDialog").open, true, "segments strip_prefix change prompts risk");
  env.click($(env2, "riskAccept")); await env.settle(30);
  assert.equal(puts2.length, 1);
  assert.equal(puts2[0].body.strip_prefix, "/api/v2");
});

await test("TLS 风险重确认边界：legacy 仅改 strip 或无 insecure HTTPS 不弹；失败保存后授权失效须重确认", async () => {
  const insecUps = [upstream("insec", { url: "https://insecure.example.com/api", tls_insecure_skip_verify: true })];

  // Legacy strip-only change: previewPathScope both empty -> no unnecessary risk prompt.
  const eLegacy = await bootWithGroup(service("svc-a", insecUps, { path_mode: "legacy", strip_prefix: "" }));
  await openSvcEditor(eLegacy);
  const pLegacy = trackGroupPuts(eLegacy);
  fieldInput(eLegacy, "strip_prefix").value = "/v2";
  await submitEditor(eLegacy);
  assert.equal($(eLegacy, "riskDialog").open, false, "legacy strip-only change does not prompt TLS risk");
  assert.equal(pLegacy.length, 1, "legacy strip edit saves directly");

  // No insecure HTTPS routes -> no prompt even for path_mode change.
  const eSafe = await bootWithGroup(service("svc-a", baseUpstreams(), { path_mode: "legacy" }));
  await openSvcEditor(eSafe);
  const pSafe = trackGroupPuts(eSafe);
  fieldInput(eSafe, "path_mode").value = "segments";
  await submitEditor(eSafe);
  assert.equal($(eSafe, "riskDialog").open, false);
  assert.equal(pSafe.length, 1);

  // Failed save consumes single-use authorization: next attempt must re-prompt.
  const env = await bootWithGroup(service("svc-a", insecUps, { path_mode: "legacy" }));
  const puts = trackGroupPuts(env, () => resp({ error: "simulated write failure" }, 500));
  await openSvcEditor(env);
  fieldInput(env, "path_mode").value = "segments";
  await submitEditor(env);
  assert.equal($(env, "riskDialog").open, true);
  env.click($(env, "riskAccept")); await env.settle(30);
  assert.equal(puts.length, 1, "first authorized PUT attempted once");
  assert.equal($(env, "editor").open, true, "failed save keeps editor open");

  await submitEditor(env);
  assert.equal(puts.length, 1, "failed save did NOT auto-retry or reuse stale authorization");
  assert.equal($(env, "riskDialog").open, true, "re-confirmation required after failed save");
  env.click($(env, "riskCancel")); await env.settle(5);
  assert.equal(puts.length, 1, "cancel after failure still sends nothing");
  assert.equal(fieldInput(env, "path_mode").value, "segments", "form draft retained through failed save and cancel");
});

await test("TLS 风险判定对齐 Go unverifiedTarget：URL 前导空白 TrimSpace 后 HTTPS+跳过验证仍触发确认，HTTP 不误触发", async () => {
  // Oracle case: YAML route URL has a leading space and skips verification on HTTPS.
  const ups = [
    upstream("insec", { url: "  https://insecure.example.com/api  ", tls_insecure_skip_verify: true }),
    upstream("http", { url: "  http://plain.example.com/api  ", tls_insecure_skip_verify: true }),
  ];
  const env = await bootWithGroup(service("svc-a", ups, { path_mode: "legacy" }));
  await openSvcEditor(env);
  const puts = trackGroupPuts(env);
  fieldInput(env, "path_mode").value = "segments";
  await submitEditor(env);
  assert.equal(puts.length, 0, "no PUT before confirmation for whitespace-prefixed HTTPS insecure URL");
  assert.equal($(env, "riskDialog").open, true, "risk dialog shown for trimmed https:// URL (matches Go TrimSpace)");
  env.click($(env, "riskAccept")); await env.settle(30);
  assert.equal(puts.length, 1, "confirm submits once");
  assert.equal(puts[0].body.path_mode, "segments");

  // Leading-space http:// URL with skip flag is not insecure HTTPS under Go Base() (scheme check after trim).
  const eHttp = await bootWithGroup(service("svc-a", [upstream("h", { url: "  http://plain.example.com  ", tls_insecure_skip_verify: true })], { path_mode: "legacy" }));
  await openSvcEditor(eHttp);
  const pHttp = trackGroupPuts(eHttp);
  fieldInput(eHttp, "path_mode").value = "segments";
  await submitEditor(eHttp);
  assert.equal($(eHttp, "riskDialog").open, false, "http:// URL does not trigger HTTPS risk prompt");
  assert.equal(pHttp.length, 1);

  // Missing host after https:// fails Go Base() and must not count as insecure HTTPS.
  const eBad = await bootWithGroup(service("svc-a", [upstream("bad", { url: " https:///nohost ", tls_insecure_skip_verify: true })], { path_mode: "legacy" }));
  await openSvcEditor(eBad);
  const pBad = trackGroupPuts(eBad);
  fieldInput(eBad, "path_mode").value = "segments";
  await submitEditor(eBad);
  assert.equal($(eBad, "riskDialog").open, false, "hostless https URL fails Base() and does not count as insecure HTTPS");
  assert.equal(pBad.length, 1);
});

console.log(`\n通过 ${passed} / ${passed + failed}`);
if (failed > 0) process.exit(1);
