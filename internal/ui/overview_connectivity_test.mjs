#!/usr/bin/env node
/*
 * Overview lifecycle & connectivity-vs-render error separation guards.
 * Runs the real inline <script> from internal/ui/assets/index.html via the offline
 * DOM/fetch harness in scripts/flow-regression.mjs. No server, browser or network.
 *
 * Run: node internal/ui/overview_connectivity_test.mjs
 */
import assert from "node:assert/strict";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  bootPanel, click, openService, service, upstream, statusOf, statsOf, statsGroup,
  flowCanvasIn, flowPaths,
} from "../../scripts/flow-regression.mjs";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const INDEX = process.env.LINKGATE_INDEX_FILE || path.join(HERE, "assets", "index.html");
const ZERO = "0001-01-01T00:00:00Z";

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

const resp = (data, status = 200) => ({ ok: status >= 200 && status < 300, status, text: async () => JSON.stringify(data) });

function interceptFetch(env, hook) {
  const base = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    const p = String(url).replace(/^.*\/__linkgate\/v1/, "");
    const out = await hook(p, init, base, url);
    if (out !== undefined) return out;
    return base(url, init);
  };
  return base;
}

function freshUpstream(name, priority, group = "fresh-svc") {
  return {
    group, name, url: "https://api.example.com/v1", priority, status: "unknown",
    configured_enabled: true, enabled: true, kind: "direct", comment: "",
    tls_insecure_skip_verify: false, consecutive_failures: 0, consecutive_successes: 0,
    probe_failures: 0, probe_successes: 0, down_since: ZERO, up_since: ZERO, last_success_at: ZERO,
    reach: false, class: "", http_status: 0, last_probe_at: ZERO, last_probe_ok: false,
    last_probe_latency_ms: 0, last_request_at: ZERO, last_request_latency_ms: 0,
    last_request_error_current: false, requests_ok: 0, requests_failed: 0,
    request_buckets: [], failovers_out: 0, selected_total: 0, selected_as_backup: 0,
  };
}
function freshGroup(name, ups, listen = "127.0.0.1:19080") {
  return { name, listen, comment: "", protocol: "http", ua_rules: null, upstreams: ups, active: ups[0]?.name || "", last_request_at: ZERO, request_buckets: null };
}
function assertConnected(env, ctx = "") {
  assert.equal(env.doc.getElementById("conntext").textContent, "面板已连接后台", ctx + " conntext");
  assert.ok(env.doc.getElementById("conndot").classList.contains("ok"), ctx + " conndot should be ok");
  assert.ok(!env.doc.getElementById("notice").textContent.includes("无法连接内核"), ctx + " notice must not claim kernel unreachable: " + env.doc.getElementById("notice").textContent);
}

await test("DOM 仿真契约：insertBefore 非子节点参照抛 NotFoundError，同父移动索引正确", async () => {
  const env = await bootPanel({ indexFile: INDEX, status: statusOf([]), stats: statsOf([]) });
  const host = env.doc.createElement("div");
  const a = env.doc.createElement("i"), b = env.doc.createElement("i"), c = env.doc.createElement("i"), ref = env.doc.createElement("b");
  host.append(a, b);
  assert.throws(() => host.insertBefore(c, ref), e => e && e.name === "NotFoundError", "non-child ref must throw NotFoundError");
  assert.equal(host.childNodes.length, 2, "failed insertBefore must not mutate children");
  host.insertBefore(b, a); // move b before a within same parent
  assert.equal(host.childNodes[0], b);
  assert.equal(host.childNodes[1], a);
});

await test("空态概览(0服务)→真实弹窗新建主备(0请求/未探测/零时间)→详情↔概览反复往返不抛不误报", async () => {
  const env = await bootPanel({
    indexFile: INDEX,
    status: statusOf([], { revision: '"r1"' }),
    stats: statsOf([]),
    config: { revision: '"r1"', groups: [], yaml: "version: 1\ngroups: []\n" },
  });
  assert.ok(env.doc.getElementById("overviewEmpty"), "zero-service empty overview expected");
  assert.ok(!env.doc.getElementById("overviewStyle")?.isConnected, "layout controls hidden in zero-service state");

  let rev = 1;
  env.onMutation = (p, method, body) => {
    if (p === "/groups" && method === "POST") {
      rev++;
      const ups = (body.upstreams || []).map((u, i) => ({ ...freshUpstream(u.name, u.priority || (i + 1) * 10, body.name), url: u.url, kind: u.kind || "direct" }));
      const g = freshGroup(body.name, ups, body.listen);
      g.path_mode = body.path_mode;
      env.status.groups.push(g);
      env.status.revision = `"r${rev}"`;
      env.stats.groups.push(statsGroup(g.name, [], { total: 0, success: 0, failed: 0, health: "unknown", last_request_at: ZERO }));
      env.stats.service_count = env.status.groups.length;
      env.stats.line_count += ups.length;
      env.config.revision = `"r${rev}"`;
      env.config.groups.push(g);
      return { ok: true };
    }
  };

  const addBtn = Array.from(env.doc.getElementById("overviewEmpty").querySelectorAll("button")).find(b => b.textContent === "填写原服务地址");
  click(env, addBtn);
  await env.waitFor(() => env.doc.getElementById("quickServiceDialog").open, 1500);
  env.doc.getElementById("qsMainUrl").value = "https://api.example.com/v1";
  env.emit(env.doc.getElementById("qsMainUrl"), "input");
  env.doc.getElementById("qsBackupUrl").value = "https://backup.example.com/v1";
  env.emit(env.doc.getElementById("qsBackupUrl"), "input");
  env.doc.getElementById("qsName").value = "fresh-svc";
  env.emit(env.doc.getElementById("qsName"), "input");
  env.doc.getElementById("qsPort").value = "19080";
  env.emit(env.doc.getElementById("qsPort"), "input");
  env.emit(env.doc.getElementById("quickServiceForm"), "submit");
  await env.waitFor(() => !env.doc.getElementById("quickServiceDialog").open && env.doc.getElementById("breadcrumb").textContent === "fresh-svc" && !env.doc.getElementById("qsOnboarding").hidden, 2000);
  await env.settle(20);
  assertConnected(env, "after create detail");

  for (let round = 0; round < 4; round++) {
    click(env, round % 2 === 0 ? env.doc.getElementById("dashboardButton") : env.doc.getElementById("backToOverview"));
    await env.settle(20);
    await env.poll();
    assertConnected(env, "overview round " + round);
    const row = env.doc.querySelector('.ov-row[data-svc="fresh-svc"]');
    assert.ok(row, "overview row rendered on round " + round);
    assert.ok(row.textContent.includes("待测试"), "unprobed summary shown");
    assert.equal(row.querySelector(".ov-row-note").textContent, "暂无请求", "zero-time last_request_at must not render blank '最近请求 '");
    assert.ok(env.doc.getElementById("ovSummary").textContent.includes("1 个服务"));
    assert.ok(env.doc.getElementById("ovSummary").textContent.includes("2 条线路"));
    assert.ok(env.doc.querySelector(".dash-flow-section"), "dashboard flow section preserved");

    if (!env.doc.querySelector(".ov-row-detail")) click(env, row.querySelector(".ov-row-main")); // expand routes summary
    await env.settle(8);
    assert.ok(env.doc.querySelector(".ov-mini-routes"), "expanded route summary rendered");
    const openBtn = Array.from(row.querySelectorAll("button")).find(b => b.textContent === "详情");
    click(env, openBtn);
    await env.settle(16);
    assert.equal(env.doc.getElementById("breadcrumb").textContent, "fresh-svc", "detail reached from overview row");
    assertConnected(env, "detail round " + round);
  }
  assert.deepEqual(env.errors, [], "no async handler errors: " + env.errors.map(e => e && e.stack || e).join(" | "));
});

