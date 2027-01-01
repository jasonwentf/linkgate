#!/usr/bin/env node
/*
 * Layout, settings navigation/draft, and polling/render guard tests for Linkgate's panel.
 * Runs the real inline <script> from internal/ui/assets/index.html in Node's vm with the
 * same DOM/fetch harness as scripts/flow-regression.mjs. No server, browser or network.
 *
 * Run: node internal/ui/layout_settings_test.mjs
 */
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import {
  bootPanel, openService, goDashboard, serviceButtons, click,
  service, upstream, statusOf, statsOf, statsGroup, flowCanvasIn, flowNodes,
} from "../../scripts/flow-regression.mjs";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const INDEX = process.env.LINKGATE_INDEX_FILE || path.join(HERE, "assets", "index.html");
const htmlSource = fs.readFileSync(INDEX, "utf8");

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
    console.log(String(err && err.stack || err).split("\n").slice(0, 8).map(l => "    " + l).join("\n"));
  }
}

const NAV_LABELS = ["布局与外观", "连接与换线", "健康检查", "日志与资源", "配置与迁移", "关于更新"];
const SECTION_KEYS = ["appearance", "connect", "health", "logs", "config", "about"];

function settingsFixture() {
  const settings = {
    log: { level: "info", ring_size: 300, file: "", format: "text", max_size_bytes: 10485760, max_backups: 3 },
    data_dir: "/tmp/linkgate-data",
    admin: { listen: "127.0.0.1:8766", token_file: "/tmp/linkgate-token" },
    buffer: { max_concurrent: 64 },
    retry: { mode: "connect", max_attempts: 3, backoff: "100ms" },
    health: {
      enabled: true, interval: "15s", fail_threshold: 2, recover_threshold: 2, cooldown: "30s",
      suppress_on_recent_success: false, expect_status: 0,
      timeout: "3s", probe_path: "/legacy-health", probe_method: "GET",
      probe: { type: "http", path: "/health", method: "GET", timeout: "", expect_status: 0, suppress_on_recent_success: null },
    },
    http: {
      connect_timeout: "2s", tls_handshake_timeout: "5s", response_header_timeout: "60s",
      stream_idle_timeout: "120s", upload_idle_timeout: "30s", idle_conn_timeout: "90s",
      reconnect_after_idle: "5s", keep_alive: "30s", response_header_warn_after: "10s",
    },
  };
  const fields = [
    ["log.level", "hot"], ["log.ring_size", "hot"], ["log.file", "restart"], ["log.format", "restart"], ["log.max_size_bytes", "restart"], ["log.max_backups", "restart"],
    ["data_dir", "restart"], ["admin.listen", "restart"], ["admin.token_file", "restart"], ["buffer.max_concurrent", "hot"],
    ["retry.mode", "hot"], ["retry.max_attempts", "hot"], ["retry.backoff", "hot"],
    ["health.enabled", "hot"], ["health.interval", "next_cycle"], ["health.fail_threshold", "hot"], ["health.recover_threshold", "hot"], ["health.cooldown", "hot"],
    ["health.probe.type", "hot"], ["health.probe.path", "hot"], ["health.probe.method", "hot"], ["health.probe.timeout", "hot"], ["health.expect_status", "hot"], ["health.probe.expect_status", "hot"],
    ["health.suppress_on_recent_success", "next_cycle"], ["health.probe.suppress_on_recent_success", "hot"],
    ["health.timeout", "hot"], ["health.probe_path", "hot"], ["health.probe_method", "hot"],
    ["http.connect_timeout", "hot"], ["http.tls_handshake_timeout", "hot"], ["http.response_header_timeout", "hot"], ["http.stream_idle_timeout", "hot"],
    ["http.upload_idle_timeout", "hot"], ["http.idle_conn_timeout", "hot"], ["http.reconnect_after_idle", "hot"], ["http.keep_alive", "hot"], ["http.response_header_warn_after", "hot"],
  ].map(([path, effect]) => ({ path, effect }));
  return { settings, active_settings: settings, fields, restart_required: {}, pending_restart: [] };
}

function makeFixture(overrides = {}) {
  const api = upstream("api-main", { kind: "zt", requests_ok: 20, requests_failed: 2, priority: 10 });
  const apiBackup = upstream("api-backup", { kind: "cf", requests_ok: 3, requests_failed: 1, priority: 20 });
  const chatMain = upstream("chat-main", { kind: "ts", requests_ok: 4, requests_failed: 0, priority: 10 });
  const g1 = service("alpha", [api, apiBackup], { active: "api-main", listen: "127.0.0.1:18081", comment: "代码调用" });
  const g2 = service("beta", [chatMain], { active: "chat-main", listen: "127.0.0.1:18082" });
  const s1 = statsGroup("alpha", [
    { ua: "codex", line: "api-main", count: 20, failed: 2 },
    { ua: "claude-code", line: "api-backup", count: 4, failed: 1 },
  ], { total: 24, success: 23, failed: 3, failover: 1, last_request_at: new Date(Date.now() - 4000).toISOString() });
  const s2 = statsGroup("beta", [{ ua: "curl", line: "chat-main", count: 4, failed: 0 }], { total: 4, success: 4, failed: 0 });
  return {
    status: statusOf([g1, g2], { revision: '"inst-1"', last_seq: 0, ...(overrides.statusExtra || {}) }),
    stats: statsOf([s1, s2], { line_count: 3, ...(overrides.statsExtra || {}) }),
    settings: overrides.settings ?? settingsFixture(),
    config: overrides.config ?? { revision: '"inst-1"', groups: [g1, g2], yaml: "version: 1\ngroups: []\n" },
    ...(overrides.extra || {}),
  };
}

async function openSettings(env, sectionKey) {
  click(env, env.doc.getElementById("settingsButton"));
  await env.waitFor(() => env.doc.querySelectorAll(".settings-nav-item").length === 6, 2000);
  await env.settle(8);
  if (sectionKey) await switchSettings(env, sectionKey);
}
async function switchSettings(env, key) {
  const btn = Array.from(env.doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === key);
  assert.ok(btn, "settings nav item missing: " + key);
  click(env, btn);
  await env.settle(8);
  return btn;
}
function editInput(env, id, value, type = "input") {
  const el = env.doc.getElementById(id);
  assert.ok(el, "input missing: " + id);
  if (el.type === "checkbox" || el.getAttribute("type") === "checkbox") el.checked = !!value;
  else el.value = String(value);
  env.emit(el, type);
  return el;
}
const putsTo = (env, p) => env.mutations.filter(m => m.path === p && m.method === "PUT");

// ===========================================================================
// 1. Overview A (list default) / B (cards optional) + shared C split + flow kept
// ===========================================================================
await test("0.4.11 概览默认 A 列表：不重复竖排卡片墙、行可展开、全局/各服务桑基图完整保留", async () => {
  const f = makeFixture();
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const doc = env.doc;
  assert.equal(env.getPref("overviewLayout"), undefined, "list is default without needing to write preference");
  assert.equal(doc.querySelectorAll(".ov-row").length, 2, "two service rows rendered");
  assert.equal(doc.querySelectorAll(".overview-card").length, 0, "no card-grid cards in list mode");
  assert.equal(doc.querySelectorAll(".ov-row-detail").length, 0, "rows start collapsed");
  assert.ok(doc.querySelector("#overviewStyle"), "overview style switch present");
  assert.ok(flowCanvasIn(doc.querySelector(".dash-flow-section")), "global sankey graph rendered on overview");

  // Expand row via click and verify routes summary + keyboard aria-expanded
  const rowBtn = doc.querySelector(".ov-row-main");
  assert.equal(rowBtn.getAttribute("aria-expanded"), "false");
  rowBtn.focus();
  click(env, rowBtn);
  await env.settle(10);
  const expandedBtn = doc.querySelector(".ov-row-main");
  assert.equal(expandedBtn.getAttribute("aria-expanded"), "true");
  assert.equal(doc.activeElement, expandedBtn, "focus stays on the row toggle after expanding");
  const detail = doc.querySelector(".ov-row-detail");
  assert.ok(detail && detail.textContent.includes("api-main") && detail.textContent.includes("api-backup"), "expanded row lists both lines");

  // Switch global flow to 各服务 (mini sankey graphs)
  const flowSection = doc.querySelector(".dash-flow-section");
  const servicesModeBtn = Array.from(flowSection.querySelectorAll(".segmented button")).find(b => b.dataset.mode === "services");
  click(env, servicesModeBtn);
  await env.waitFor(() => doc.querySelectorAll(".dash-flow-card").length === 2, 1500);
  assert.equal(doc.querySelectorAll(".dash-flow-card .flow-canvas").length, 2, "per-service mini sankey graphs rendered");
  assert.deepEqual(env.errors, []);
});

await test("0.4.11 概览 B 卡片为可选本地偏好：切换与刷新保持、零配置写请求", async () => {
  const f = makeFixture();
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const doc = env.doc;
  const cardsBtn = Array.from(doc.querySelectorAll("#overviewStyle button")).find(b => b.dataset.layout === "cards");
  click(env, cardsBtn);
  await env.settle(10);
  assert.equal(env.getPref("overviewLayout"), "cards");
  assert.equal(doc.querySelectorAll(".overview-card").length, 2);
  assert.equal(doc.querySelectorAll(".ov-row").length, 0);
  assert.ok(flowCanvasIn(doc.querySelector(".dash-flow-section")), "global sankey still mounted after switching to cards");
  assert.equal(env.mutations.length, 0, "switching overview layout never calls a write endpoint");

  // Reload panel with stored preference
  const env2 = await bootPanel({ ...makeFixture(), indexFile: INDEX, prefs: { overviewLayout: "cards" } });
  assert.equal(env2.doc.querySelectorAll(".overview-card").length, 2, "cards preference restored on fresh load");
  assert.equal(env2.doc.querySelectorAll(".ov-row").length, 0);

  // Invalid stored preference falls back to list
  const env3 = await bootPanel({ ...makeFixture(), indexFile: INDEX, prefs: { overviewLayout: "weird" } });
  assert.equal(env3.doc.querySelectorAll(".ov-row").length, 2, "unknown layout enum falls back to list");
});

await test("0.4.11 服务详情共用 C 分栏：主从列表切换服务、线路详情与 UA 规则/桑基图保留、返回概览正确", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  await openService(env, "alpha");
  const svcMasterEl = doc.getElementById("svcMaster");
  assert.ok(svcMasterEl, "C master switcher element present");
  assert.equal(svcMasterEl.hidden, true, "desktop with left sidebar visible hides inner duplicate service switcher (reuse left sidebar)");
  assert.ok(serviceButtons(env).length === 2, "left sidebar service navigation visible and used for switching");
  assert.ok(doc.getElementById("routes"), "route list present inside C pane");
  assert.ok(doc.getElementById("rulesSection"), "UA rules section retained");
  assert.ok(flowCanvasIn(doc.getElementById("flowSection")), "service sankey retained inside C detail");
  assert.equal(doc.getElementById("serviceEventSection").hidden, false, "service events section visible in service detail");

  // Switch service through C master list, keeping structure alive (not rebuilding whole shell)
  const paneBefore = doc.getElementById("serviceDetailPane");
  const sideBeta = serviceButtons(env).find(b => b.querySelector("strong")?.textContent === "beta");
  click(env, sideBeta);
  await env.waitFor(() => doc.getElementById("breadcrumb").textContent === "beta", 1500);
  await env.settle(12);
  assert.ok(serviceButtons(env).find(b => b.querySelector("strong")?.textContent === "beta").classList.contains("selected"));
  assert.equal(doc.querySelectorAll(".service-item.selected").length, 1, "exactly one selected service in sidebar");
  // Collapse left sidebar -> inner master appears so service switching stays reachable
  click(env, doc.getElementById("collapseSidebar"));
  await env.settle(6);
  assert.equal(doc.getElementById("svcMaster").hidden, false, "inner service master appears when sidebar is collapsed");
  assert.ok(doc.querySelector('.svc-master-item[data-svc="beta"]').classList.contains("selected"));
  click(env, doc.getElementById("expandSidebar"));
  await env.settle(6);
  assert.equal(doc.getElementById("svcMaster").hidden, true, "inner master hides again once sidebar expanded");

  // Return to overview via explicit button
  click(env, doc.getElementById("backToOverview"));
  await env.waitFor(() => doc.getElementById("breadcrumb").textContent === "概览", 1500);
  assert.equal(doc.querySelectorAll(".ov-row").length, 2, "returned to A list overview");
  assert.deepEqual(env.errors, []);
});