await test("只有本地入口(0线路)与空态互切、卡片布局在 /stats 缺组或失败时不误报", async () => {
  const localOnly = freshGroup("local-only", [], "127.0.0.1:19081");
  const env = await bootPanel({
    indexFile: INDEX,
    status: statusOf([localOnly], { revision: '"r1"' }),
    stats: statsOf([statsGroup("local-only", [], { total: 0 })], { line_count: 0 }),
    prefs: { overviewLayout: "list" },
  });
  const sideBtn = Array.from(env.doc.getElementById("serviceList").children).find(el => el.textContent.includes("local-only"));
  click(env, sideBtn);
  await env.settle(20);
  assert.equal(env.doc.getElementById("breadcrumb").textContent, "local-only");
  assert.ok(env.doc.getElementById("routes").textContent.includes("还没有线路"), "detail zero-route hint shown");
  click(env, env.doc.getElementById("dashboardButton"));
  await env.settle(16);
  click(env, env.doc.querySelector('.ov-row[data-svc="local-only"] .ov-row-main'));
  await env.settle(8);
  assert.ok(env.doc.querySelector(".ov-row-detail").textContent.includes("还没有线路"));
  assertConnected(env, "local-only overview");

  // Drop /stats entries and fail /stats outright: cards must render '—', never st.total TypeError.
  const cardsBtn = env.doc.querySelector('#overviewStyle button[data-layout="cards"]');
  click(env, cardsBtn);
  await env.settle(8);
  env.stats = statsOf([], { line_count: 0 });
  await env.poll();
  assertConnected(env, "cards missing stats group");
  assert.ok(env.doc.querySelector('.overview-card[data-svc="local-only"]'), "card rendered for group missing in /stats");

  interceptFetch(env, p => p === "/stats" ? resp({ error: "stats unavailable" }, 500) : undefined);
  click(env, env.doc.getElementById("dashboardButton")); // ensure re-render path
  await env.settle(10);
  await env.poll();
  assertConnected(env, "cards with /stats 500");
});

await test("Safari 无 Array.prototype.at 且 last_request_at 缺失/空串时概览正常渲染", async () => {
  for (const layout of ["list", "cards"]) {
    const g = freshGroup("old-safari", [freshUpstream("主线", 10, "old-safari")], "127.0.0.1:19082");
    g.upstreams[0].last_request_at = "";
    const sg = statsGroup("old-safari", [], { total: 0 });
    delete sg.last_request_at;
    const env = await bootPanel({
      indexFile: INDEX, status: statusOf([g], { revision: '"r1"' }), stats: statsOf([sg]),
      prefs: { overviewLayout: layout },
    });
    await env.settle(10);
    // Remove Array.prototype.at inside this vm realm only (simulates Safari < 15.4).
    const vm = await import("node:vm");
    vm.runInContext("delete Array.prototype.at;", env.context);
    assert.equal(vm.runInContext("typeof Array.prototype.at", env.context), "undefined");
    await env.poll();
    assertConnected(env, "no .at overview " + layout);
    assert.ok(env.doc.querySelector('[data-svc="old-safari"]'), "service visible without .at");
  }
});

await test("真实断网 / 401 / HTTP 503 如实显示不隐藏，保持重试且恢复后自动清错", async () => {
  const g = freshGroup("svc-a", [freshUpstream("主线", 10, "svc-a")]);
  for (const kind of ["network", "401", "503"]) {
    const env = await bootPanel({
      indexFile: INDEX, status: statusOf([g], { revision: '"r1"' }), stats: statsOf([statsGroup("svc-a", [])]),
    });
    let mode = kind, statusCalls = 0;
    interceptFetch(env, p => {
      if (p !== "/status") return undefined;
      statusCalls++;
      if (mode === "network") throw new TypeError("Load failed");
      if (mode === "401") return resp({ error: "invalid token" }, 401);
      if (mode === "503") return resp({ error: "overloaded" }, 503);
      return undefined;
    });
    await env.poll();
    const before = statusCalls;
    if (kind === "network") {
      assert.equal(env.doc.getElementById("conntext").textContent, "面板连不上后台");
      assert.ok(env.doc.getElementById("notice").textContent.includes("无法连接内核：Load failed（每 2 秒重试）"));
    } else if (kind === "401") {
      assert.equal(env.doc.getElementById("conntext").textContent, "令牌无效");
      assert.ok(env.doc.getElementById("notice").textContent.includes("令牌无效"));
      assert.ok(!env.doc.getElementById("notice").textContent.includes("无法连接内核"));
    } else {
      assert.equal(env.doc.getElementById("conntext").textContent, "内核错误");
      assert.ok(env.doc.getElementById("notice").textContent.includes("内核返回 HTTP 503"));
      assert.ok(!env.doc.getElementById("notice").textContent.includes("overloaded"), "status poll must not echo backend error body");
    }
    assert.ok(env.doc.getElementById("conndot").classList.contains("err"), kind + " dot err");
    await env.poll(); // 2s retry tick must still run while failing
    assert.ok(statusCalls > before, "keeps polling while disconnected");

    mode = "ok"; // backend recovered
    await env.poll();
    assertConnected(env, "auto recovered from " + kind);
    assert.equal(env.doc.getElementById("notice").textContent, "", kind + " notice cleared after recovery");
  }
});

await test("渲染异常不误报网络断线、不隐藏同期真断线、不毁 YAML 草稿且下轮轮询自动恢复", async () => {
  const g = freshGroup("svc-r", [freshUpstream("主线", 10, "svc-r")]);
  const env = await bootPanel({
    indexFile: INDEX, status: statusOf([g], { revision: '"r1"' }),
    stats: statsOf([statsGroup("svc-r", [])]),
    config: { revision: '"r1"', groups: [g], yaml: "version: 1\ngroups:\n  - name: svc-r\n" },
  });
  click(env, env.doc.getElementById("openYaml"));
  await env.waitFor(() => !!env.doc.getElementById("cfgtext").value, 1500);
  const draft = env.doc.getElementById("cfgtext").value + "# unsaved draft\n";
  env.doc.getElementById("cfgtext").value = draft;
  env.emit(env.doc.getElementById("cfgtext"), "input");
  assert.equal(env.doc.getElementById("cfgstate").textContent, "未保存");

  // Fault injection on a DOM node used on every dashboard render, independent of render signatures.
  const titleEl = env.doc.getElementById("dashFlowTitle");
  assert.ok(titleEl, "dash flow title exists");
  const protoDesc = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(titleEl), "textContent");
  let failRender = false, failNetwork = false;
  Object.defineProperty(titleEl, "textContent", {
    configurable: true,
    get() { return protoDesc.get.call(this); },
    set(v) { if (failRender) throw new Error("synthetic overview render boom"); protoDesc.set.call(this, v); },
  });
  interceptFetch(env, p => {
    if (p === "/status" && failNetwork) throw new TypeError("Failed to fetch");
    return undefined;
  });

  failRender = true;
  await env.poll();
  await env.poll(); // poll() itself must never reject or leak unhandled rejections
  assertConnected(env, "render error while connected");
  assert.ok(env.doc.getElementById("notice").textContent.includes("渲染"), "render error labelled as render issue: " + env.doc.getElementById("notice").textContent);
  assert.equal(env.doc.getElementById("cfgtext").value, draft, "dirty YAML draft preserved during render error polls");

  // Simultaneous real network failure + render failure: real disconnect must win and stay visible.
  failNetwork = true;
  await env.poll();
  assert.equal(env.doc.getElementById("conntext").textContent, "面板连不上后台", "true disconnect not hidden by render error");
  assert.ok(env.doc.getElementById("notice").textContent.includes("无法连接内核"), "real disconnect notice stays visible");
  assert.equal(env.doc.getElementById("cfgtext").value, draft, "draft still preserved during disconnect");

  // Network recovers, render still failing: report render issue without claiming disconnect.
  failNetwork = false;
  await env.poll();
  assertConnected(env, "network recovered render still failing");
  assert.ok(env.doc.getElementById("notice").textContent.includes("渲染"), "render error notice shown once connected");

  // Render fault gone: next 2s poll auto-recovers notice and view; draft remains untouched.
  failRender = false;
  await env.poll();
  assertConnected(env, "render auto recovered");
  assert.equal(env.doc.getElementById("notice").textContent, "", "render notice cleared on successful render");
  assert.equal(env.doc.getElementById("cfgtext").value, draft, "dirty YAML draft still intact after recovery");
  assert.deepEqual(env.errors, [], "no unhandled handler errors");
});

await test("三类桑基与选择交互保留：全局三列、各服务小图、详情图与路径选中", async () => {
  const g = service("flow-svc", [upstream("api-main", { priority: 10 })], { listen: "127.0.0.1:19090" });
  const s = statsGroup("flow-svc", [{ ua: "codex", line: "api-main", count: 6, failed: 0 }], { total: 6, success: 6, failed: 0 });
  const env = await bootPanel({
    indexFile: INDEX, status: statusOf([g], { revision: '"r1"' }), stats: statsOf([s], { line_count: 1 }),
  });
  // Global 3-column sankey
  assert.equal(env.doc.querySelectorAll(".dash-flow-section .flow-col").length, 3);
  const gCanvas = flowCanvasIn(env.doc.querySelector(".dash-flow-section"));
  assert.ok(gCanvas && flowPaths(gCanvas).length >= 1, "global flow paths drawn");
  click(env, flowPaths(gCanvas)[0].hit);
  await env.settle(8);
  assert.ok(flowPaths(gCanvas)[0].on || env.doc.querySelector(".dash-flow-section .flow-detail").textContent.length > 0, "global path selection works");

  // Per-service mini graphs
  const miniBtn = Array.from(env.doc.querySelectorAll(".dash-flow-section .segmented button")).find(b => b.dataset.mode === "services");
  click(env, miniBtn);
  await env.settle(12);
  assert.ok(flowCanvasIn(env.doc.querySelector(".dash-flow-grid")), "per-service mini sankey drawn");

  // Service detail sankey
  await openService(env, "flow-svc");
  assert.ok(flowCanvasIn(env.doc.getElementById("flowSection")), "service detail sankey drawn");
});