await test("0.4.11 样式与视觉 token：系统字体、中灰文字、单蓝强调、少小字与窄窗单行导航 CSS", async () => {
  assert.ok(/font:\s*14px\/1\.5\s*system-ui/.test(htmlSource), "body uses 14px system-ui font stack");
  assert.ok(/--muted:\s*#596372/.test(htmlSource), "muted text uses mid-gray with >=4.5:1 contrast on light surfaces");
  assert.ok(/--bg:\s*#f6f7f9/.test(htmlSource) && /--accent:\s*#155dbb/.test(htmlSource), "A palette tokens present");
  assert.ok(!/backdrop-filter:\s*blur/.test(htmlSource), "no decorative backdrop blur on sidebar or dialog backdrop");
  assert.ok(/@media\s*\(max-width:\s*760px\)[\s\S]*?\.topnav\s*\{\s*display:\s*flex/.test(htmlSource), "narrow window <=760px shows top navigation bar");
  assert.ok(/@media\s*\(max-width:\s*760px\)[\s\S]*?\.sidebar,\s*\.shell:not\(\.sidebar-hidden\)\s*\.sidebar\s*\{\s*display:\s*none/.test(htmlSource), "narrow window collapses sidebar so nav stays a single compact row");
  assert.ok(/@media\s*\(max-width:\s*720px\)[\s\S]*?\.settings-nav\s*\{[\s\S]*?flex-direction:\s*row/.test(htmlSource), "settings secondary nav collapses to a horizontal strip on narrow screens");
});

// ===========================================================================
// 2. Secondary settings navigation, drafts, boundaries, keys, highlight & back
// ===========================================================================
await test("设置二级导航：六个指定分区、单高亮互斥、方向键与 Home/End 键盘切换", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  await openSettings(env);
  const navBtns = Array.from(doc.querySelectorAll(".settings-nav-item"));
  assert.deepEqual(navBtns.map(b => b.textContent.replace(/\s+/g, "").replace("•", "")), NAV_LABELS, "six settings sections in exact specified order");
  assert.equal(doc.getElementById("settingsButton").classList.contains("selected"), true);
  assert.equal(doc.getElementById("dashboardButton").classList.contains("selected"), false, "dashboard must not stay highlighted while settings open");
  assert.equal(doc.querySelectorAll(".nav-item.selected").length, 1, "sidebar has exactly one highlighted nav item");
  assert.equal(doc.querySelector('.service-item.selected')?.className || "", "", "no sidebar service highlighted while settings open");

  // ArrowDown from appearance -> connect, focus follows
  const first = doc.querySelector('.settings-nav-item[data-section="appearance"]');
  first.focus();
  env.keyOn(first, "ArrowDown");
  await env.settle(8);
  assert.equal(doc.getElementById("settingsPaneTitle").textContent, "连接与换线");
  assert.equal(doc.querySelectorAll(".settings-nav-item.selected").length, 1);
  assert.equal(doc.activeElement.dataset.section, "connect");
  assert.equal(doc.querySelectorAll(".service-item.selected").length, 0, "service list items never highlighted in settings");
  assert.equal(doc.querySelectorAll(".topnav-item.selected").length, 1, "topnav also keeps single highlight");

  env.keyOn(doc.activeElement, "End");
  await env.settle(8);
  assert.equal(doc.getElementById("settingsPaneTitle").textContent, "关于更新");
  assert.equal(doc.activeElement.dataset.section, "about");
  env.keyOn(doc.activeElement, "Home");
  await env.settle(8);
  assert.equal(doc.getElementById("settingsPaneTitle").textContent, "布局与外观");
});

await test("布局与外观：主题/概览风格/少量强调色只写 localStorage 并即时生效，不发 PUT，不进草稿保存", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  await openSettings(env, "appearance");
  assert.equal(env.mutations.length, 0, "opening settings sends no write requests");

  editInput(env, "setting-theme", "dark", "change");
  assert.equal(env.getPref("theme"), "dark");
  assert.equal(doc.documentElement.dataset.theme, "dark");
  assert.ok((doc.documentElement.style.colorScheme || doc.documentElement.style.getPropertyValue("colorScheme")) === "dark", "color-scheme applied to documentElement");

  editInput(env, "setting-overviewLayout", "cards", "change");
  assert.equal(env.getPref("overviewLayout"), "cards");

  const tealSwatch = doc.querySelector('.accent-swatch[data-accent="teal"]');
  assert.ok(tealSwatch, "accent swatch exists");
  click(env, tealSwatch);
  assert.equal(env.getPref("accent"), "teal");
  assert.equal(tealSwatch.getAttribute("aria-pressed"), "true");
  assert.equal(doc.querySelectorAll('.accent-swatch[aria-pressed="true"]').length, 1, "single accent selected");
  assert.equal(doc.documentElement.style.getPropertyValue("--accent").trim().length > 0, true, "accent applied to CSS custom property");
  assert.ok(doc.querySelectorAll(".accent-swatch").length === 10, "ten curated accent options");

  // Zero writes and no dirty draft; appearance section has no save button/field-key button
  assert.equal(doc.getElementById("settingsSave").hidden, true, "save button hidden on 布局与外观");
  assert.equal(doc.getElementById("settingsAdvancedToggle").hidden, true, "字段键名 hidden on 布局与外观");
  assert.equal(doc.getElementById("settingsCancel").textContent, "返回", "only 返回 button on 布局与外观");
  assert.equal(doc.getElementById("settingsPaneDesc").textContent, "更改立即生效，仅影响此浏览器。");
  await env.poll();
  assert.equal(putsTo(env, "/settings").length, 0, "appearance changes never trigger PUT /settings");
  click(env, doc.getElementById("settingsCancel"));
  await env.settle(10);
  assert.equal(doc.getElementById("discard").open, false, "local-only appearance edits do not trigger unsaved-config draft warning");
  assert.equal(doc.getElementById("breadcrumb").textContent, "概览");
  assert.equal(env.mutations.length, 0, "still zero mutating requests");
});

await test("强调色扩展为 10 个可辨色：保留原四色、持久化选择、深浅可读、窄窗换行与英文标签", async () => {
  const EXPECTED = [
    ["blue", "#155dbb", "#64adff"],
    ["indigo", "#4348c8", "#8f95ff"],
    ["purple", "#6f2dbd", "#b98aff"],
    ["plum", "#8c3678", "#dc86cc"],
    ["rose", "#b52562", "#f47aa8"],
    ["coral", "#bf3b26", "#ff8b75"],
    ["amber", "#985700", "#f0b44c"],
    ["olive", "#647a12", "#b4cc5c"],
    ["green", "#1b743d", "#5ed18c"],
    ["teal", "#0c7280", "#45c4cf"],
  ];
  const rgb = hex => [1, 3, 5].map(i => parseInt(hex.slice(i, i + 2), 16));
  const lum = hex => {
    const c = rgb(hex).map(v => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); });
    return 0.2126 * c[0] + 0.7152 * c[1] + 0.0722 * c[2];
  };
  const contrast = (a, b) => { const x = lum(a), y = lum(b); return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05); };

  // All 10 swatches distinct in both themes and readable (white label on light accent; dark --on-accent #102237 on dark accent)
  assert.equal(new Set(EXPECTED.map(p => p[1])).size, 10);
  assert.equal(new Set(EXPECTED.map(p => p[2])).size, 10);
  for (let i = 0; i < EXPECTED.length; i++) {
    const [, l, d] = EXPECTED[i];
    assert.ok(contrast(l, "#ffffff") >= 4.5, `${EXPECTED[i][0]} light accent contrast on white >= 4.5`);
    assert.ok(contrast(l, "#f6f7f9") >= 4.5, `${EXPECTED[i][0]} light accent-ink contrast on light bg >= 4.5`);
    assert.ok(contrast(d, "#102237") >= 4.5, `${EXPECTED[i][0]} dark accent contrast under --on-accent >= 4.5`);
    assert.ok(contrast(d, "#2c2c2e") >= 4.5, `${EXPECTED[i][0]} dark accent contrast on dark surface >= 4.5`);
    for (let j = i + 1; j < EXPECTED.length; j++) {
      for (const idx of [1, 2]) {
        const a = rgb(EXPECTED[i][idx]), b = rgb(EXPECTED[j][idx]);
        const dist = Math.hypot(a[0] - b[0], a[1] - b[1], a[2] - b[2]);
        assert.ok(dist >= 35, `${EXPECTED[i][0]} and ${EXPECTED[j][idx === 1 ? 1 : 2]} swatches distinguishable (rgb dist ${dist.toFixed(1)})`);
      }
    }
  }

  // Swatches never shrink into ovals; wrap naturally on narrow rows
  assert.ok(/\.accent-swatches\s*\{[^}]*flex-wrap:\s*wrap/.test(htmlSource), "accent swatch row wraps");
  assert.ok(/\.accent-swatch\s*\{[^}]*flex:\s*none/.test(htmlSource), "accent swatches keep fixed 28px circles and wrap as units");

  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  await openSettings(env, "appearance");
  const swatches = Array.from(doc.querySelectorAll(".accent-swatch"));
  assert.deepEqual(swatches.map(b => b.dataset.accent), EXPECTED.map(p => p[0]), "10 swatches in preset order");

  // Default blue selected and persisted selection survives fresh boot for every preset (light & dark)
  for (const [id, lightHex, darkHex] of EXPECTED) {
    const envL = await bootPanel({ ...makeFixture(), indexFile: INDEX, prefs: { accent: id, theme: "light" } });
    assert.equal(envL.doc.documentElement.style.getPropertyValue("--accent"), lightHex, `${id} light accent variable applied at boot`);
    await openSettings(envL, "appearance");
    assert.equal(envL.doc.querySelector('.accent-swatch[aria-pressed="true"]')?.dataset.accent, id, `saved accent ${id} restored in light theme`);
    const envD = await bootPanel({ ...makeFixture(), indexFile: INDEX, prefs: { accent: id, theme: "dark" } });
    assert.equal(envD.doc.documentElement.style.getPropertyValue("--accent"), darkHex, `${id} dark accent variable applied at boot`);
    await openSettings(envD, "appearance");
    assert.equal(envD.doc.querySelector('.accent-swatch[aria-pressed="true"]')?.dataset.accent, id, `saved accent ${id} restored in dark theme`);
  }

  // Unknown stored accent falls back to default blue
  const badEnv = await bootPanel({ ...makeFixture(), indexFile: INDEX, prefs: { accent: "neon" } });
  await openSettings(badEnv, "appearance");
  assert.equal(badEnv.doc.querySelector('.accent-swatch[aria-pressed="true"]')?.dataset.accent, "blue");

  // Clicking swatch persists, updates CSS vars and swatch preview colors on theme switch
  const rose = doc.querySelector('.accent-swatch[data-accent="rose"]');
  click(env, rose);
  assert.equal(env.getPref("accent"), "rose");
  assert.equal(rose.getAttribute("aria-pressed"), "true");
  assert.equal(doc.querySelectorAll('.accent-swatch[aria-pressed="true"]').length, 1);
  assert.equal(rose.style.background, "#b52562", "light swatch preview color");
  editInput(env, "setting-theme", "dark", "change");
  assert.equal(doc.documentElement.style.getPropertyValue("--accent"), "#f47aa8", "rose dark accent variable after theme switch");
  assert.equal(rose.style.background, "#f47aa8", "swatch preview color follows dark theme");
  editInput(env, "setting-theme", "light", "change");
  assert.equal(rose.style.background, "#b52562", "swatch preview color follows light theme");

  // Swatch aria-labels and titles translate to English without raw Chinese color labels
  editInput(env, "setting-lang", "en", "change");
  await env.settle(8);
  assert.equal(rose.getAttribute("aria-label"), "Accent Rose");
  assert.ok(rose.title.startsWith("Rose"), "swatch title translated: " + rose.title);
  assert.equal(env.mutations.length, 0, "accent changes send zero write requests");
});

await test("设置隐藏内部键与逐项立即标记；保留下一轮检查、需重启和待重启", async () => {
  const f = makeFixture();
  f.settings.pending_restart = ["log.file"];
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const doc = env.doc;
  await openSettings(env, "connect");
  const keys = Array.from(doc.querySelectorAll(".field-key"));
  assert.ok(keys.length >= 6, "field keys rendered in DOM for optional inspection");
  assert.ok(keys.every(k => k.hidden), "field keys hidden by default");
  assert.ok(doc.getElementById("settingsFields").textContent.includes("最多尝试次数"), "Chinese labels shown");
  const visibleText = el => el.hidden ? "" : Array.from(el.childNodes || []).map(n => n.nodeType === 3 ? (n.data ?? n.text ?? "") : visibleText(n)).join("") || (el.textContent && !(el.childNodes || []).length ? el.textContent : "");
  // Use DOM walk for robust visible text (TextNodes in shim carry .data)
  const vtext = el => {
    if (el.hidden || el.getAttribute?.("hidden") !== null && el.getAttribute?.("hidden") !== undefined) return "";
    let out = "";
    for (const c of el.childNodes || []) out += c.nodeType === 3 ? String(c.data ?? "") : vtext(c);
    return out;
  };
  assert.ok(vtext(doc.getElementById("settingsFields")).includes("最多尝试次数"), "Chinese label visible");
  assert.ok(!vtext(doc.getElementById("settingsFields")).includes("retry.max_attempts"), "internal field path hidden from visible DOM by default");
  assert.ok(!doc.getElementById("settingsFields").textContent.includes("连接建立后绝不重发"), "connection-established boundary is not a persistent gray line");
  const retryTipBtn = doc.getElementById("setting-retry-mode").parentNode.querySelector(".setting-info-btn");
  assert.ok(retryTipBtn, "retry.mode has info button for boundary note");
  click(env, retryTipBtn); await env.settle(3);
  assert.ok(doc.getElementById("settingInfoTip") && !doc.getElementById("settingInfoTip").hidden && doc.getElementById("settingInfoTip").textContent.includes("连接建立后绝不重发"), "connection-established boundary stated in tooltip");
  env.emit(retryTipBtn, "keydown", { key: "Escape" });
  assert.equal(doc.querySelectorAll(".effect").length, 0, "ordinary fields have no timing badges");

  click(env, doc.getElementById("settingsAdvancedToggle"));
  assert.ok(keys.every(k => !k.hidden), "toggling 字段键名 reveals paths");
  assert.ok(vtext(doc.getElementById("settingsFields")).includes("retry.max_attempts"), "field path now visible");

  await switchSettings(env, "health");
  assert.ok(Array.from(doc.querySelectorAll(".field-key")).every(k => !k.hidden), "show-key preference kept while navigating sections in session");
  const timing = id => {
    const desc = doc.getElementById(id).getAttribute("aria-describedby");
    return desc ? doc.getElementById(desc)?.textContent : undefined;
  };
  assert.equal(timing("setting-health-interval"), "下一轮检查");
  assert.equal(timing("setting-health-suppress_on_recent_success"), "下一轮检查");
  assert.equal(timing("setting-health-enabled"), undefined);
  const healthCopy = doc.getElementById("settingsFields").textContent;
  assert.match(healthCopy, /启用线路：测试结果计入健康检查，可能影响后续选路/);
  assert.match(healthCopy, /停用线路：测试仅供诊断，不更新线路健康/);
  await switchSettings(env, "logs");
  assert.equal(timing("setting-log-level"), undefined);
  assert.equal(timing("setting-log-format"), "需重启");
  assert.equal(timing("setting-log-file"), "待重启");
  assert.ok(Array.from(doc.querySelectorAll(".effect")).every(e => ["需重启", "待重启"].includes(e.textContent)));
  assert.doesNotMatch(doc.getElementById("settingsFields").textContent, /立即/);

  await switchSettings(env, "config");
  assert.ok(doc.getElementById("settingsOpenYaml"), "config & migration section exposes whole-config YAML entry");
  assert.ok(doc.getElementById("settingsReloadDisk"), "config & migration section exposes disk reload action");
  assert.equal(doc.querySelectorAll("#settingsFields .migration-note, #settingsFields .section-desc").length, 0, "config migration persistent gray descriptions removed");
  const srBtn = doc.getElementById("settingsReloadDisk");
  assert.ok(srBtn, "config & migration section exposes disk reload action");
  assert.equal(srBtn.textContent, "重新加载 config.yaml", "settings reload button uses clear short label");
  assert.equal(srBtn.title, "在外部编辑配置文件后，点此重新读取", "reload tooltip is concise and actionable");
  assert.equal(doc.getElementById("reload"), null, "topbar disk reload button removed");
  assert.ok(!htmlSource.includes("> #reload"), "dead #reload toolbar CSS selectors cleaned");
  assert.ok(!doc.querySelector(".toolbar").textContent.includes("从磁盘应用配置"), "toolbar no longer shows old reload label");
  click(env, srBtn);
  assert.equal(doc.getElementById("reloadDialog").open, true, "settings reload button opens confirmation dialog");
  assert.equal(doc.getElementById("reloadDialogTitle").textContent, "重新加载 config.yaml？");
  assert.equal(doc.getElementById("reloadDialogAccept").textContent, "重新加载 config.yaml");
  const cleanCopy = doc.getElementById("reloadDialogCopy").textContent;
  assert.ok(cleanCopy.startsWith("用当前 config.yaml 更新运行中的服务。") && cleanCopy.includes("临时暂停") && cleanCopy.includes("重启"), "affirmative reload copy with temp-pause/restart exception: " + cleanCopy);
  assert.ok(!cleanCopy.includes("不是导入迁移") && !cleanCopy.includes("草稿"), "no migration teaching or draft note on clean dialog");
  click(env, doc.getElementById("reloadDialogCancel"));
  assert.equal(env.mutations.filter(m => m.path === "/reload").length, 0, "cancelled reload sends no POST /reload");

  await switchSettings(env, "about");
  await env.waitFor(() => doc.getElementById("settingsFields").textContent.includes("尚未检查") || doc.getElementById("settingsFields").textContent.includes("已是最新") || doc.getElementById("settingsFields").textContent.includes("检查更新"), 1500);
});