await test("负测：渲染异常提示与控制台均不回显地址、密钥、参数或本地配置路径", async () => {
  const g = freshGroup("sec-r", [freshUpstream("主线", 10, "sec-r")]);
  const env = await bootPanel({
    indexFile: INDEX, status: statusOf([g], { revision: '"r1"' }), stats: statsOf([statsGroup("sec-r", [])]),
  });
  const sentinels = ["SENTINEL_HOST_10_9_8_7", "SENTINEL_PASS_9988", "SENTINEL_QUERY_TOKEN_77", "SENTINEL_USER_DIR_SECRET"];
  const rawMsg = `dial https://u:${sentinels[1]}@${sentinels[0]}:8443/v1?token=${sentinels[2]} from ${sentinels[3]}/config.yaml`;
  const logged = [];
  env.sandbox.console = { error: (...a) => logged.push(a.map(String).join(" ")), warn() {}, log() {}, info() {} };

  const titleEl = env.doc.getElementById("dashFlowTitle");
  const protoDesc = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(titleEl), "textContent");
  let failRender = true;
  Object.defineProperty(titleEl, "textContent", {
    configurable: true,
    get() { return protoDesc.get.call(this); },
    set(v) { if (failRender) throw new Error(rawMsg); protoDesc.set.call(this, v); },
  });
  await env.poll();
  await env.poll();
  const nText = env.doc.getElementById("notice").textContent;
  assert.ok(nText.includes("渲染异常"), "safe render notice shown: " + nText);
  for (const s of sentinels) {
    assert.ok(!nText.includes(s), "notice leaked render error detail: " + s);
    assert.ok(!logged.join("\n").includes(s), "console leaked render error detail: " + s);
  }
  assertConnected(env, "render failure keeps backend connected");

  failRender = false;
  await env.poll();
  assert.equal(env.doc.getElementById("notice").textContent, "", "render notice auto cleared after recovery");
});

await test("负测：状态轮询 HTTP 故障只显示状态码与 401 指引，不回显后端任意 error 文案；具体操作仍显真实错误与保稿", async () => {
  const g = freshGroup("sec-s", [freshUpstream("主线", 10, "sec-s")]);
  const env = await bootPanel({
    indexFile: INDEX, status: statusOf([g], { revision: '"r1"' }), stats: statsOf([statsGroup("sec-s", [])]),
    config: { revision: '"r1"', groups: [g], yaml: "version: 1\ngroups:\n  - name: sec-s\n" },
  });
  click(env, env.doc.getElementById("openYaml"));
  await env.waitFor(() => !!env.doc.getElementById("cfgtext").value, 1500);
  const draft = env.doc.getElementById("cfgtext").value + "# keep-me-draft\n";
  env.doc.getElementById("cfgtext").value = draft;
  env.emit(env.doc.getElementById("cfgtext"), "input");

  let statusCode = 502, backendErr = "dial tcp SENTINEL_UP_HOST:9000 refused token=SENTINEL_BACKEND_SECRET";
  interceptFetch(env, (p) => {
    if (p === "/status") return resp({ error: backendErr }, statusCode);
    if (p === "/reload") return resp({ error: "reload rejected at upstream SENTINEL_OP_DETAIL" }, 409);
    return undefined;
  });

  await env.poll();
  let n = env.doc.getElementById("notice").textContent;
  assert.equal(env.doc.getElementById("conntext").textContent, "内核错误");
  assert.ok(n.includes("HTTP 502"), "status code kept: " + n);
  assert.ok(!n.includes("SENTINEL_UP_HOST") && !n.includes("SENTINEL_BACKEND_SECRET") && !n.includes("dial tcp"), "backend 502 body not echoed: " + n);
  assert.equal(env.doc.getElementById("cfgtext").value, draft, "local dirty draft intact during status failures");

  statusCode = 400; backendErr = "yaml invalid in /example/SENTINEL_CFG_PATH with key=SENTINEL_KEY_X";
  await env.poll();
  n = env.doc.getElementById("notice").textContent;
  assert.ok(n.includes("HTTP 400") && !n.includes("SENTINEL_CFG_PATH") && !n.includes("SENTINEL_KEY_X"), "HTTP 400 body not echoed: " + n);

  statusCode = 401; backendErr = "SENTINEL_RAW_401_BODY";
  await env.poll();
  n = env.doc.getElementById("notice").textContent;
  assert.ok(n.includes("令牌无效") && n.includes("/__linkgate/ui") && !n.includes("SENTINEL_RAW_401_BODY"), "401 fixed guidance only: " + n);

  // Specific operation (/reload) still reports its own real backend error rather than a generic redaction.
  statusCode = 200; backendErr = "";
  click(env, env.doc.getElementById("reloadDialogAccept"));
  await env.settle(20);
  assert.ok(env.doc.getElementById("reloadDialogError").textContent.includes("SENTINEL_OP_DETAIL"), "specific op keeps real error: " + env.doc.getElementById("reloadDialogError").textContent);
  assert.equal(env.doc.getElementById("cfgtext").value, draft, "local dirty draft still intact after failed op");
});