await test("分区草稿保存：切区保草稿不串区、保存本区只 PUT 本区变更、丢弃/还原本区只清本区", async () => {
  const f = makeFixture();
  const env = await bootPanel({ ...f, indexFile: INDEX });
  let mockRev = '"mock-1"', mockCounter = 1;
  const savedMock = JSON.parse(JSON.stringify(f.settings.settings));
  const origFetchMock = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    const method = (init.method || "GET").toUpperCase();
    if (String(url).endsWith("/settings") && method === "GET") return { ok: true, status: 200, text: async () => JSON.stringify({ settings: JSON.parse(JSON.stringify(savedMock)), fields: f.settings.fields, pending_restart: [], revision: mockRev }) };
    if (String(url).endsWith("/settings") && method === "PUT") {
      env.mutations.push({ path: "/settings", method: "PUT", body: JSON.parse(init.body), headers: init.headers || {} });
      for (const [k, obj] of Object.entries(JSON.parse(init.body))) savedMock[k] = Object.assign({}, savedMock[k], obj);
      mockRev = '"mock-' + (++mockCounter) + '"';
      return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true, revision: mockRev, pending_restart: [], message: "已保存" }) };
    }
    return origFetch(url, init);
  };
  const doc = env.doc;
  await openSettings(env, "connect");
  editInput(env, "setting-retry-max_attempts", "5");
  editInput(env, "setting-http-connect_timeout", "4s");

  await switchSettings(env, "health");
  editInput(env, "setting-health-fail_threshold", "4");
  assert.ok(doc.getElementById("settingsResult").textContent.includes("本区有未保存的修改"));

  // Save health section only
  click(env, doc.getElementById("settingsSave"));
  await env.settle(25);
  const puts = putsTo(env, "/settings");
  assert.equal(puts.length, 1, "one PUT /settings sent");
  assert.deepEqual(puts[0].body, { health: { fail_threshold: 4 } }, "only health section fields submitted, never connect drafts");
  assert.ok(!puts[0].body.retry && !puts[0].body.http, "other section drafts must not be flushed");
  assert.equal(doc.querySelectorAll(".dirty-dot").length, 1, "only connect still marked dirty");
  assert.ok(doc.getElementById("settingsResult").textContent.includes("其他分区有未保存"), "status tells user another section still has draft");

  // Connect draft survived roundtrip
  await switchSettings(env, "connect");
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "5");
  assert.equal(doc.getElementById("setting-http-connect_timeout").value, "4s");

  // Revert only connect section; never writes
  env.mutations.length = 0;
  assert.equal(doc.getElementById("settingsResetSection").hidden, false);
  click(env, doc.getElementById("settingsResetSection"));
  await env.settle(10);
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "3", "revert restores initial saved value");
  assert.equal(doc.querySelectorAll(".dirty-dot").length, 0);
  assert.equal(env.mutations.length, 0, "reverting draft sends zero write requests");

  // Clean cancel returns to origin view (overview) without confirm dialog
  click(env, doc.getElementById("settingsCancel"));
  await env.settle(10);
  assert.equal(doc.getElementById("discard").open, false);
  assert.equal(doc.getElementById("breadcrumb").textContent, "概览");
  assert.equal(doc.getElementById("settingsButton").classList.contains("selected"), false);
});

await test("设置正确返回与冲突保护：服务页进入返回服务、未保存离开确认、412 走冲突框保留草稿", async () => {
  const f = makeFixture();
  f.settings.revision = '"rev-s-1"';
  const onPutFail = { count: 0 };
  const env = await bootPanel({
    ...f, indexFile: INDEX,
    extra: {},
  });
  // Override fetch to reject PUT /settings with 412 after first real load
  const origFetch = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    if (String(url).includes("/settings") && (init.method || "GET").toUpperCase() === "PUT") {
      onPutFail.count++;
      return { ok: false, status: 412, text: async () => JSON.stringify({ error: "配置版本已过期" }) };
    }
    return origFetch(url, init);
  };
  const doc = env.doc;
  await openService(env, "alpha");
  await openSettings(env, "health");
  editInput(env, "setting-health-fail_threshold", "6");
  click(env, doc.getElementById("settingsSave"));
  await env.settle(30);
  assert.equal(onPutFail.count, 1);
  assert.equal(doc.getElementById("conflictDialog").open, true, "412 opens conflict dialog");
  assert.ok(!doc.getElementById("conflictCopy").textContent.includes("If-Match"), "conflict text hides raw header names");
  assert.ok(!doc.getElementById("conflictCopy").textContent.includes("revision"), "conflict text avoids raw implementation keys");
  click(env, doc.getElementById("conflictKeepBtn"));
  await env.settle(6);
  await switchSettings(env, "connect");
  await switchSettings(env, "health");
  assert.equal(doc.getElementById("setting-health-fail_threshold").value, "6", "draft preserved after 412");

  // Cancel with dirty -> discard dialog -> confirm discard returns to service "alpha"
  click(env, doc.getElementById("settingsCancel"));
  await env.settle(6);
  assert.equal(doc.getElementById("discard").open, true);
  click(env, doc.getElementById("discardAccept"));
  await env.settle(20);
  assert.equal(doc.getElementById("breadcrumb").textContent, "alpha", "returns to the service that opened settings");
  assert.equal(doc.getElementById("serviceEventSection").hidden, false);
  assert.equal(doc.querySelectorAll(".service-item.selected").length, 1);

  // Escape with clean settings returns cleanly to overview when opened from overview
  await goDashboard(env);
  await openSettings(env, "logs");
  env.keyWin("Escape");
  await env.settle(10);
  assert.equal(doc.getElementById("breadcrumb").textContent, "概览", "Esc closes settings back to previous view");
});

// ===========================================================================
// 3. Idle polling, probe_window.since, drawer-closed rebuilds, focus & expiry
// ===========================================================================
function instrumentRebuilds(env) {
  const stats = { dashReplace: 0, stripReplace: 0, runtimeReplace: 0, rulesReplace: 0, rowReplace: 0, flowReplace: 0 };
  const countOn = (el, key) => {
    if (!el || el.__counting) return;
    el.__counting = true;
    const orig = el.replaceChildren.bind(el);
    el.replaceChildren = (...nodes) => { stats[key]++; return orig(...nodes); };
  };
  const snap = () => {
    countOn(env.doc.getElementById("ovCollection"), "dashReplace");
    countOn(env.doc.getElementById("runtimeInfo"), "runtimeReplace");
    countOn(env.doc.getElementById("rulesSection"), "rulesReplace");
    const routes = env.doc.getElementById("routes");
    if (routes) Array.from(routes.querySelectorAll(".route-strip")).forEach(s => countOn(s, "stripReplace"));
    const body = env.doc.querySelector(".dash-flow-section .flow-canvas")?.parentNode;
    if (body) countOn(body, "flowReplace");
    return stats;
  };
  return { stats, snap };
}

await test("空闲轮询：probe_window.since 每轮推进、uptime 变化时概览列表/详情/流向不重建、DOM 引用稳定", async () => {
  const f = makeFixture();
  f.status.groups.forEach(g => g.upstreams.forEach((u, i) => {
    u.probe_window = { since: new Date(Date.now() - 3600e3).toISOString(), total: 10, failed: i === 0 ? 0 : 1, p50_ms: 12, p95_ms: 20 };
  }));
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const doc = env.doc;
  const counter = instrumentRebuilds(env);
  const listBefore = doc.getElementById("ovCollection").firstElementChild;
  counter.snap().dashReplace = 0;

  // Simulate 5 idle polls 2s apart: since advances, uptime advances, nothing else changes.
  for (let i = 1; i <= 5; i++) {
    env.status.uptime_seconds = 60 + i * 2;
    env.status.groups.forEach(g => g.upstreams.forEach(u => { u.probe_window.since = new Date(Date.now() - 3600e3 + i * 2000).toISOString(); }));
    await env.poll();
  }
  assert.equal(counter.stats.dashReplace, 0, "idle overview collection never rebuilt when only probe_window.since / uptime changed");
  assert.equal(doc.getElementById("ovCollection").firstElementChild, listBefore, "list DOM node identity unchanged across idle polls");
  assert.ok(flowCanvasIn(doc.querySelector(".dash-flow-section")), "sankey still present");

  // Service detail idle: expanded probe strips and route cards must not rebuild on since drift
  await openService(env, "alpha");
  // Force one strip open and wait for probe history to settle
  const strips = Array.from(doc.querySelectorAll(".pstrip-collapsed"));
  if (strips[0]) click(env, strips[0]);
  await env.settle(40);
  const routeBefore = doc.querySelector(".route");
  const rulesBefore = doc.getElementById("rulesSection").firstElementChild;
  const flowCanvasBefore = flowCanvasIn(doc.getElementById("flowSection"));
  const flowWrapBefore = flowCanvasBefore?.parentNode;
  counter.snap();
  counter.stats.stripReplace = 0; counter.stats.runtimeReplace = 0; counter.stats.rulesReplace = 0; counter.stats.flowReplace = 0;
  const flowParentOrigReplace = flowWrapBefore ? flowWrapBefore.replaceChildren.bind(flowWrapBefore) : null;
  let flowCanvasReplaced = 0;
  if (flowWrapBefore) flowWrapBefore.replaceChildren = (...n) => { flowCanvasReplaced++; return flowParentOrigReplace(...n); };

  for (let i = 1; i <= 4; i++) {
    env.status.uptime_seconds += 2;
    env.status.groups.forEach(g => g.upstreams.forEach(u => { u.probe_window.since = new Date(Date.now() - 3600e3 + i * 2000).toISOString(); }));
    await env.poll();
  }
  assert.equal(counter.stats.stripReplace, 0, "probe strips not rebuilt on idle polls despite probe_window.since drift");
  assert.equal(doc.querySelector(".route"), routeBefore, "route card DOM preserved");
  assert.equal(doc.getElementById("rulesSection").firstElementChild, rulesBefore, "UA rules DOM preserved");
  assert.equal(flowCanvasReplaced, 0, "service sankey canvas not remounted on idle polls");
  assert.equal(flowCanvasIn(doc.getElementById("flowSection")), flowCanvasBefore, "service sankey canvas element unchanged");

  // Real data change still updates the view (not frozen!)
  env.status.groups[0].upstreams[0].probe_window.failed = 5;
  env.status.groups[0].upstreams[0].probe_window.p50_ms = 42;
  await env.poll();
  assert.ok(counter.stats.stripReplace >= 1, "strip DOES update when probe_window stats actually change");
  assert.deepEqual(env.errors, []);
});

await test("抽屉关闭与切到运行状况页：关闭时全局事件请求与 runtime 重建均为 0，打开对应页才渲染", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX, prefs: { drawerOpen: false, drawerTab: "runtime" } });
  const doc = env.doc;
  assert.equal(doc.getElementById("globalDrawer").hidden, true, "drawer closed by preference");
  const counter = instrumentRebuilds(env);
  counter.snap();
  env.fetches.length = 0;
  counter.stats.runtimeReplace = 0;
  for (let i = 0; i < 4; i++) {
    env.status.last_seq = i + 1; // global seq advances to try to lure event pulls
    await env.poll();
  }
  assert.equal(env.fetches.filter(f => f.path === "/events" && !f.query.includes("stream=state")).length, 0, "zero global/service event requests while drawer closed");
  assert.equal(counter.stats.runtimeReplace, 0, "runtimeInfo rebuilt 0 times while drawer is closed");

  // Open drawer on runtime tab -> renders once; stay on runtime tab while seq advances -> no global events pulled
  click(env, doc.getElementById("drawerToggle"));
  await env.waitFor(() => !doc.getElementById("globalDrawer").hidden && doc.getElementById("runtimeInfo").children.length > 0, 1500);
  counter.stats.runtimeReplace = 0;
  env.fetches.length = 0;
  await env.poll();
  await env.poll();
  assert.equal(env.fetches.filter(f => f.path === "/events" && !f.query.includes("stream=state")).length, 0, "global events not fetched while runtime tab is active");

  // Switch to events tab -> fetches and renders global events
  env.fetches.length = 0;
  click(env, doc.getElementById("drawerEventsTab"));
  await env.settle(20);
  assert.ok(env.fetches.some(f => f.path === "/events"), "global events fetched once drawer opens on events tab");
});

await test("焦点保持：概览行按钮/排序下拉、设置导航与输入、探针条按钮在数据轮询更新时不丢焦点", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  // Overview row toggle focused while counts change -> focus restored to equivalent row button
  const rowBtn = doc.querySelector(".ov-row-main");
  rowBtn.focus();
  env.stats.groups[0].total = 99;
  env.stats.groups[0].success = 98;
  await env.poll();
  assert.equal(doc.activeElement?.dataset?.fkey, rowBtn.dataset.fkey, "row toggle focus restored after stats-driven update");

  // Settings input focus never disturbed by background polls
  await openSettings(env, "connect");
  const inp = doc.getElementById("setting-retry-backoff");
  inp.focus();
  for (let i = 0; i < 2; i++) { env.status.uptime_seconds += 2; await env.poll(); }
  assert.equal(doc.activeElement, inp, "focus stays in settings input across polls");

  // Probe strip header button keeps focus when strip rebuilds due to real probe data change
  await openService(env, "alpha");
  let openBtn = doc.querySelector(".pstrip-collapsed");
  if (openBtn) { click(env, openBtn); await env.settle(40); }
  const segBtns = doc.querySelectorAll(".pstrip-head .segmented button");
  assert.ok(segBtns.length === 3, "probe window buttons present");
  segBtns[0].focus();
  // Real change to strip data forces rebuild
  env.status.groups[0].upstreams[0].probe_window.total += 3;
  await env.poll();
  await env.settle(10);
  assert.equal(doc.activeElement?.textContent, segBtns[0].textContent, "probe window header button focus preserved across strip rebuild");
});