await test("负测：断线恢复只清自有提示，不误清同期重载成功通知；渲染恢复亦不误清后续操作反馈", async () => {
  const g = freshGroup("reload-ok", [freshUpstream("主线", 10, "reload-ok")]);
  const env = await bootPanel({
    indexFile: INDEX, status: statusOf([g], { revision: '"r1"' }), stats: statsOf([statsGroup("reload-ok", [])]),
  });
  let netDown = true;
  interceptFetch(env, (p, init, base, url) => {
    if (p === "/status" && netDown) throw new TypeError("Load failed");
    if (p === "/reload") { netDown = false; return base(url, init); } // connectivity back before reload's finally poll()
    return undefined;
  });
  await env.poll();
  assert.equal(env.doc.getElementById("conntext").textContent, "面板连不上后台");
  click(env, env.doc.getElementById("reloadDialogAccept"));
  const toastEl = env.doc.getElementById("copyToast");
  await env.waitFor(() => !toastEl.hidden && toastEl.textContent.includes("已重新加载 config.yaml") && env.doc.getElementById("conntext").textContent === "面板已连接后台", 2000);
  await env.settle(10);
  assertConnected(env, "after reload recovery");
  assert.equal(env.doc.getElementById("reloadResult").textContent, "", "clean reload uses only toast, not topbar reloadResult");
  assert.ok(!env.doc.getElementById("notice").textContent.includes("已重新加载 config.yaml"), "clean reload not duplicated into #notice");

  // Later user feedback replaces an owned render notice -> successful render poll must not wipe it.
  const titleEl = env.doc.getElementById("dashFlowTitle");
  const protoDesc = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(titleEl), "textContent");
  let failRender = true;
  Object.defineProperty(titleEl, "textContent", {
    configurable: true,
    get() { return protoDesc.get.call(this); },
    set(v) { if (failRender) throw new Error("x"); protoDesc.set.call(this, v); },
  });
  await env.poll();
  assert.ok(env.doc.getElementById("notice").textContent.includes("渲染异常"));
  env.sandbox.navigator.clipboard.writeText = async () => { throw new Error("denied"); };
  failRender = false;
  // Copy local address button in detail view triggers a real user feedback notice.
  const sideBtn = Array.from(env.doc.getElementById("serviceList").children).find(el => el.textContent.includes("reload-ok"));
  click(env, sideBtn);
  await env.settle(12);
  const copyBtn = Array.from(env.doc.querySelectorAll("button")).find(b => b.getAttribute("aria-label") === "复制本地地址");
  assert.ok(copyBtn, "copy address button present");
  click(env, copyBtn);
  await env.settle(10);
  assert.ok(env.doc.getElementById("notice").textContent.includes("复制失败"), "copy failure feedback shown");
  await env.poll(); // overview renders cleanly on next poll
  assert.ok(env.doc.getElementById("notice").textContent.includes("复制失败"), "render recovery did not wipe later user feedback");
});

await test("复制成功独立浮动 toast：约2秒消失、连续复制重置且旧计时器不误清、不动断线通知、失败保留手抄", async () => {
  const g = freshGroup("copy-svc", [freshUpstream("主线", 10, "copy-svc")], "127.0.0.1:19501");
  const env = await bootPanel({
    indexFile: INDEX, status: statusOf([g], { revision: '"r1"' }), stats: statsOf([statsGroup("copy-svc", [])]),
  });
  await openService(env, "copy-svc");
  const doc = env.doc, toast = doc.getElementById("copyToast"), noticeEl = doc.getElementById("notice");
  assert.ok(toast, "floating copy toast element present");
  assert.equal(toast.hidden, true, "toast initially hidden");

  // Fake timers only inside the vm (openService/waitFor above already used real timers).
  let nextId = 0;
  const timers = new Map();
  env.sandbox.setTimeout = (fn, ms) => { const id = ++nextId; timers.set(id, { fn, ms, canceled: false }); return id; };
  env.sandbox.clearTimeout = id => { const t = timers.get(id); if (t) t.canceled = true; };
  const toastTimers = () => Array.from(timers.values()).filter(t => t.ms === 2000);
  const copyBtn = Array.from(doc.querySelectorAll("button")).find(b => b.getAttribute("aria-label") === "复制本地地址");
  assert.ok(copyBtn, "service header copy button present");

  const copied = [];
  env.sandbox.navigator.clipboard.writeText = async t => { copied.push(t); };
  click(env, copyBtn); await env.settle(12);
  assert.deepEqual(copied, ["http://127.0.0.1:19501"]);
  assert.equal(toast.hidden, false, "toast shown on copy success");
  assert.equal(toast.textContent, "已复制本地地址");
  assert.equal(noticeEl.textContent, "", "copy success does not write global #notice");
  assert.equal(toastTimers().length, 1, "exactly one ~2s toast timer scheduled");
  const t1 = toastTimers()[0];

  // Second copy resets timer; firing stale timer1 manually must NOT hide newer toast.
  click(env, copyBtn); await env.settle(12);
  const timers2 = toastTimers();
  const t2 = timers2.find(t => t !== t1);
  assert.ok(t2, "second copy schedules a fresh timer");
  assert.ok(t1.canceled, "old toast timer cleared on consecutive copy");
  t1.fn(); // simulate already-queued stale callback ignoring clearTimeout
  assert.equal(toast.hidden, false, "stale timer callback cannot clear newer toast");
  assert.equal(toast.textContent, "已复制本地地址");

  // Disconnection notice in #notice is independent: toast and its timer never touch it.
  let netDown = true;
  interceptFetch(env, (p) => { if (p === "/status" && netDown) throw new TypeError("Load failed"); return undefined; });
  await env.poll();
  assert.equal(doc.getElementById("conntext").textContent, "面板连不上后台");
  const offlineNotice = noticeEl.textContent;
  assert.ok(offlineNotice, "disconnect notice present in #notice");
  t2.fn();
  assert.equal(toast.hidden, true, "own timer hides toast after ~2s");
  assert.equal(noticeEl.textContent, offlineNotice, "toast timer does NOT clear disconnect notice");

  // Failure hides any lingering success toast and leaves manual-copy guidance (with address) in #notice.
  netDown = false; await env.poll();
  click(env, copyBtn); await env.settle(10);
  assert.equal(toast.hidden, false, "toast visible again before failure");
  env.sandbox.navigator.clipboard.writeText = async () => { throw new Error("denied"); };
  click(env, copyBtn); await env.settle(12);
  assert.equal(toast.hidden, true, "failed copy dismisses previous success toast");
  assert.ok(noticeEl.textContent.includes("复制失败，请手动复制") && noticeEl.textContent.includes("http://127.0.0.1:19501"), "manual copy address shown on failure: " + noticeEl.textContent);
  for (const t of timers.values()) t.fn();
  assert.ok(noticeEl.textContent.includes("复制失败，请手动复制"), "old timers never clear manual-copy failure notice");

  // Overview expanded row text button also uses floating toast on success.
  click(env, doc.getElementById("dashboardButton"));
  await env.waitFor(() => doc.querySelector('.ov-row[data-svc="copy-svc"] .ov-row-main'), 2000);
  click(env, doc.querySelector('.ov-row[data-svc="copy-svc"] .ov-row-main')); await env.settle(10);
  const ovCopy = Array.from(doc.querySelectorAll(".ov-row-detail button")).find(b => b.textContent === "复制本地地址");
  assert.ok(ovCopy, "overview row copy button present");
  env.sandbox.navigator.clipboard.writeText = async () => {};
  click(env, ovCopy); await env.settle(10);
  assert.equal(toast.hidden, false, "overview row copy success shows toast");
  assert.ok(!noticeEl.textContent.includes("已复制本地地址"), "overview row copy success does not write #notice");

  // English UI translates toast text automatically on language switch.
  const language = doc.getElementById("langSelect");
  if (language) {
    language.value = "en";
    env.emit(language, "change");
  } else {
    click(env, doc.getElementById("langToggle"));
  }
  await env.settle(10);
  assert.equal(toast.textContent, "Local URL copied", "visible toast follows English switch: " + toast.textContent);
});