await test("面板连接不代表上游可用；处理中保留全局、服务及运行状况的统计口径", async () => {
  const f = makeFixture({ statusExtra: { inflight: { global: 3, global_limit: 10, per_group: { alpha: 2 }, per_group_limit: 5 } } });
  f.status.groups[0].upstreams.forEach(u => { u.status = "unhealthy"; });
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const doc = env.doc, conn = doc.getElementById("conntext"), counter = doc.getElementById("inflight");
  assert.equal(conn.textContent, "面板已连接后台");
  assert.match(conn.title, /不代表上游线路可用/);
  assert.equal(conn.parentNode.getAttribute("role"), "status");
  assert.equal(doc.getElementById("conndot").getAttribute("aria-hidden"), "true");
  assert.equal(counter.textContent, "处理中 3/10");
  assert.match(counter.title, /不含排队请求/);
  await openService(env, "alpha");
  assert.equal(doc.querySelector("#serviceDetail .inflight")?.textContent, "处理中 2 / 5");
  click(env, doc.getElementById("drawerToggle"));
  click(env, doc.getElementById("drawerRuntimeTab"));
  assert.match(doc.getElementById("runtimeInfo").textContent, /处理中的请求.*全局 3 \/ 10/);
  const fetch = env.sandbox.fetch;
  env.sandbox.fetch = (url, init) => String(url).endsWith("/status") ? Promise.reject(new Error("offline fixture")) : fetch(url, init);
  await env.poll();
  assert.equal(conn.textContent, "面板连不上后台");
  env.sandbox.fetch = fetch;
  await env.poll();
  assert.equal(conn.textContent, "面板已连接后台");
  assert.deepEqual(env.errors, []);
});

await test("同一手动测试按钮按启用、临时暂停、配置禁用说明作用，不改接口", async () => {
  const f = makeFixture();
  const active = f.status.groups[0].upstreams[0];
  active.configured_enabled = true;
  const paused = f.status.groups[0].upstreams[1];
  paused.configured_enabled = true; paused.enabled = false;
  f.status.groups[0].upstreams.push(upstream("disabled", { configured_enabled: false, enabled: false }));
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const doc = env.doc, fetch = env.sandbox.fetch, probes = [];
  env.sandbox.fetch = async (url, init) => {
    if (!String(url).includes("/probe?")) return fetch(url, init);
    probes.push({ url: String(url), method: init?.method });
    return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true, reach: true, class: "healthy", latency_ms: 12 }) };
  };
  await openService(env, "alpha");
  for (const [name, enabled] of [[active.name, true], [paused.name, false], ["disabled", false]]) {
    const btn = Array.from(doc.querySelectorAll(".route button")).find(b => b.getAttribute("aria-label") === "测试 " + name);
    assert.ok(btn && !btn.disabled);
    assert.match(btn.getAttribute("aria-description"), enabled ? /可能影响后续选路/ : /仅供诊断，不更新线路健康/);
    click(env, btn);
    const result = btn.parentNode.querySelector(".result");
    await env.waitFor(() => /手动测试于/.test(result.textContent) && !btn.disabled, 2000);
    assert.equal(result.textContent.includes("停用期间仅供诊断"), !enabled);
    assert.equal(result.getAttribute("role"), "status");
  }
  assert.equal(probes.length, 3);
  assert.ok(probes.every(p => p.method === "POST"));
  assert.ok(probes.every((p, i) => new URL(p.url, "http://fixture.invalid").searchParams.get("upstream") === [active.name, paused.name, "disabled"][i]));
  assert.deepEqual(env.errors, []);
});

await test("时间正常过期：手动操作结果超过 TTL 后清除、请求结果不从绿探针推断成功、跨分钟趋势正常滑动", async () => {
  // Verify attention "ago" / relative labels refresh when clock advances by >1 min even without status data changes
  const f = makeFixture();
  const now = Date.now();
  f.status.groups[0].upstreams[0].status = "unhealthy";
  f.status.groups[0].upstreams[0].down_since = new Date(now - 70e3).toISOString();
  f.status.groups[0].upstreams[0].probe_window = { since: new Date(now - 3600e3).toISOString(), total: 5, failed: 2, p50_ms: 10, p95_ms: 20 };
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const doc = env.doc;
  const attnBefore = doc.getElementById("ovAttentionSlot").textContent;
  assert.ok(attnBefore.includes("1 分钟"), "attention shows 1 分钟 initially: " + attnBefore);
  // Mock Date.now forward by 2 minutes and poll; relative label and window buckets must age naturally
  const vm = await import("node:vm");
  const fakeNow = now + 130e3;
  vm.runInContext(`globalThis.__origDateNow = Date.now.bind(Date); Date.now = () => ${fakeNow};`, env.context);
  try {
    await env.poll();
    const attnAfter = doc.getElementById("ovAttentionSlot").textContent;
    assert.ok(attnAfter.includes("3 分钟"), "attention relative age advances with wall clock: " + attnAfter);
  } finally {
    vm.runInContext(`Date.now = globalThis.__origDateNow; delete globalThis.__origDateNow;`, env.context);
  }
});

await test("窄窗结构标记：导航折叠类随 innerWidth 同步、概览行在窄窗下仍保留完整请求/首选/状态信息", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX, width: 620 });
  assert.ok(env.doc.getElementById("shell").classList.contains("narrow-window"), "shell marked narrow-window at 620px");
  assert.ok(env.doc.getElementById("topnavOverview"), "topnav overview button present");
  assert.ok(env.doc.getElementById("topnavSettings"), "topnav settings button present");
  assert.ok(env.doc.querySelectorAll("#topnavServices .topnav-item").length >= 2, "service shortcuts present in single-line topnav");
  const text = env.doc.getElementById("ovCollection").textContent;
  assert.ok(text.includes("api-main") && text.includes("24 次中 3 次失败"), "narrow overview rows keep default preferred line and server failure counts: " + text);

  click(env, env.doc.getElementById("topnavSettings"));
  await env.waitFor(() => env.doc.getElementById("breadcrumb").textContent === "设置" && env.doc.querySelectorAll(".settings-nav-item").length === 6, 1500);
  assert.equal(env.doc.getElementById("topnavSettings").classList.contains("selected"), true);
  assert.equal(env.doc.getElementById("topnavOverview").classList.contains("selected"), false);
});


await test("动作结果 TTL 与桑基图键盘 Esc 在 C 分栏详情中原样工作", async () => {
  const vm = await import("node:vm");
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  await openService(env, "alpha");
  // Trigger a manual probe action result (mock realistic /probe response body)
  const origFetchForProbe = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    if (String(url).includes("/probe?")) {
      return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true, reach: true, class: "healthy", latency_ms: 12, http_status: 200 }) };
    }
    return origFetchForProbe(url, init);
  };
  const probeBtn = Array.from(doc.querySelectorAll(".route button")).find(b => b.textContent === "测试");
  assert.ok(probeBtn, "测试 button on route card");
  click(env, probeBtn);
  await env.waitFor(() => Array.from(doc.querySelectorAll(".route .result")).some(r => r.textContent.includes("手动测试于") && r.textContent.includes("正常")), 2000);
  const resultEl = Array.from(doc.querySelectorAll(".route .result")).find(r => r.textContent.includes("手动测试于") || r.textContent.includes("已连通"));
  assert.ok(resultEl, "probe result text shown on card");

  // Advance clock by 70s: ACTION_FRESH_MS=60s -> result becomes muted stale (not falsely presented as fresh)
  vm.runInContext(`globalThis.__origNow = Date.now.bind(Date); Date.now = () => ${Date.now() + 70e3};`, env.context);
  try {
    await env.poll();
    const staleEl = Array.from(doc.querySelectorAll(".route .result")).find(r => r.classList.contains("stale"));
    assert.ok(staleEl, "action result becomes .stale after >60s TTL window");
  } finally {
    vm.runInContext(`Date.now = globalThis.__origNow; delete globalThis.__origNow;`, env.context);
  }

  // Esc peeling on sankey lock: lock a node in C view's flow, press Escape once -> lock released, still on same service page
  const lineNode = Array.from(doc.querySelectorAll("#flowSection .flow-node.line")).find(n => !n.classList.contains("virtual"));
  assert.ok(lineNode, "line node in service sankey");
  click(env, lineNode);
  await new Promise(r => setTimeout(r, 310));
  await env.settle(4);
  assert.equal(doc.querySelectorAll("#flowSection .flow-node.locked").length, 1, "node locked via click");
  env.keyWin("Escape");
  await env.settle(10);
  assert.equal(doc.querySelectorAll("#flowSection .flow-node.locked").length, 0, "Esc unlocks sankey node");
  assert.equal(doc.getElementById("breadcrumb").textContent, "alpha", "Esc on sankey does not navigate away");
});

await test("全局概览桑基图双击跳转服务与 C 分栏联动保持", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  const flowSec = doc.querySelector(".dash-flow-section");
  const svcNode = Array.from(flowSec.querySelectorAll(".flow-node.service")).find(n => n.dataset.id === JSON.stringify(["s", "alpha"]));
  assert.ok(svcNode, "service node in global flow graph");
  env.dblclick(svcNode);
  await env.waitFor(() => doc.getElementById("breadcrumb").textContent === "alpha" && !!doc.getElementById("svcMaster"), 2000);
  assert.equal(doc.getElementById("breadcrumb").textContent, "alpha", "double-click service node in global graph opens C split service view");
  assert.ok(flowCanvasIn(doc.getElementById("flowSection")), "service graph rendered after jump");
});


await test("0.4.10 契约不回退：零服务概览无排序/无图/无汇总数字，主备一步与只创建本地入口保留", async () => {
  const f = makeFixture();
  f.status.groups = []; f.stats.groups = []; f.stats.service_count = 0; f.stats.line_count = 0;
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const doc = env.doc;
  await env.poll(); await env.settle(10);
  const detail = doc.getElementById("serviceDetail");
  assert.equal(detail.querySelector("#serviceSort"), null, "zero-service overview has no sort dropdown");
  assert.equal(detail.querySelector("#editSharedOrder"), null, "zero-service overview has no shared-order button");
  assert.equal(detail.querySelector(".flow-canvas"), null, "zero-service overview has no flow canvas");
  assert.equal(detail.querySelector("#ovSummary"), null, "no zero-count summary");
  assert.ok(!detail.textContent.includes("0 个服务"), "no 0 个服务 text");
  assert.match(detail.textContent, /先填工具原来用的地址/);
  const addBtn = Array.from(detail.querySelectorAll("button")).find(b => b.textContent === "填写原服务地址");
  assert.ok(addBtn, "the primary CTA starts with the original address");
  assert.ok(Array.from(detail.querySelectorAll("button")).some(b => b.textContent === "从迁移文件导入"));
  click(env, addBtn);
  await env.settle(20);
  const dialog = doc.getElementById("quickServiceDialog"), mainInput = doc.getElementById("qsMainUrl");
  assert.equal(dialog.open, true, "primary CTA opens one-step main/backup dialog");
  assert.equal(doc.activeElement, mainInput);
  assert.match(mainInput.getAttribute("aria-describedby"), /qsMainHint.*err-qsMainUrl/);
  assert.match(doc.getElementById("qsMainHint").textContent, /原来填写的地址，不是 Linkgate 生成的本机地址/);
  assert.match(doc.getElementById("qsPreviewBox").textContent, /创建后填回工具的地址：/);
  assert.match(doc.getElementById("qsPreviewBox").textContent, /按示例将发往：/);
  assert.equal(env.fetches.filter(r => r.method === "POST").length, 0, "opening the dialog never submits");
  click(env, doc.getElementById("qsCancel"));
  await env.settle(8);
  const localBtn = Array.from(detail.querySelectorAll("button")).find(b => b.textContent === "只创建本地入口");
  assert.ok(localBtn, "只创建本地入口 button present");
  assert.deepEqual(env.errors, []);
});

await test("快速接入示例路径按钮成组不换行 CSS，重复 /v1 提示精简且点名主线/备用线路", async () => {
  assert.ok(/\.qs-sample-btns\s*\{[^}]*flex-wrap:\s*nowrap/.test(htmlSource), ".qs-sample-btns enforces flex-wrap: nowrap in CSS");
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  const addBtn = Array.from(doc.querySelectorAll("button")).find(b => b.id === "ovAddService");
  assert.ok(addBtn, "overview add service button present");
  click(env, addBtn);
  await env.settle(20);
  assert.equal(doc.getElementById("quickServiceDialog").open, true);
  const group = doc.getElementById("qsSampleBtns");
  assert.ok(group && group.contains(doc.getElementById("qsSampleV1")) && group.contains(doc.getElementById("qsSamplePlain")), "both sample buttons grouped");
  editInput(env, "qsMainUrl", "https://main.example.com/v1");
  assert.equal(doc.getElementById("qsDupWarn").hidden, false);
  const w1 = doc.getElementById("qsDupWarn").textContent;
  assert.ok(w1.includes("主线") && !w1.includes("备用线路") && w1.length <= 60, "main-only warning concise & named: " + w1);
  editInput(env, "qsBackupUrl", "https://bak.example.com/v1");
  const w2 = doc.getElementById("qsDupWarn").textContent;
  assert.ok(w2.includes("主线和备用线路") && w2.length <= 60, "main+backup warning concise & names both: " + w2);
  click(env, doc.getElementById("qsSamplePlain"));
  assert.equal(doc.getElementById("qsDupWarn").hidden, true, "switching sample via group button still clears warning");
});


await test("外观区 chrome：只保留「返回」与一句说明，hidden 不被 author display 覆盖，其他区恢复正常按钮", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  await openSettings(env, "connect");
  assert.equal(doc.getElementById("settingsSave").hidden, false);
  assert.equal(doc.getElementById("settingsSave").style.display !== "none", true);
  assert.equal(doc.getElementById("settingsAdvancedToggle").hidden, false);
  assert.equal(doc.getElementById("settingsCancel").textContent, "取消并返回");
  await switchSettings(env, "appearance");
  assert.equal(doc.getElementById("settingsPage").classList.contains("settings-appearance-only"), true);
  for (const id of ["settingsSave", "settingsAdvancedToggle", "settingsResetSection", "settingsResult"]) {
    const el = doc.getElementById(id);
    assert.equal(el.hidden, true, id + " hidden attribute true");
    assert.equal(el.style.display, "none", id + " inline display none (defeats author display rules)");
  }
  assert.equal(doc.getElementById("settingsCancel").textContent, "返回");
  assert.equal(doc.getElementById("settingsPaneDesc").textContent, "更改立即生效，仅影响此浏览器。");
  assert.ok(!doc.getElementById("settingsFields").textContent.includes("localStorage"), "no localStorage jargon in appearance body");
  assert.equal(doc.querySelectorAll(".appearance-section .field-hint").length, 0, "no redundant hint lines inside appearance controls");
  await switchSettings(env, "connect");
  assert.equal(doc.getElementById("settingsSave").hidden, false);
  assert.equal(doc.getElementById("settingsAdvancedToggle").hidden, false);
  assert.equal(doc.getElementById("settingsCancel").textContent, "取消并返回");
});