await test("有按钮内短反馈的复制（接入提示条）只改按钮文案、不弹第二份浮动 toast", async () => {
  const env = await bootPanel({
    indexFile: INDEX,
    status: statusOf([], { revision: '"r1"' }), stats: statsOf([]),
    config: { revision: '"r1"', groups: [], yaml: "version: 1\ngroups: []\n" },
  });
  let rev = 1;
  env.onMutation = (p, method, body) => {
    if (p === "/groups" && method === "POST") {
      rev++;
      const ups = (body.upstreams || []).map((u, i) => ({ ...freshUpstream(u.name, u.priority || (i + 1) * 10, body.name), url: u.url, kind: u.kind || "direct" }));
      const g = freshGroup(body.name, ups, body.listen); g.path_mode = body.path_mode;
      env.status.groups.push(g); env.status.revision = `"r${rev}"`;
      env.stats.groups.push(statsGroup(g.name, [], { total: 0, success: 0, failed: 0, health: "unknown", last_request_at: ZERO }));
      env.stats.service_count = env.status.groups.length; env.stats.line_count += ups.length; env.config.revision = `"r${rev}"`;
      env.config.groups.push(g);
      return { ok: true };
    }
  };
  click(env, Array.from(env.doc.getElementById("overviewEmpty").querySelectorAll("button")).find(b => b.textContent === "填写原服务地址"));
  await env.waitFor(() => env.doc.getElementById("quickServiceDialog").open, 1500);
  env.doc.getElementById("qsMainUrl").value = "https://api.example.com/v1"; env.emit(env.doc.getElementById("qsMainUrl"), "input");
  env.doc.getElementById("qsName").value = "onb-svc"; env.emit(env.doc.getElementById("qsName"), "input");
  env.doc.getElementById("qsPort").value = "19503"; env.emit(env.doc.getElementById("qsPort"), "input");
  env.emit(env.doc.getElementById("quickServiceForm"), "submit");
  await env.waitFor(() => !env.doc.getElementById("quickServiceDialog").open && !env.doc.getElementById("qsOnboarding").hidden, 2000);
  await env.settle(16);
  const toast = env.doc.getElementById("copyToast");
  const copyB = Array.from(env.doc.getElementById("qsOnboarding").querySelectorAll("button")).find(b => b.textContent === "复制客户端地址");
  assert.ok(copyB, "onboarding copy button present");
  click(env, copyB);
  await env.settle(4);
  assert.equal(copyB.textContent, "已复制客户端地址", "onboarding button shows inline short feedback");
  await env.settle(10);
  assert.equal(toast.hidden, true, "onboarding copy never pops a duplicate floating toast");
  assert.equal(env.doc.getElementById("notice").hidden, true, "onboarding copy success never pops top banner");
});

function settingsFixtureWithBackoff(backoff, rev) {
  const settings = { retry: { mode: "connect", max_attempts: 3, backoff } };
  return {
    revision: rev, settings, active_settings: settings, restart_required: {}, pending_restart: [],
    fields: [{ path: "retry.mode", effect: "hot" }, { path: "retry.max_attempts", effect: "hot" }, { path: "retry.backoff", effect: "hot" }],
  };
}
async function openReloadFromSettings(env) {
  const doc = env.doc;
  click(env, doc.getElementById("settingsButton")); await env.settle(30);
  const navTo = async sec => { click(env, Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === sec)); await env.settle(15); };
  await navTo("config");
  click(env, doc.getElementById("settingsReloadDisk")); await env.settle(10);
  assert.equal(doc.getElementById("reloadDialog").open, true);
  click(env, doc.getElementById("reloadDialogAccept"));
  await env.waitFor(() => !doc.getElementById("reloadDialog").open && !doc.getElementById("copyToast").hidden && doc.getElementById("copyToast").textContent.includes("已重新加载 config.yaml"), 2000);
  await env.settle(20);
  return navTo;
}