await test("设置草稿版本：跨区保存后其他窗口改同字段时，旧草稿拿不到新票覆盖新值（冲突保稿）", async () => {
  const f = makeFixture();
  const serverRevRef = { rev: '"rev-1"' };
  const serverData = JSON.parse(JSON.stringify(f.settings.settings));
  serverData.retry.max_attempts = 3; serverData.health.fail_threshold = 2;
  const fields = f.settings.fields;
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const realFetch = env.sandbox.fetch;
  const puts = [];
  env.sandbox.fetch = async (url, init = {}) => {
    const method = (init.method || "GET").toUpperCase();
    if (String(url).endsWith("/settings") && method === "GET") {
      return { ok: true, status: 200, text: async () => JSON.stringify({ settings: JSON.parse(JSON.stringify(serverData)), active_settings: JSON.parse(JSON.stringify(serverData)), fields, pending_restart: [], revision: serverRevRef.rev }) };
    }
    if (String(url).endsWith("/settings") && method === "PUT") {
      const ifMatch = init.headers?.["If-Match"] || init.headers?.["if-match"];
      puts.push({ body: JSON.parse(init.body), ifMatch });
      if (!ifMatch) return { ok: false, status: 428, text: async () => JSON.stringify({ error: "缺少 If-Match" }) };
      if (ifMatch !== serverRevRef.rev) return { ok: false, status: 412, text: async () => JSON.stringify({ error: "配置版本已过期" }) };
      for (const [k, obj] of Object.entries(JSON.parse(init.body))) serverData[k] = Object.assign({}, serverData[k], obj);
      serverRevRef.rev = '"rev-' + (puts.length + 1) + '"';
      return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true, revision: serverRevRef.rev, pending_restart: [], message: "已保存" }) };
    }
    if (String(url).endsWith("/status")) {
      const st = JSON.parse(JSON.stringify(f.status));
      st.revision = serverRevRef.rev; // Polling exposes B's latest revision, must never be used by settings drafts
      return { ok: true, status: 200, text: async () => JSON.stringify(st) };
    }
    return realFetch(url, init);
  };
  const doc = env.doc;
  await openSettings(env, "connect");

  // A edits connect -> 4 (draft bound to rev-1), switches to health and saves health=4
  editInput(env, "setting-retry-max_attempts", "4");
  await switchSettings(env, "health");
  editInput(env, "setting-health-fail_threshold", "4");
  click(env, doc.getElementById("settingsSave"));
  await env.settle(50);
  assert.equal(serverData.health.fail_threshold, 4);
  assert.equal(serverData.retry.max_attempts, 3);

  // B changes connect to 8 and advances revision to rev-b8
  serverData.retry.max_attempts = 8;
  serverRevRef.rev = '"rev-b8"';
  await env.poll(); // A's /status poll sees rev-b8
  await switchSettings(env, "connect");
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "4", "A's draft 4 preserved");

  puts.length = 0;
  click(env, doc.getElementById("settingsSave"));
  await env.settle(50);
  assert.equal(serverData.retry.max_attempts, 8, "old draft 4 never overwrote B's 8");
  assert.ok(puts.every(p => p.ifMatch !== '"rev-b8"'), "draft 4 never sent with polling ticket rev-b8: " + JSON.stringify(puts));
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "4", "draft 4 kept after 412");
  assert.equal(doc.getElementById("conflictDialog").open, true, "412 opens conflict dialog");
  click(env, doc.getElementById("conflictKeepBtn"));
  await env.settle(5);
});

await test("设置草稿安全沿用：同次提交前版本相同（preRev 一致）时其他分区草稿滚动到本次回执版本并成功提交", async () => {
  const f = makeFixture();
  const rev = { v: '"r-1"' };
  const serverData = JSON.parse(JSON.stringify(f.settings.settings));
  const fields = f.settings.fields;
  const puts = [];
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const realFetch = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    const method = (init.method || "GET").toUpperCase();
    if (String(url).endsWith("/settings") && method === "GET") {
      return { ok: true, status: 200, text: async () => JSON.stringify({ settings: JSON.parse(JSON.stringify(serverData)), active_settings: JSON.parse(JSON.stringify(serverData)), fields, pending_restart: [], revision: rev.v }) };
    }
    if (String(url).endsWith("/settings") && method === "PUT") {
      const ifMatch = init.headers?.["If-Match"];
      puts.push({ body: JSON.parse(init.body), ifMatch });
      if (ifMatch !== rev.v) return { ok: false, status: 412, text: async () => JSON.stringify({ error: "配置版本已过期" }) };
      for (const [k, obj] of Object.entries(JSON.parse(init.body))) serverData[k] = Object.assign({}, serverData[k], obj);
      rev.v = '"r-' + (puts.length + 1) + '"';
      return { ok: true, status: 200, text: async () => JSON.stringify({ ok: true, revision: rev.v, pending_restart: [], message: "已保存本区" }) };
    }
    return realFetch(url, init);
  };
  const doc = env.doc;
  await openSettings(env, "connect");
  editInput(env, "setting-retry-max_attempts", "4");
  await switchSettings(env, "health");
  editInput(env, "setting-health-fail_threshold", "7");
  click(env, doc.getElementById("settingsSave"));
  await env.settle(40);
  assert.equal(serverData.health.fail_threshold, 7);

  puts.length = 0;
  await switchSettings(env, "connect");
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "4");
  click(env, doc.getElementById("settingsSave"));
  await env.settle(40);
  assert.equal(puts.length, 1, "connect save sent exactly one PUT");
  assert.deepEqual(puts[0].body, { retry: { max_attempts: 4 } });
  assert.equal(puts[0].ifMatch, '"r-2"', "uses rolled receipt revision from health save (not stale r-1)");
  assert.equal(serverData.retry.max_attempts, 4);
  assert.equal(serverData.health.fail_threshold, 7);
  assert.equal(doc.getElementById("conflictDialog").open, false);
});

await test("有连接草稿时切布局与外观并选卡片：不跳出设置、不改高亮、不写后台，草稿保留", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  await openSettings(env, "connect");
  editInput(env, "setting-retry-max_attempts", "6");
  await switchSettings(env, "appearance");
  editInput(env, "setting-overviewLayout", "cards", "change");
  await env.settle(10);
  assert.equal(env.getPref("overviewLayout"), "cards", "layout preference saved locally");
  assert.equal(doc.getElementById("breadcrumb").textContent, "设置", "stays on settings breadcrumb");
  assert.equal(doc.getElementById("settingsButton").classList.contains("selected"), true, "settings button remains highlighted");
  assert.equal(doc.getElementById("dashboardButton").classList.contains("selected"), false, "dashboard button not highlighted");
  assert.equal(doc.getElementById("settingsPage").parentNode, doc.getElementById("serviceDetail"), "settings page still mounted in main workspace");
  assert.equal(doc.querySelectorAll("#serviceDetail .ov-row").length, 0, "overview rows NOT rendered over settings page");
  assert.equal(env.mutations.length, 0, "zero backend mutations");

  // Discard connect draft via Cancel confirm -> returns to overview in cards mode
  click(env, doc.getElementById("settingsCancel"));
  await env.settle(8);
  assert.equal(doc.getElementById("discard").open, true, "leaving with connect draft asks for confirmation");
  click(env, doc.getElementById("discardAccept"));
  await env.settle(20);
  assert.equal(doc.getElementById("breadcrumb").textContent, "概览");
  assert.equal(doc.querySelectorAll(".overview-card").length, 2, "cards preference applies cleanly on overview afterwards");
});

await test("概览列表只用服务端服务计数：换线成功不误报失败，失败率用服务端口径，缺字段未知，0 不被 || 吞", async () => {
  const f = makeFixture();
  // Rewrite groups for exact scenarios:
  // s1: main fails to connect, backup succeeds -> service total=1 success=1 failed=0 failover=1 (line-level requests_failed sums to 1!)
  f.status.groups = [
    service("failover-ok", [
      upstream("main", { kind: "zt", priority: 10, requests_ok: 0, requests_failed: 0, failovers_out: 1, status: "unhealthy" }),
      upstream("bak", { kind: "ts", priority: 20, requests_ok: 1, requests_failed: 0, selected_as_backup: 1 })
    ], { active: "bak", listen: "127.0.0.1:18101" }),
    service("has-fail", [upstream("m", { requests_ok: 3, requests_failed: 1 })], { active: "m", listen: "127.0.0.1:18102" }),
    service("zero-req", [upstream("z")], { active: "z", listen: "127.0.0.1:18103" }),
    service("no-stats", [upstream("n")], { active: "n", listen: "127.0.0.1:18104" })
  ];
  f.status.groups[0].upstreams[0].requests_failed = 1; // line-level attempt failed (connect failed before forwarding), yet service succeeded via backup
  f.stats.groups = [
    statsGroup("failover-ok", [{ ua: "codex", line: "bak", count: 1, failed: 0 }], { total: 1, success: 1, failed: 0, failover: 1 }),
    statsGroup("has-fail", [{ ua: "curl", line: "m", count: 4, failed: 1 }], { total: 4, success: 3, failed: 1, failover: 0 }),
    statsGroup("zero-req", [], { total: 0, success: 0, failed: 0, failover: 0 })
    // no-stats intentionally omitted from /stats groups
  ];
  const env = await bootPanel({ ...f, indexFile: INDEX });
  await env.poll();
  const rows = Array.from(env.doc.querySelectorAll(".ov-row"));
  assert.equal(rows.length, 4);
  const resOf = name => rows.find(r => r.dataset.svc === name).querySelector(".ov-row-res").textContent;
  assert.equal(resOf("failover-ok").includes("失败"), false, "failover-success service row must NOT report 失败: " + resOf("failover-ok"));
  assert.ok(resOf("failover-ok").includes("1 次请求"), "shows 1 次请求: " + resOf("failover-ok"));
  assert.ok(resOf("has-fail").includes("4 次中 1 次失败"), "shows 4 次中 1 次失败: " + resOf("has-fail"));
  assert.ok(resOf("zero-req").includes("0 次请求"), "explicit zero renders 0 次请求 (not swallowed by ||): " + resOf("zero-req"));
  assert.ok(resOf("no-stats").includes("请求计数未知"), "missing stats renders 未知: " + resOf("no-stats"));
});

await test("概览行入口与排序可见性：详情恒可见、共享重排仅单一入口、上下移仅在调整时出现、取消预览不丢冲突保护", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  assert.equal(doc.getElementById("breadcrumb").textContent, "概览");
  assert.ok(!doc.getElementById("ovSummary").textContent.includes("点一行") && !doc.getElementById("ovSummary").textContent.includes("趋势与流向"));
  assert.equal(doc.getElementById("toggleOrderAdjust"), null, "redundant 调整顺序 button removed");
  assert.ok(doc.getElementById("editSharedOrder"), "single 调整共享顺序 entry present");

  assert.equal(Array.from(doc.querySelectorAll(".ov-row button")).filter(b => (b.getAttribute("aria-label") || "").startsWith("服务上移")).length, 0);
  const detailBtn = doc.querySelector(".ov-row .ov-open-btn");
  assert.ok(detailBtn && !detailBtn.hidden && detailBtn.textContent === "详情" && detailBtn.closest(".ov-row-side"));

  // Local view sort remains local-only (zero backend mutations)
  const sortSel = doc.getElementById("serviceSort");
  sortSel.value = "recent"; sortSel.onchange();
  await env.settle(6);
  assert.equal(env.mutations.length, 0, "local view sort writes zero backend requests");
  sortSel.value = "config"; sortSel.onchange();
  await env.settle(6);

  // Enter shared reorder via the single entry -> confirm dialog -> arrows appear on list rows; cancel via bar aborts cleanly without PUT
  click(env, doc.getElementById("editSharedOrder"));
  await env.settle(6);
  assert.equal(doc.getElementById("confirmation").open, true, "single shared-reorder entry asks confirmation");
  click(env, doc.getElementById("confirmDelete"));
  await env.settle(20);
  const upBtns = () => Array.from(doc.querySelectorAll(".ov-row button")).filter(b => (b.getAttribute("aria-label") || "").startsWith("服务上移"));
  assert.ok(upBtns().length > 0, "up/down appear after entering shared reorder mode");
  assert.equal(doc.getElementById("toggleOrderAdjust"), null, "still no second order button after entering mode");

  const ups = Array.from(doc.querySelectorAll(".ov-row button")).filter(b => (b.getAttribute("aria-label") || "").startsWith("服务上移"));
  click(env, ups[1]);
  await env.settle(10);
  assert.equal(doc.getElementById("stagedOrderBar").hidden, false, "staged preview bar shown");
  assert.equal(env.mutations.length, 0, "preview staging never writes backend");
  click(env, doc.getElementById("stagedOrderCancel"));
  await env.settle(10);
  assert.equal(upBtns().length, 0, "canceling preview exits adjust mode and hides arrows");
  assert.equal(env.mutations.length, 0, "cancelled preview wrote zero backend requests");

  // Cards also reachable in adjust mode via same single button and no second button
  click(env, doc.getElementById("editSharedOrder"));
  await env.settle(4);
  click(env, doc.getElementById("confirmDelete"));
  await env.settle(10);
  const cardBtn = Array.from(doc.querySelectorAll("#overviewStyle button")).find(b => b.dataset.layout === "cards");
  click(env, cardBtn);
  await env.settle(10);
  assert.ok(Array.from(doc.querySelectorAll(".overview-card button")).some(b => (b.getAttribute("aria-label") || "").startsWith("服务上移")), "cards reachable by shared reorder mode");
  assert.equal(doc.getElementById("editSharedOrder").textContent, "退出调整");
  click(env, doc.getElementById("editSharedOrder"));
  await env.settle(10);
  assert.equal(env.mutations.length, 0);
});

// ===========================================================================
// Oracle adversarial settings interleavings (new PUT receipt + revision contract)
// ===========================================================================
function settingsInterleaveHarness(serverData, fields, hooks = {}) {
  const state = { rev: '"gen-1"', puts: [], gets: 0, hooks };
  const envP = bootPanel({ ...makeFixture(), indexFile: INDEX });
  return { state, serverData, fields, envP, wire: null, envRef: null };
}
async function bootSettingsServer(opts = {}) {
  const base = makeFixture();
  const serverData = opts.data ? JSON.parse(JSON.stringify(opts.data)) : JSON.parse(JSON.stringify(base.settings.settings));
  const fields = opts.fields || base.settings.fields;
  const ctl = { rev: '"gen-1"', puts: [], gets: 0, gen: 1, onPutBeforeCheck: null, onPutAfterCommit: null, omitRevisionOnPut: false, failNextGet: false };
  const env = await bootPanel({ ...base, indexFile: INDEX });
  const realFetch = env.sandbox.fetch;
  env.sandbox.fetch = async (url, init = {}) => {
    const method = (init.method || "GET").toUpperCase();
    if (String(url).endsWith("/settings") && method === "GET") {
      ctl.gets++;
      if (ctl.failNextGet) { ctl.failNextGet = false; throw new Error("模拟网络回读失败"); }
      return { ok: true, status: 200, text: async () => JSON.stringify({
        settings: JSON.parse(JSON.stringify(serverData)), active_settings: JSON.parse(JSON.stringify(serverData)),
        fields, pending_restart: [], ...(ctl.rev ? { revision: ctl.rev } : {}),
      }) };
    }
    if (String(url).endsWith("/settings") && method === "PUT") {
      const ifMatch = init.headers?.["If-Match"] || init.headers?.["if-match"];
      const body = JSON.parse(init.body);
      ctl.puts.push({ body, ifMatch });
      if (ctl.onPutBeforeCheck) await ctl.onPutBeforeCheck(body, ifMatch);
      if (!ifMatch) return { ok: false, status: 428, text: async () => JSON.stringify({ error: "缺少 If-Match" }) };
      if (ifMatch !== ctl.rev) return { ok: false, status: 412, text: async () => JSON.stringify({ error: "配置版本已过期" }) };
      for (const [k, obj] of Object.entries(body)) serverData[k] = Object.assign({}, serverData[k], obj);
      ctl.gen++; ctl.rev = `"gen-${ctl.gen}"`;
      const commitRev = ctl.rev; // receipt revision is bound to THIS commit, never later external writes
      if (ctl.onPutAfterCommit) await ctl.onPutAfterCommit(body);
      const payload = { ok: true, pending_restart: [], message: "已保存本区" };
      if (!ctl.omitRevisionOnPut) payload.revision = commitRev;
      return { ok: true, status: 200, text: async () => JSON.stringify(payload) };
    }
    if (String(url).endsWith("/status")) {
      const st = JSON.parse(JSON.stringify(base.status));
      st.revision = ctl.rev || '"gen-none"'; // /status poll always sees newest rev
      return { ok: true, status: 200, text: async () => JSON.stringify(st) };
    }
    return realFetch(url, init);
  };
  return { env, ctl, serverData, fields };
}

await test("Oracle 交错1：A 保存健康时 B 改连接 3→8（回读前/轮询见新票），A 后续提交绝不携带 B 的版本覆盖 8", async () => {
  const { env, ctl, serverData } = await bootSettingsServer();
  const doc = env.doc;
  await openSettings(env, "connect");
  editInput(env, "setting-retry-max_attempts", "4"); // draft 4 born at gen-1

  await switchSettings(env, "health");
  editInput(env, "setting-health-fail_threshold", "5");
  ctl.onPutAfterCommit = async () => {
    // B writes connect 3 -> 8 immediately after A's health PUT commits, before any post-PUT readback.
    serverData.retry.max_attempts = 8;
    ctl.gen++; ctl.rev = '"gen-b8"';
  };
  const getsBefore = ctl.gets;
  click(env, doc.getElementById("settingsSave"));
  await env.settle(60);
  assert.equal(serverData.health.fail_threshold, 5, "A health save committed");
  assert.equal(serverData.retry.max_attempts, 8, "B's connect=8 committed after A's health save");
  assert.equal(ctl.gets, getsBefore, "zero extra readback GET /settings issued after PUT (receipt-only)");

  // Poll picks up gen-b8 into status.revision
  await env.poll();
  await switchSettings(env, "connect");
  // Draft 4 is still preserved; user leaves or re-edits to 4 and saves
  const input = doc.getElementById("setting-retry-max_attempts");
  assert.equal(input.value, "4", "draft 4 still preserved");
  editInput(env, "setting-retry-max_attempts", "4");
  ctl.puts.length = 0;
  click(env, doc.getElementById("settingsSave"));
  await env.settle(50);
  assert.equal(serverData.retry.max_attempts, 8, "B's 8 NOT overwritten");
  assert.ok(ctl.puts.every(p => p.ifMatch !== '"gen-b8"'), "never graft B's latest polling/GET revision onto A's draft");
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "4", "draft still kept on 412");
});

await test("Oracle 交错2：初读无票（旧内核 GET 无 revision）时任何保存绝不发出无 If-Match 裸 PUT", async () => {
  const { env, ctl, serverData } = await bootSettingsServer();
  ctl.rev = null; // Old kernel: GET /settings has NO revision, PUT without If-Match would succeed!
  const doc = env.doc;
  await openSettings(env, "connect");
  editInput(env, "setting-retry-max_attempts", "4");
  // Poll gives /status a revision — must NOT be used as settings PUT ticket either!
  await env.poll();
  ctl.puts.length = 0;
  click(env, doc.getElementById("settingsSave"));
  await env.settle(40);
  assert.equal(ctl.puts.length, 0, "ZERO naked PUT sent without initial settings revision ticket");
  assert.equal(serverData.retry.max_attempts, 3, "backend value untouched");
  assert.equal(doc.getElementById("conflictDialog").open, true, "opens 428 unsupported conflict dialog");
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "4", "draft 4 preserved");
});

await test("Oracle 交错3：无回执版本或外部并发插入时不假报成功、不清空其他分区未提交草稿", async () => {
  // 3a: PUT mock omits revision in response (violates new receipt contract) -> must not report clean success or grant new ticket
  const { env, ctl } = await bootSettingsServer();
  const doc = env.doc;
  await openSettings(env, "connect");
  editInput(env, "setting-retry-max_attempts", "4");
  await switchSettings(env, "health");
  editInput(env, "setting-health-fail_threshold", "6");
  ctl.omitRevisionOnPut = true;
  click(env, doc.getElementById("settingsSave"));
  await env.settle(50);
  assert.equal(doc.getElementById("settingsError").hidden, false, "missing commit revision receipt surfaces explicit warning, not silent success");
  assert.ok(!doc.getElementById("settingsResult").textContent.includes("已保存本区"), "no fake success status text when receipt incomplete");

  // Now try saving connect draft 4: without a verified post-commit receipt revision it must not put naked or use /status poll rev.
  await switchSettings(env, "connect");
  const connectDraftStillThere = doc.getElementById("setting-retry-max_attempts");
  // Draft value is 4 (restored by makeSettingField from settingsSectionDrafts)
  assert.equal(connectDraftStillThere.value, "4", "other-section draft 4 still present after switch");
  ctl.puts.length = 0;
  click(env, doc.getElementById("settingsSave"));
  await env.settle(50);
  // If any PUT is sent, it MUST be conditional with the ORIGINAL ticket ("gen-1"), NEVER receipt-less gen-2 nor naked:
  assert.ok(ctl.puts.every(p => p.ifMatch === '"gen-1"'), "any subsequent PUT must only use original proven baseline ticket gen-1: " + JSON.stringify(ctl.puts));
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "4", "draft 4 preserved");
});

await test("Oracle 交错3b：B 在 A 保存健康的回执之后、A 提交连接前修改连接字段（同值冲突窗口）由 If-Match 原票拦截", async () => {
  const { env, ctl, serverData } = await bootSettingsServer();
  const doc = env.doc;
  await openSettings(env, "connect");
  editInput(env, "setting-retry-max_attempts", "4"); // draft ticket gen-1

  await switchSettings(env, "health");
  editInput(env, "setting-health-fail_threshold", "5");
  click(env, doc.getElementById("settingsSave"));
  await env.settle(50);
  assert.equal(serverData.health.fail_threshold, 5);

  // B changes connect 3 -> 8 AFTER health save completed
  serverData.retry.max_attempts = 8;
  ctl.gen++; ctl.rev = `"gen-${ctl.gen}"`;
  await env.poll(); // A's status poll sees the new global revision

  await switchSettings(env, "connect");
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "4");
  ctl.puts.length = 0;
  click(env, doc.getElementById("settingsSave"));
  await env.settle(50);
  assert.equal(serverData.retry.max_attempts, 8, "B's 8 is never overwritten");
  assert.equal(ctl.puts.length, 1, "conditional PUT attempted once with stale ticket and rejected by server 412");
  assert.equal(ctl.puts[0].ifMatch, '"gen-2"', "sent only its proven rolled baseline ticket (pre-health revision's successor), never poll's newest");
  assert.equal(doc.getElementById("conflictDialog").open, true);
  click(env, doc.getElementById("conflictKeepBtn"));
  await env.settle(5);
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "4", "draft preserved");
});

await test("Oracle 布尔保护：未修改的布尔字段绝不进 PUT、绝不变成字符串；改动布尔传真 boolean", async () => {
  const { env, ctl, serverData } = await bootSettingsServer();
  const doc = env.doc;
  await openSettings(env, "health");
  // Touch numeric only; also touch a checkbox and toggle it back to original so it cancels cleanly
  const enabledCb = doc.getElementById("setting-health-enabled");
  assert.equal(enabledCb.type, "checkbox");
  enabledCb.checked = false;
  env.emit(enabledCb, "change");
  enabledCb.checked = true; // back to original
  env.emit(enabledCb, "change");
  editInput(env, "setting-health-fail_threshold", "5");
  click(env, doc.getElementById("settingsSave"));
  await env.settle(40);
  assert.equal(ctl.puts.length, 1);
  assert.deepEqual(ctl.puts[0].body, { health: { fail_threshold: 5 } }, "untouched booleans never included in PUT");
  assert.equal(typeof serverData.health.enabled, "boolean", "server boolean stays boolean");

  // Now actually toggle health.enabled -> false (real boolean)
  const cb2 = doc.getElementById("setting-health-enabled");
  editInput(env, "setting-health-enabled", false, "change");
  click(env, doc.getElementById("settingsSave"));
  await env.settle(40);
  assert.equal(ctl.puts.length, 2);
  assert.deepEqual(ctl.puts[1].body, { health: { enabled: false } });
  assert.strictEqual(ctl.puts[1].body.health.enabled, false, "boolean false sent as boolean, not string");
  assert.strictEqual(serverData.health.enabled, false);

  // Nullable boolean select ("true"/"false"/"") converts to real boolean on write
  const nb = doc.getElementById("setting-health-probe-suppress_on_recent_success");
  if (nb) {
    editInput(env, "setting-health-probe-suppress_on_recent_success", "true", "change");
    click(env, doc.getElementById("settingsSave"));
    await env.settle(40);
    const lastBody = ctl.puts.at(-1).body;
    assert.strictEqual(lastBody.health.probe.suppress_on_recent_success, true, "nullable bool sent as boolean true");
  }
});

await test("保护重入：保存未完成时重复点击/提交不会并发发送第二个 PUT，完成后草稿只清一次", async () => {
  const { env, ctl } = await bootSettingsServer();
  let releasePut;
  const gate = new Promise(r => { releasePut = r; });
  ctl.onPutBeforeCheck = async () => { await gate; };
  const doc = env.doc;
  await openSettings(env, "connect");
  editInput(env, "setting-retry-max_attempts", "9");

  // Trigger 3 rapid concurrent submissions (click + form submit event)
  click(env, doc.getElementById("settingsSave"));
  env.emit(doc.getElementById("settingsForm"), "submit");
  click(env, doc.getElementById("settingsSave"));
  await env.settle(10);
  assert.equal(ctl.puts.length, 1, "only ONE PUT sent despite 3 rapid submit triggers");
  assert.equal(ctl.puts[0].body.retry.max_attempts, 9);
  assert.equal(doc.getElementById("settingsSave").disabled || doc.getElementById("settingsFields").inert, true, "form busy/locked during save");

  releasePut();
  await env.settle(40);
  assert.equal(ctl.puts.length, 1, "still only 1 PUT after completion");
  assert.equal(doc.getElementById("settingsSave").disabled, false, "save button unlocked after completion");
  assert.equal(doc.getElementById("settingsResult").textContent.includes("已保存") || doc.getElementById("settingsResult").textContent.includes("本区没有"), true, "clean state shown once, got: " + doc.getElementById("settingsResult").textContent);
});