await test("重读→编辑→提交：重载成功后无设置草稿时刷新设置值与基线版本、保留当前分区，后续保存不412", async () => {
  const g = freshGroup("reload-cfg", [freshUpstream("up1", 10, "reload-cfg")]);
  const env = await bootPanel({ indexFile: INDEX, status: statusOf([g], { revision: '"cfg1"' }), stats: statsOf([]) });
  let rev = '"cfg1"', backoff = "100ms";
  const puts = [];
  interceptFetch(env, async (p, init, base, url) => {
    const method = String(init.method || "GET").toUpperCase();
    if (p === "/settings" && method === "GET") return resp(settingsFixtureWithBackoff(backoff, rev));
    if (p === "/reload" && method === "POST") { backoff = "200ms"; rev = '"cfg2"'; return resp({ ok: true }); }
    if (p === "/settings" && method === "PUT") {
      const ifMatch = init.headers?.["If-Match"] || init.headers?.["if-match"];
      const body = JSON.parse(init.body || "{}");
      puts.push({ ifMatch, body });
      if (ifMatch !== rev) return resp({ error: "revision mismatch" }, 412);
      if (body.retry?.backoff !== undefined) backoff = body.retry.backoff;
      rev = '"cfg3"';
      return resp({ ok: true, revision: '"cfg3"', pending_restart: [] });
    }
    return undefined;
  });
  await openReloadFromSettings(env);
  const doc = env.doc, $ = id => doc.getElementById(id);
  assert.equal($("reloadDialogError").hidden, true, "reload itself had no error");
  assert.equal(doc.querySelector(".settings-nav-item.selected")?.dataset.section, "config", "current settings section preserved after reload refresh");

  // Move to connect section: refreshed baseline value (200ms, not pre-reload 100ms) must be shown
  click(env, Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "connect"));
  await env.settle(20);
  assert.equal($("setting-retry-backoff").value, "200ms", "settings value refreshed from post-reload GET /settings");

  // Edit and submit -> If-Match must be the NEW post-reload revision (cfg2), not stale cfg1
  const input = $("setting-retry-backoff");
  input.value = "300ms"; env.emit(input, "input", {}); await env.settle(5);
  click(env, $("settingsSave")); await env.settle(50);
  assert.equal(puts.length, 1, "one settings PUT sent");
  assert.equal(puts[0].ifMatch, '"cfg2"', "PUT uses refreshed post-reload baseline ticket");
  assert.deepEqual(puts[0].body, { retry: { backoff: "300ms" } });
  assert.equal($("conflictDialog").open, false, "no 412 conflict after reload refresh");
  assert.equal($("settingsError").hidden, true, "no save error shown");
});

await test("重读后异步刷新防串稿与失败降级：不覆盖新草稿、不借新票盲写、不把刷新失败伪装成重载失败", async () => {
  // A. Delayed GET /settings response arrives AFTER user typed a new draft -> must not overwrite draft nor rebind its ticket
  const g = freshGroup("reload-race", [freshUpstream("up1", 10, "reload-race")]);
  const env = await bootPanel({ indexFile: INDEX, status: statusOf([g], { revision: '"r1"' }), stats: statsOf([]) });
  let rev = '"r1"', backoff = "100ms", holdNextSettingsGet = false, releaseGet = null, putAttempt = null;
  interceptFetch(env, async (p, init) => {
    const method = String(init.method || "GET").toUpperCase();
    if (p === "/settings" && method === "GET") {
      if (holdNextSettingsGet) {
        holdNextSettingsGet = false;
        const snapshot = settingsFixtureWithBackoff(backoff, rev); // served snapshot taken now (before later edits)
        await new Promise(resolve => { releaseGet = () => { releaseGet = null; resolve(); }; });
        return resp(snapshot);
      }
      return resp(settingsFixtureWithBackoff(backoff, rev));
    }
    if (p === "/reload" && method === "POST") { backoff = "200ms"; rev = '"r2"'; return resp({ ok: true }); }
    if (p === "/settings" && method === "PUT") {
      putAttempt = { ifMatch: init.headers?.["If-Match"] || init.headers?.["if-match"], body: JSON.parse(init.body || "{}") };
      return resp({ error: "revision mismatch" }, 412);
    }
    return undefined;
  });
  // Arm the hold just before reload accept's follow-up GET /settings (holds the FIRST GET after reload POST)
  const $ = id => env.doc.getElementById(id);
  click(env, $("settingsButton")); await env.settle(30);
  click(env, Array.from(env.doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "config")); await env.settle(15);
  click(env, $("settingsReloadDisk")); await env.settle(10);
  holdNextSettingsGet = true;
  click(env, $("reloadDialogAccept"));
  await env.waitFor(() => typeof releaseGet === "function" && !env.doc.getElementById("reloadDialog").open, 2000);

  // While refresh GET is in flight (dialog already closed), user switches to connect and types a new draft
  click(env, Array.from(env.doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "connect")); await env.settle(15);
  const inp = $("setting-retry-backoff");
  inp.value = "333ms"; env.emit(inp, "input", {}); await env.settle(10);
  releaseGet(); releaseGet = null;
  await env.settle(30);
  assert.equal($("setting-retry-backoff").value, "333ms", "late refresh response never overwrites user draft typed in flight");

  // Draft stays on its original pre-reload ticket (not borrowed r2 ticket); backend 412s safely and draft survives
  click(env, $("settingsSave")); await env.settle(50);
  assert.ok(putAttempt, "save attempted");
  assert.equal(putAttempt.ifMatch, '"r1"', "no borrowed fresh ticket grafted onto in-flight draft");
  assert.equal($("conflictDialog").open, true, "stale draft ticket fails closed via 412 conflict dialog");
  assert.equal($("setting-retry-backoff").value, "333ms", "draft preserved after 412");

  // B. Follow-up settings GET fails after successful reload -> reload NOT marked failed; later save keeps old ticket and 412s (no blind write)
  const gB = freshGroup("reload-fail", [freshUpstream("up1", 10, "reload-fail")]);
  const envB = await bootPanel({ indexFile: INDEX, status: statusOf([gB], { revision: '"b1"' }), stats: statsOf([]) });
  let revB = '"b1"', failPostReloadSettingsGet = false, putsB = [];
  interceptFetch(envB, async (p, init) => {
    const method = String(init.method || "GET").toUpperCase();
    if (p === "/settings" && method === "GET") {
      if (failPostReloadSettingsGet) return resp({ error: "settings read temporarily unavailable" }, 500);
      return resp(settingsFixtureWithBackoff("100ms", revB));
    }
    if (p === "/reload" && method === "POST") { revB = '"b2"'; failPostReloadSettingsGet = true; return resp({ ok: true }); }
    if (p === "/settings" && method === "PUT") {
      const ifMatch = init.headers?.["If-Match"] || init.headers?.["if-match"];
      putsB.push({ ifMatch, body: JSON.parse(init.body || "{}") });
      if (ifMatch !== revB) return resp({ error: "revision mismatch" }, 412);
      return resp({ ok: true, revision: '"b3"' });
    }
    return undefined;
  });
  await openReloadFromSettings(envB);
  const docB = envB.doc, $b = id => docB.getElementById(id);
  assert.equal($b("reloadResult").textContent, "", "clean reload leaves topbar reloadResult empty (no duplicate status)");
  assert.equal($b("reloadResult").classList.contains("bad"), false, "reloadResult not styled as failure");
  assert.equal($b("reloadDialogError").hidden, true, "no reload error box for settings refresh failure");
  assert.equal($b("copyToast").hidden, false, "clean reload feedback lives in floating toast");
  assert.equal($b("copyToast").textContent, "已重新加载 config.yaml");
  assert.ok(!$b("notice").textContent.includes("已重新加载 config.yaml"), "clean reload not duplicated into notice");
  assert.ok($b("settingsResult").textContent.includes("设置值暂未自动刷新"), "settings refresh failure surfaced in settings result area only");

  click(envB, Array.from(docB.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "connect")); await envB.settle(15);
  const inB = $b("setting-retry-backoff");
  inB.value = "400ms"; envB.emit(inB, "input", {}); await envB.settle(5);
  click(envB, $b("settingsSave")); await envB.settle(50);
  assert.equal(putsB.length, 1);
  assert.equal(putsB[0].ifMatch, '"b1"', "save after failed refresh carries paired old ticket, not borrowed post-reload ticket");
  assert.equal($b("conflictDialog").open, true, "stale baseline fails closed via 412 instead of blind write");
  assert.equal($b("setting-retry-backoff").value, "400ms", "user draft preserved after failed refresh + 412");
});