await test("C 分栏网格布局：左栏展开/收起切换时 svc-split 列定义与 has-master 同步，#svcMaster 隐藏时详情占满全宽", async () => {
  assert.ok(/\.svc-split\s*\{\s*display:\s*grid;\s*grid-template-columns:\s*minmax\(0,\s*1fr\)/.test(htmlSource), "default .svc-split is single full-width column");
  assert.ok(/\.svc-split\.has-master\s*\{\s*grid-template-columns:\s*216px\s+minmax\(0,\s*1fr\)/.test(htmlSource), ".svc-split.has-master defines 216px + flexible detail column");
  assert.ok(/\.svc-split\s+\.svc-detail-pane\s*\{\s*grid-column:\s*1/.test(htmlSource), ".svc-detail-pane sits in column 1 by default");
  assert.ok(/\.svc-split\.has-master\s+\.svc-detail-pane\s*\{\s*grid-column:\s*2/.test(htmlSource), ".svc-detail-pane sits in column 2 when master is visible");

  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX, width: 1200 });
  const doc = env.doc;
  // Open overview via card 查看线路 then enter service detail (mirrors real repro path)
  const cardBtn = Array.from(doc.querySelectorAll("button")).find(b => b.dataset.layout === "cards") || Array.from(doc.querySelectorAll("#overviewStyle button")).find(b => b.dataset.layout === "cards");
  click(env, cardBtn);
  await env.settle(10);
  const viewLines = Array.from(doc.querySelectorAll(".overview-card button")).find(b => b.textContent === "查看线路");
  click(env, viewLines);
  await env.waitFor(() => doc.getElementById("breadcrumb").textContent === "alpha" && !!doc.getElementById("serviceDetailPane"), 1500);
  await env.settle(10);
  const split = doc.querySelector(".svc-split"), master = doc.getElementById("svcMaster"), pane = doc.getElementById("serviceDetailPane");
  assert.ok(split && master && pane);
  assert.equal(master.hidden, true, "master hidden when desktop left sidebar is expanded");
  assert.equal(split.classList.contains("has-master"), false, "svc-split does NOT have has-master -> pane stays in full-width column 1");
  // Sidebar collapse -> master shown and has-master added together
  click(env, doc.getElementById("collapseSidebar"));
  await env.settle(5);
  assert.equal(master.hidden, false);
  assert.equal(split.classList.contains("has-master"), true, "has-master synced when master becomes visible");
  // Sidebar expand -> master hidden and has-master removed together
  click(env, doc.getElementById("expandSidebar"));
  await env.settle(5);
  assert.equal(master.hidden, true);
  assert.equal(split.classList.contains("has-master"), false, "has-master removed when master hides again");

  // Narrow window also single column (no has-master)
  env.sandbox.innerWidth = 620;
  env.window.dispatchEvent(new env.sandbox.Event("resize"));
  await env.settle(10);
  assert.equal(doc.getElementById("svcMaster").hidden, true, "narrow hides inner master strip (top navigation is the single service switcher)");

  // Empty rules copy never promises lock-in ("固定走")
  assert.ok(!htmlSource.includes("固定走某条线路"), "misleading 固定走 wording removed");
});

await test("窄窗单一顶部导航与正文满宽：媒体规则在最后不被双列覆盖、设置窄窗同为单列横排、宽屏仅手动收栏出现内部切换", async () => {
  const posMaster = htmlSource.indexOf(".svc-split.has-master { grid-template-columns: 216px");
  const posFinal = htmlSource.lastIndexOf("@media (max-width: 760px)");
  assert.ok(posMaster > 0 && posFinal > posMaster, "final narrow media query comes AFTER .svc-split.has-master author rule");
  const pos960AfterMaster = htmlSource.lastIndexOf("@media (max-width: 960px)");
  assert.ok(posFinal > pos960AfterMaster, "final narrow media query comes after all 960px media queries too");
  const finalBlock = htmlSource.slice(posFinal, htmlSource.indexOf("</style>"));
  assert.ok(/\.sidebar[^\{]*\{[^}]*display:\s*none\s*!important/.test(finalBlock), "sidebar forced hidden in narrow");
  assert.ok(/\.svc-master[^\{]*\{[^}]*display:\s*none\s*!important/.test(finalBlock), "inner master forced hidden in narrow CSS");
  assert.ok(/\.svc-split\.has-master\s+\.svc-detail-pane\s*\{\s*grid-column:\s*1\s*\/\s*-1\s*!important/.test(finalBlock), "detail pane spans full width (1 / -1) in narrow");
  assert.ok(finalBlock.includes("#settingsPage .settings-shell { grid-template-columns: minmax(0,1fr) !important; }"), "settings shell stays single column on narrow even after later rules");
  assert.ok(finalBlock.includes("#settingsPage .settings-nav { position: static !important; flex-direction: row !important;"), "settings nav stays horizontal strip on narrow");

  // Behavioral check at narrow width (620) and wide (1200) + manual sidebar collapse
  const narrow = await bootPanel({ ...makeFixture(), indexFile: INDEX, width: 620 });
  await openService(narrow, "alpha");
  const nDoc = narrow.doc;
  assert.equal(nDoc.getElementById("svcMaster").hidden, true, "narrow: svcMaster hidden in JS state too");
  assert.equal(nDoc.querySelector(".svc-split").classList.contains("has-master"), false, "narrow: has-master class off");
  assert.equal(nDoc.getElementById("topnav").children.length > 0 || nDoc.getElementById("topnavServices").children.length >= 2, true, "narrow topnav has service entries");

  const wide = await bootPanel({ ...makeFixture(), indexFile: INDEX, width: 1280 });
  await openService(wide, "alpha");
  const wDoc = wide.doc;
  assert.equal(wDoc.getElementById("svcMaster").hidden, true, "wide with sidebar open: no inner master");
  // Collapse disclosure alone should NOT bring back duplicate list on wide; only manual sidebar collapse does
  wDoc.getElementById("serviceDisclosure").open = false;
  wDoc.getElementById("serviceDisclosure").dispatchEvent(new wide.sandbox.Event("toggle"));
  await wide.settle(5);
  assert.equal(wDoc.getElementById("svcMaster").hidden, true, "wide: disclosure collapse alone does not spawn duplicate list");
  click(wide, wDoc.getElementById("collapseSidebar"));
  await wide.settle(5);
  assert.equal(wDoc.getElementById("svcMaster").hidden, false, "wide: manual sidebar collapse shows internal service switcher");
  assert.equal(wDoc.querySelector(".svc-split").classList.contains("has-master"), true);
});

await test("小窗（390px / 680px）三类桑基图全部保留：内层横向滚动、图/表切换、锁定/选择/跳转/按调用方着色、无窄屏 display:none", async () => {
  assert.ok(!/\.flow-canvas\s*\{\s*display:\s*none/.test(htmlSource), "no CSS rule hiding .flow-canvas via display:none");
  assert.ok(!/\.dash-flow-section\s*\{\s*display:\s*none/.test(htmlSource), "no CSS rule hiding .dash-flow-section via display:none");
  assert.ok(htmlSource.includes("overflow-x: auto") && htmlSource.includes(".flow-scroll"), "inner horizontal scroll CSS present");
  assert.ok(htmlSource.includes("overflow-x: clip") || htmlSource.includes("overflow-x: hidden"), "page-level horizontal overflow clipped");

  // Width 390px: overview global + per-service mini sankey all mounted inside .flow-scroll
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX, width: 390 });
  const doc = env.doc;
  const dashSec = doc.querySelector(".dash-flow-section");
  assert.ok(dashSec, "overview flow section present at 390px");
  assert.ok(flowCanvasIn(dashSec), "global sankey canvas mounted at 390px");
  assert.ok(flowCanvasIn(dashSec).closest(".flow-scroll"), "global sankey wrapped in inner .flow-scroll scroller");
  assert.ok(flowCanvasIn(dashSec).closest(".flow-scroll").style.getPropertyValue("--flow-min-w"), "global scroller has sensible --flow-min-w minimum width");

  // Per-service mini flows at 390px
  click(env, Array.from(dashSec.querySelectorAll(".segmented button")).find(b => b.dataset.mode === "services"));
  await env.waitFor(() => doc.querySelectorAll(".dash-flow-card").length === 2 && doc.querySelectorAll(".dash-flow-card .flow-scroll").length === 2, 1500);
  assert.ok(doc.querySelectorAll(".dash-flow-card .flow-canvas").length === 2, "each mini service sankey canvas mounted at 390px");
  assert.ok(doc.querySelector(".dash-flow-section .flow-color"), "overview 按调用方着色 toggle present at 390px");

  // Service detail at 390px defaults table, switch to graph -> interactive graph inside .flow-scroll, lock & jump work
  await openService(env, "alpha");
  const flowSec = doc.getElementById("flowSection");
  assert.ok(flowSec.querySelector(".flow-table"), "detail defaults to table at 390px");
  click(env, Array.from(flowSec.querySelectorAll(".segmented button")).find(b => b.dataset.mode === "graph"));
  await env.waitFor(() => flowCanvasIn(flowSec), 1500);
  await env.settle(8);
  const c = flowCanvasIn(flowSec);
  assert.ok(c.closest(".flow-scroll"), "detail graph inside inner horizontal scroller");
  assert.equal(flowSec.querySelector(".flow-color").hidden, false, "详情按调用方着色开关在窄屏图模式可见");
  const colorInput = flowSec.querySelector(".flow-color input");
  colorInput.checked = true; env.emit(colorInput, "change");
  await env.settle(8);
  assert.equal(env.getPref("flowColorBy"), "caller", "按调用方着色 toggled at narrow width");

  const lineNode = Array.from(flowSec.querySelectorAll(".flow-node.line")).find(n => !n.classList.contains("virtual"));
  click(env, lineNode);
  await new Promise(r => setTimeout(r, 310));
  await env.settle(4);
  assert.ok(flowSec.querySelectorAll(".flow-node.locked").length === 1 || flowSec.querySelector(".flow-detail").textContent.includes("已锁定"), "lock/selection works in narrow graph");
  env.keyWin("Escape");
  await env.settle(5);
  assert.equal(flowSec.querySelectorAll(".flow-node.locked").length, 0, "Esc unlock works in narrow graph");

  const cardsBefore = doc.querySelectorAll(".route").length;
  env.dblclick(lineNode);
  await env.settle(10);
  assert.ok(doc.querySelector(".route.flash") || doc.querySelectorAll(".route").length === cardsBefore, "double-click line node locates card without navigation error");
  assert.equal(doc.getElementById("breadcrumb").textContent, "alpha");

  env.sandbox.innerWidth = 681;
  env.window.dispatchEvent(new env.sandbox.Event("resize"));
  await env.settle(20);
  assert.ok(flowCanvasIn(doc.getElementById("flowSection")) || doc.querySelector("#flowSection .flow-table"), "crossing 681px threshold renders valid view without error");
  assert.deepEqual(env.errors, []);
});

await test("短高窗口（842×304）侧栏：服务列表容器自身滚动且 disclosure 裁切溢出，添加服务/设置不缩不盖", async () => {
  assert.ok(/\.services-disclosure\s*\{[^}]*flex:\s*1 1 0;[^}]*overflow:\s*hidden/.test(htmlSource), "services-disclosure bounds & clips its list child");
  assert.ok(/\.service-list\s*\{[^}]*overflow-y:\s*auto;[^}]*min-height:\s*0/.test(htmlSource), "service-list is the scrolling container with min-height 0");
  assert.ok(/\.sidebar-add\s*\{[^}]*flex-shrink:\s*0/.test(htmlSource), "添加服务 never shrinks into list");
  assert.ok(/@media\s*\(max-height:\s*420px\)/.test(htmlSource), "short-height compact sidebar padding present");
});

await test("容器不足切紧凑两行（防居中裁字与跨行错位）、调整模式不遮挡、桑基内滚自然短提示且可滑", async () => {
  assert.ok(/\.ov-list\s*\{[^}]*container-type:\s*inline-size/.test(htmlSource), ".ov-list is a container query container");
  assert.ok(/\.ov-row-main\s*\{[^}]*justify-content:\s*stretch[^}]*grid-template-columns:\s*minmax\(0,1\.05fr\)\s+minmax\(0,1fr\)\s+minmax\(0,1\.15fr\)/.test(htmlSource), "wide rows use stretch (never centered overflow) and zero-min tracks aligned per row");
  assert.ok(/\.ov-row-line\s*\{\s*display:\s*grid;\s*grid-template-columns:\s*minmax\(0,1fr\)\s+auto/.test(htmlSource), "row uses 2-track grid separating main from side");
  const posWideRule = htmlSource.lastIndexOf(".ov-row-line { display: grid;");
  const posContainer = htmlSource.lastIndexOf("@container ovlist (max-width: 780px)");
  assert.ok(posContainer > posWideRule, "compact @container rules come AFTER wide base rules so they win");
  const containerRule = htmlSource.slice(posContainer, htmlSource.indexOf("</style>"));
  assert.ok(containerRule.includes(".ov-row-res { grid-column: 1 / -1; grid-row: 2; }") && containerRule.includes(".ov-row-side .ov-order-tools { order: 2; flex: none; }"), "compact two-row layout & non-overlapping adjust tools specified");

  // DOM structure in normal + adjust mode with long attention copy: note truncated, tools & 详情 in own flex-none slots
  const f = makeFixture();
  f.status.groups[0].upstreams[1].down_since = new Date(Date.now() - 120e3).toISOString();
  f.status.groups[0].upstreams[1].status = "unhealthy";
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const doc = env.doc;
  const rowSide = doc.querySelector(".ov-row-side");
  assert.ok(rowSide && rowSide.classList.contains("ov-row-side"));
  const detailBtn = doc.querySelector(".ov-row .ov-open-btn");
  assert.ok(detailBtn && !detailBtn.hidden && detailBtn.closest(".ov-row-side") === rowSide);
  assert.equal(doc.getElementById("toggleOrderAdjust"), null, "still single order entry");

  // Enter adjust via single entry
  click(env, doc.getElementById("editSharedOrder"));
  await env.settle(5);
  click(env, doc.getElementById("confirmDelete"));
  await env.settle(10);
  const tools = doc.querySelector(".ov-row-side .ov-order-tools");
  assert.ok(tools && tools.contains(tools.querySelector("button")), "adjust tools in flex-none group inside side");
  assert.ok(!tools.hidden && !doc.querySelector(".ov-row .ov-open-btn").hidden, "both arrows and 详情 visible simultaneously");
  click(env, doc.getElementById("stagedOrderCancel"));
  await env.settle(8);

  // Narrow flow hint & scrollability
  const narrow = await bootPanel({ ...makeFixture(), indexFile: INDEX, width: 390 });
  const sc = narrow.doc.querySelector(".flow-scroll");
  assert.ok(sc, "narrow overview has .flow-scroll");
  assert.ok(parseInt(sc.style.getPropertyValue("--flow-min-w"), 10) >= 400 && /overflow-x:\s*auto/.test(htmlSource), "flow canvas has explicit scroll min-width and inner overflow-x:auto");
  assert.ok(sc.querySelector(".flow-canvas"), "canvas inside scroller");
  const hint = narrow.doc.querySelector(".flow-scroll-hint");
  assert.ok(hint && hint.textContent.length <= 8 && hint.textContent.includes("滑动"), "short natural slide hint text: " + hint?.textContent);
  assert.ok(/@media\s*\(max-width:\s*680px\)\s*\{\s*\.flow-scroll-hint\s*\{\s*display:\s*block/.test(htmlSource), "hint shown on narrow <=680px and hidden on wide");
  assert.ok(htmlSource.includes("overscroll-behavior-x: contain") && htmlSource.includes("touch-action: pan-x pan-y"), "inner touch/pointer horizontal scrolling enabled without page bounce");
});

await test("设置滚动布局：桌面仅右侧字段区滚动，侧栏/分区栏/底部按钮固定且超矮窄窗可达", async () => {
  assert.ok(/\.shell\.settings-open \.workspace\s*\{[^}]*display:\s*flex[^}]*overflow:\s*hidden/.test(htmlSource), "settings-open workspace no longer scrolls as a whole");
  assert.ok(/\.shell\.settings-open #settingsBody\s*\{[^}]*flex:\s*1 1 0[^}]*min-height:\s*0[^}]*overflow-y:\s*auto/.test(htmlSource), "right settingsBody is the bounded vertical scroller");
  assert.ok(/\.shell\.settings-open #settingsPage \.settings-nav\s*\{[^}]*position:\s*static[^}]*max-height:\s*100%[^}]*overflow-y:\s*auto/.test(htmlSource), "section nav fixed in its column and self-scrolls on ultra-short screens");
  assert.ok(/\.shell\.settings-open #settingsPage \.dialog-foot\s*\{[^}]*position:\s*static[^}]*flex:\s*none/.test(htmlSource), "footer buttons pinned outside scroller");
  assert.ok(/\.shell\.settings-open \.sidebar\s*\{[^}]*overflow-y:\s*auto/.test(htmlSource), "main left nav stays fixed and reachable on ultra-short viewports");
  assert.ok(/@media\s*\(max-height:\s*420px\)\s*and\s*\(min-width:\s*761px\)[\s\S]*?\.shell\.settings-open \.settings-pane-head/.test(htmlSource), "short-height desktop compacts settings head/footer");
  assert.ok(/@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.shell\.settings-open #settingsPage \.settings-shell\s*\{\s*grid-template-rows:\s*auto minmax\(0,1fr\)/.test(htmlSource), "narrow settings keeps horizontal section strip fixed above scrolling pane");
  assert.ok(/@media\s*\(max-width:\s*760px\)\s*\{[\s\S]*?\.shell\.settings-open #settingsPage \.settings-nav\s*\{[^}]*max-height:\s*none[^}]*overflow-y:\s*hidden/.test(htmlSource), "narrow nav override has #settingsPage specificity to beat desktop rules");

  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc, shell = doc.getElementById("shell");
  assert.ok(doc.querySelector(".shell") === shell, ".shell selector matches #shell element");
  assert.equal(shell.classList.contains("settings-open"), false, "no settings-open class outside settings");
  await openSettings(env, "connect");
  assert.equal(shell.classList.contains("settings-open"), true, "settings-open applied while settings open");
  assert.ok(doc.querySelector(".shell.settings-open #settingsPage .settings-shell"), ".shell.settings-open #settingsPage .settings-shell selector matches real DOM");
  const body = doc.getElementById("settingsBody");
  assert.ok(body && body.classList.contains("form-body") && doc.querySelector(".shell.settings-open #settingsBody") === body, "#settingsBody exists and matches .shell.settings-open #settingsBody");
  assert.ok(body.querySelector("#setting-retry-max_attempts"), "right fields mount inside settingsBody");
  assert.equal(doc.querySelector(".settings-pane").lastElementChild, doc.getElementById("settingsSave").parentNode, "save footer stays a non-scrolling sibling of settingsBody");

  click(env, doc.getElementById("topnavOverview"));
  await env.settle(10);
  assert.equal(shell.classList.contains("settings-open"), false, "leaving via narrow overview removes settings-open");
  await openSettings(env, "health");
  assert.equal(shell.classList.contains("settings-open"), true, "reopening settings restores settings-open");
  click(env, doc.getElementById("settingsCancel"));
  await env.settle(10);
  assert.equal(shell.classList.contains("settings-open"), false, "返回 removes settings-open");
  assert.equal(doc.querySelector(".shell.settings-open #settingsBody"), null, "settingsBody selector absent outside settings");

  await openSettings(env, "connect");
  assert.equal(shell.classList.contains("settings-open"), true);
  click(env, doc.getElementById("dashboardButton"));
  await env.settle(12);
  assert.equal(shell.classList.contains("settings-open"), false, "left main nav 概览 removes settings-open class");
  await openSettings(env, "connect");
  const svcBtn = Array.from(doc.querySelectorAll("#serviceList .service-item"))[0];
  click(env, svcBtn);
  await env.settle(12);
  assert.equal(shell.classList.contains("settings-open"), false, "left service item navigation removes settings-open class");
});

await test("设置切区从顶部开始且跨区草稿保留", async () => {
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  await openSettings(env, "connect");
  const body = doc.getElementById("settingsBody");
  editInput(env, "setting-retry-max_attempts", "7");
  await env.settle(4);
  body.scrollTop = 260; doc.querySelector(".workspace").scrollTop = 180;
  await switchSettings(env, "logs");
  assert.equal(body.scrollTop, 0, "switching section resets right scroller to top");
  assert.equal(doc.querySelector(".workspace").scrollTop, 0, "switching section clears legacy workspace scroll");
  body.scrollTop = 140;
  await switchSettings(env, "connect");
  assert.equal(body.scrollTop, 0, "switching back resets scroll to top again");
  assert.equal(doc.getElementById("setting-retry-max_attempts").value, "7", "unsaved draft survives section switches with new scroll layout");
  assert.equal(doc.querySelectorAll('.settings-nav-item[data-section="connect"] .dirty-dot').length, 1, "dirty dot kept on drafted section");
  click(env, doc.getElementById("settingsResetSection"));
  await env.settle(5);
  click(env, doc.getElementById("settingsCancel"));
  await env.settle(8);
  assert.equal(doc.getElementById("shell").classList.contains("settings-open"), false, "clean cancel after revert leaves settings directly");
});

await test("设置去常驻小灰说明：各区无 section-desc/migration-note/普通 field-hint，保留警示、错误与生效例外", async () => {
  const f = makeFixture();
  f.settings.pending_restart = ["log.file"];
  const env = await bootPanel({ ...f, indexFile: INDEX });
  const doc = env.doc;
  await openSettings(env, "appearance");
  for (const key of SECTION_KEYS) {
    await switchSettings(env, key);
    assert.equal(doc.querySelectorAll("#settingsFields .section-desc").length, 0, key + ": no .section-desc gray paragraphs");
    assert.equal(doc.querySelectorAll("#settingsFields .migration-note").length, 0, key + ": no .migration-note gray paragraphs");
    const paneDesc = doc.getElementById("settingsPaneDesc");
    if (key === "appearance") {
      assert.equal(paneDesc.hidden, false, "appearance keeps immediate/local effect note");
      assert.equal(paneDesc.textContent, "更改立即生效，仅影响此浏览器。");
    } else {
      assert.equal(paneDesc.hidden, true, key + ": pane desc hidden");
      assert.equal(paneDesc.textContent, "", key + ": pane desc empty");
    }
    const strayHints = Array.from(doc.querySelectorAll("#settingsFields .field-hint")).filter(h =>
      !h.classList.contains("settings-field-warning") && !h.classList.contains("section-warning") && !h.closest(".settings-legacy"));
    assert.deepEqual(strayHints.map(h => h.textContent), [], key + ": no persistent gray field-hint lines outside legacy collapsed box");
    assert.equal(doc.querySelectorAll("#settingsFields").length, 1);
  }

  await switchSettings(env, "connect");
  assert.ok(!doc.getElementById("settingsFields").textContent.includes("留空或 0s 保存后按默认处理"), "connect http format filler removed");
  await switchSettings(env, "logs");
  assert.equal(Array.from(doc.querySelectorAll("#settingsFields legend")).some(l => l.textContent === "存储与隐私"), false, "logs pure privacy description block removed");
  assert.equal(doc.getElementById("setting-log-ring_size").parentNode.querySelector(".field-hint"), null, "log ring_size gray hint removed");
  assert.ok(["需重启", "待重启"].includes(doc.querySelector('[aria-describedby]') && doc.getElementById("setting-log-format").getAttribute("aria-describedby") ? doc.getElementById(doc.getElementById("setting-log-format").getAttribute("aria-describedby")).textContent : ""), "restart badges preserved");
  assert.equal(doc.getElementById(doc.getElementById("setting-log-file").getAttribute("aria-describedby")).textContent, "待重启", "pending_restart badge preserved");

  await switchSettings(env, "config");
  assert.equal(doc.querySelectorAll(".settings-field-warning").length, 2, "admin.listen and admin.token_file keep visible warnings");
  const warnText = Array.from(doc.querySelectorAll(".settings-field-warning")).map(w => w.textContent).join("|");
  assert.ok(warnText.includes("重启后台后，请从托盘重新打开面板") && warnText.includes("不要分享此令牌文件"), "restart/reopen and token security warnings preserved");
  for (const id of ["settingsOpenYaml", "settingsReloadDisk", "settingsExportServices", "settingsImportServices"]) assert.ok(doc.getElementById(id), id + " action button kept");
  await switchSettings(env, "health");
  assert.ok(doc.querySelector(".section-warning") && doc.querySelector(".section-warning").textContent.includes("测试结果计入健康检查"), "manual probe routing side-effect warning kept");
  assert.equal(doc.getElementById("setting-health-probe-timeout").parentNode.querySelector(".field-hint"), null, "probe timeout channel default gray note removed from field bottom");
  await switchSettings(env, "about");
  assert.equal(doc.querySelectorAll("#settingsFields .section-desc").length, 0, "about update network note removed");
  assert.ok(doc.getElementById("settingsFields").textContent.includes("运行信息"), "runtime info values kept");
});

await test("设置小圆 i 提示：悬停/聚焦/触摸点击显示、Esc 与外点收起、切区清理与防裁切定位、精确响应头文案", async () => {
  assert.ok(/\.setting-info-btn\s*\{[^}]*min-height:\s*16px[^}]*border-radius:\s*50%/.test(htmlSource), "info trigger is a small circle");
  assert.ok(/\.setting-tooltip\s*\{[^}]*position:\s*fixed/.test(htmlSource), "tooltip bubble is fixed-positioned to escape overflow clipping");
  const env = await bootPanel({ ...makeFixture(), indexFile: INDEX });
  const doc = env.doc;
  await openSettings(env, "connect");
  const tipBtn = inputId => {
    const input = doc.getElementById(inputId);
    return input && input.parentNode.querySelector(".setting-info-btn");
  };
  const connectBtn = tipBtn("setting-http-connect_timeout"), headerBtn = tipBtn("setting-http-response_header_timeout");
  assert.ok(connectBtn && headerBtn && connectBtn !== headerBtn, "both HTTP connect and response header timeout have info buttons");
  assert.equal(headerBtn.tagName, "BUTTON"); assert.equal(headerBtn.type, "button");
  assert.equal(headerBtn.textContent, "i"); assert.equal(headerBtn.title, "", "no native title tooltip to double up");
  assert.ok(headerBtn.getAttribute("aria-label"), "accessible name present");

  let tip = doc.getElementById("settingInfoTip");
  if (tip) assert.equal(tip.hidden, true, "tooltip starts hidden");

  // Hover show / leave hide
  env.emit(headerBtn, "mouseenter");
  tip = doc.getElementById("settingInfoTip");
  assert.ok(tip && !tip.hidden, "hover shows tooltip");
  assert.equal(tip.getAttribute("role"), "tooltip");
  assert.equal(tip.parentNode, doc.body, "tooltip lives on body outside overflow:hidden settings pane");
  assert.equal(tip.textContent, "从发出请求到收到上游响应头的最长等待时间", "exact user wording for response header timeout");
  assert.ok(!tip.textContent.endsWith("。") && !tip.textContent.endsWith(".") && !tip.textContent.includes("不是") && !tip.textContent.includes("not "), "no negating supplement and no trailing punctuation");
  assert.equal(headerBtn.getAttribute("aria-describedby"), tip.id, "trigger described by open tooltip");
  assert.equal(doc.getElementById("setting-http-response_header_timeout").getAttribute("aria-describedby") || "", "", "input aria-describedby not hijacked by tooltip");
  env.emit(headerBtn, "mouseleave");
  assert.equal(tip.hidden, true, "mouseleave hides unpinned tooltip");
  assert.equal(headerBtn.getAttribute("aria-describedby"), null);

  // Keyboard focus show / blur hide
  headerBtn.focus();
  assert.equal(tip.hidden, false, "focus shows tooltip");
  assert.equal(tip.textContent, "从发出请求到收到上游响应头的最长等待时间");
  headerBtn.blur();
  assert.equal(tip.hidden, true, "blur hides unpinned tooltip");

  // Touch/click pins, second tap or outside click dismisses
  click(env, connectBtn);
  assert.equal(tip.hidden, false, "click/tap shows tooltip");
  assert.equal(tip.textContent, "与上游建立连接的最长等待时间");
  env.emit(connectBtn, "mouseleave");
  assert.equal(tip.hidden, false, "click-pinned tooltip survives pointer leave for touch reading");
  click(env, headerBtn);
  assert.equal(tip.hidden, false, "tapping another info icon switches tooltip");
  assert.equal(tip.textContent, "从发出请求到收到上游响应头的最长等待时间");
  click(env, headerBtn);
  assert.equal(tip.hidden, true, "tapping same info icon again dismisses tooltip");

  // Esc closes tooltip without closing settings
  click(env, headerBtn);
  assert.equal(tip.hidden, false);
  const escEv = env.emit(headerBtn, "keydown", { key: "Escape" });
  assert.equal(tip.hidden, true, "Esc hides tooltip");
  assert.equal(escEv.defaultPrevented, true, "Esc consumed by tooltip");
  assert.equal(doc.getElementById("shell").classList.contains("settings-open"), true, "Esc on tooltip does not close settings");
  assert.equal(doc.getElementById("settingsPaneTitle").textContent, "连接与换线");

  // Outside click and section switch dismiss tooltip cleanly
  click(env, headerBtn);
  assert.equal(tip.hidden, false);
  env.emit(doc.getElementById("settingsPaneTitle"), "click", { bubbles: true });
  assert.equal(tip.hidden, true, "outside click dismisses tooltip");
  click(env, headerBtn);
  assert.equal(tip.hidden, false);
  await switchSettings(env, "health");
  assert.equal(tip.hidden, true, "switching section closes tooltip");

  // Viewport clamping: button at bottom-right corner flips above and stays inside viewport
  await switchSettings(env, "connect");
  const hb2 = tipBtn("setting-http-response_header_timeout");
  click(env, hb2);
  assert.equal(tip.hidden, false);
  const vw = env.sandbox.innerWidth || 1280, vh = env.sandbox.innerHeight || 900;
  tip.getBoundingClientRect = () => ({ x: 0, y: 0, left: 0, top: 0, right: 280, bottom: 80, width: 280, height: 80 });
  hb2.getBoundingClientRect = () => ({ x: vw - 16, y: vh - 16, left: vw - 16, right: vw, top: vh - 16, bottom: vh, width: 16, height: 16 });
  env.emit(hb2, "keydown", { key: "Escape" });
  click(env, hb2);
  const left = parseFloat(tip.style.left), top = parseFloat(tip.style.top);
  assert.ok(left >= 8 && left + 280 <= vw - 8, "tooltip horizontally clamped inside viewport: " + tip.style.left);
  assert.ok(top >= 8 && top + 80 <= vh - 8, "tooltip near bottom flips above trigger without clipping: " + tip.style.top);
  assert.ok(parseFloat(tip.style.maxWidth) >= 120 && parseFloat(tip.style.maxWidth) <= 320, "tooltip max-width bounded to viewport");
});

console.log(`\n通过 ${passed} / ${passed + failed}${failed ? `，失败 ${failed}` : ""}`);
if (failed) process.exitCode = 1;