await test("重读失败再干净成功：清掉旧重读错误且不写永久状态，仅用 2s toast 且保留真故障通知", async () => {
  const g = freshGroup("reload-retry", [freshUpstream("u1", 10, "reload-retry")]);
  const env = await bootPanel({
    indexFile: INDEX, status: statusOf([g], { revision: '"r1"' }), stats: statsOf([statsGroup("reload-retry", [])]),
  });
  let reloadFail = true, status503 = false;
  interceptFetch(env, (p) => {
    if (p === "/reload") return reloadFail ? resp({ error: "reload boom" }, 500) : resp({ ok: true });
    if (p === "/status" && status503) return resp({ error: "kernel unavailable" }, 503);
    return undefined;
  });
  const doc = env.doc, res = doc.getElementById("reloadResult"), rerr = doc.getElementById("reloadDialogError"), toast = doc.getElementById("copyToast"), noticeEl = doc.getElementById("notice");

  click(env, doc.getElementById("reloadDialogAccept")); await env.settle(20);
  assert.ok(res.textContent.includes("reload boom") && res.classList.contains("bad"), "failure shown in reloadResult: " + res.textContent);
  assert.equal(rerr.hidden, false, "failure error box shown");

  // Install fake timers only now (after boot & first failure settled).
  const timers = new Map(); let tid = 0;
  env.sandbox.setTimeout = (fn, ms) => { const id = ++tid; timers.set(id, { fn, ms }); return id; };
  env.sandbox.clearTimeout = id => { timers.delete(id); };

  reloadFail = false; status503 = true; // genuine status fault happens during post-reload poll
  click(env, doc.getElementById("reloadDialogAccept"));
  await env.waitFor(() => !doc.getElementById("reloadDialog").open && !toast.hidden, 2000);
  await env.settle(12);
  assert.equal(res.textContent, "", "old reload failure text cleared and no permanent success text written");
  assert.equal(res.classList.contains("bad"), false, "stale bad class cleared");
  assert.equal(rerr.hidden, true, "old dialog error box hidden");
  assert.equal(toast.textContent, "已重新加载 config.yaml", "clean reload feedback is floating toast only");
  assert.ok(noticeEl.textContent.includes("HTTP 503"), "genuine status fault kept in #notice: " + noticeEl.textContent);

  // Expire toast via its own 2s timer: toast disappears, genuine fault untouched.
  const t = Array.from(timers.values()).find(x => x.ms === 2000);
  assert.ok(t, "2s toast timer scheduled");
  t.fn(); await env.settle(4);
  assert.equal(toast.hidden, true, "toast auto-disappears after ~2s without permanent residue");
  assert.ok(noticeEl.textContent.includes("HTTP 503"), "toast timer did not clear genuine fault notice");
  assert.equal(res.textContent, "");
});

console.log(`\n通过 ${passed} / ${passed + failed}`);
if (failed > 0) process.exit(1);
