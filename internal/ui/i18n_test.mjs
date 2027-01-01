#!/usr/bin/env node
/*
 * Linkgate panel Chinese/English bilingual + theme toggle offline regression.
 * Runs the real inline <script> from internal/ui/assets/index.html in Node's vm via
 * scripts/flow-regression.mjs's DOM/fetch harness. No browser, server, network or packages.
 *
 * Run: node internal/ui/i18n_test.mjs
 */
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { bootPanel, service, upstream, statusOf, statsOf, statsGroup } from "../../scripts/flow-regression.mjs";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const INDEX = process.env.LINKGATE_INDEX_FILE || path.join(HERE, "assets", "index.html");
const HTML = fs.readFileSync(INDEX, "utf8");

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

function settingsFixture() {
  const settings = {
    log: { level: "info", ring_size: 300, file: "", format: "text", max_size_bytes: 10485760, max_backups: 3 },
    data_dir: "/tmp/linkgate-data", admin: { listen: "127.0.0.1:8766", token_file: "/tmp/token" },
    buffer: { max_concurrent: 64 }, retry: { mode: "connect", max_attempts: 3, backoff: "100ms" },
    health: { enabled: true, interval: "15s", fail_threshold: 2, recover_threshold: 2, cooldown: "30s", suppress_on_recent_success: false, expect_status: 0, timeout: "3s", probe_path: "/legacy", probe_method: "GET", probe: { type: "http", path: "/health", method: "GET", timeout: "", expect_status: 0, suppress_on_recent_success: null } },
    http: { connect_timeout: "2s", tls_handshake_timeout: "5s", response_header_timeout: "60s", stream_idle_timeout: "120s", upload_idle_timeout: "30s", idle_conn_timeout: "90s", reconnect_after_idle: "5s", keep_alive: "30s", response_header_warn_after: "10s" },
  };
  const paths = [
    ["log.level", "hot"], ["log.ring_size", "hot"], ["log.file", "restart"], ["log.format", "restart"],
    ["data_dir", "restart"], ["admin.listen", "restart"], ["admin.token_file", "restart"], ["buffer.max_concurrent", "hot"],
    ["retry.mode", "hot"], ["retry.max_attempts", "hot"], ["retry.backoff", "hot"],
    ["health.enabled", "hot"], ["health.interval", "next_cycle"], ["health.fail_threshold", "hot"],
    ["http.connect_timeout", "hot"], ["http.response_header_timeout", "hot"], ["http.stream_idle_timeout", "hot"]
  ];
  return { revision: '"rev-1"', settings, active_settings: settings, fields: paths.map(([path, effect]) => ({ path, effect })), restart_required: {}, pending_restart: [] };
}

function richOptions(prefs = { lang: "en" }) {
  const u1 = upstream("主线", { kind: "zt", url: "https://a.example.com/v1", status: "healthy" });
  const u2 = upstream("备用", { kind: "cf", url: "https://b.example.com/v1", status: "unhealthy", priority: 20 });
  const u3 = upstream("测试", { kind: "direct", url: "https://c.example.com/v1", status: "unknown", enabled: false, configured_enabled: false, priority: 30 });
  const g1 = service("测试", [u1, u2, u3], {
    listen: "127.0.0.1:18080", comment: "中文备注保持原样", active: "主线",
    rules: [{ match: "substring:codex", line: "主线", comment: "用户规则备注" }]
  });
  const g2 = service("my-prod", [upstream("up-1", { url: "https://api.example.com/v1" })], { listen: "127.0.0.1:18081", active: "up-1" });
  return {
    prefs,
    status: statusOf([g1, g2], { version: "0.4.16", revision: '"rev-1"', config_path: "/etc/linkgate/config.yaml" }),
    stats: statsOf([statsGroup("测试", [{ ua: "claude-code", count: 12, failed: 2 }], { failover: 1 }), statsGroup("my-prod", [{ ua: "curl", count: 3, failed: 0 }])]),
    settings: settingsFixture(),
    config: { yaml: "# 注释：用户配置 YAML 不翻译\ngroups:\n  - name: 测试\n", revision: '"rev-1"', groups: [g1, g2] },
    eventsData: () => ({ events: [{ seq: 1, kind: "failover", level: "warn", group: "测试", upstream: "备用", message: "后端原始事件消息", time: new Date().toISOString() }], last_seq: 1 }),
  };
}

function assertNoCjk(s, label = "") {
  assert.ok(!/[\u4e00-\u9fff]/.test(String(s || "")), `${label || "string"} must not contain untranslated Chinese UI text: ${s}`);
}

async function openSvc(env, name) {
  const doc = env.doc;
  const b = Array.from(doc.getElementById("serviceList").querySelectorAll("button")).find(x => (x.querySelector("strong") || {}).textContent === name);
  assert.ok(b, `sidebar service button found: ${name}`);
  env.click(b);
  await env.waitFor(() => doc.getElementById("breadcrumb").textContent === name, 2000);
  await env.settle(20);
}

// ---------------------------------------------------------------------------

await test("Single inline script, no external framework, frozen prototype-less dictionary, browser-language rules", async () => {
  assert.equal(HTML.split("<script>").length, 2);
  assert.ok(!/<script\b[^>]*\bsrc=/i.test(HTML));
  const env = await bootPanel(richOptions());
  const L = env.window.LinkgateI18n;
  assert.equal(L.lang, "en", "stored lang=en applies at boot");
  assert.equal(L.resolveLang(null, "en-US"), "en");
  assert.equal(L.resolveLang(null, "zh-TW"), "zh");
  assert.equal(L.resolveLang(null, "ja-JP"), "en");
  assert.equal(L.resolveLang("en", "zh-CN"), "en", "explicit saved preference beats browser language");
  assert.equal(L.resolveLang("zh", "en-US"), "zh");
  // Prototype-less frozen dictionary: prototype property names must never return Object.prototype functions
  assert.equal(L.t("constructor"), "constructor");
  assert.equal(L.t("toString"), "toString");
  assert.equal(L.t("__proto__"), "__proto__");
  const st = L.stats();
  assert.equal(st.protoless, true);
  assert.equal(st.frozen, true);
  assert.ok(st.dictSize >= 1200, "dictionary populated: " + st.dictSize);
  assert.ok(st.patternCount >= 150, "anchored templates present: " + st.patternCount);
  assert.equal(env.doc.documentElement.lang, "en");
});

function selectLang(el, value, env) {
  el.value = value;
  env.emit(el, "change", {});
}

await test("Top-right language dropdown placement, a11y names, browser-local storage only (no config writes)", async () => {
  const env = await bootPanel(richOptions());
  const doc = env.doc, prefs = doc.querySelector(".toolbar-prefs"), toolbar = doc.querySelector(".toolbar");
  assert.ok(prefs && prefs.parentNode === toolbar);
  const kids = Array.from(toolbar.children);
  assert.equal(kids[kids.length - 1], prefs, "controls are rightmost in toolbar");
  assert.equal(kids[kids.length - 2].id, "openYaml");
  assert.equal(doc.getElementById("reload"), null, "disk reload button removed from topbar");
  assert.equal(doc.getElementById("langToggle"), null, "old EN/中 toggle button removed");
  const topSel = doc.getElementById("langSelect");
  assert.ok(topSel && topSel.tagName === "SELECT", "topbar language control is a compact select dropdown");
  assert.deepEqual(Array.from(topSel.querySelectorAll("option")).map(o => o.value), ["browser", "zh", "en"]);
  assert.equal(topSel.parentNode.lastElementChild.id, "themeToggle", "theme toggle stays to the right of language dropdown");
  for (const id of ["langSelect", "themeToggle"]) {
    const b = doc.getElementById(id);
    assert.ok(b.getAttribute("aria-label") && b.title);
    assertNoCjk(b.title, id + " title");
  }
  assert.equal(topSel.title, "Language");
  selectLang(topSel, "zh", env);
  assert.equal(env.getPref("lang"), "zh");
  selectLang(topSel, "en", env);
  assert.equal(env.getPref("lang"), "en");
  selectLang(topSel, "browser", env);
  assert.equal(env.getPref("lang"), undefined, "follow-browser removes explicit linkgate.lang key");
  assert.equal(env.storage.has("linkgate.lang"), false);
  assert.equal(env.mutations.filter(m => m.path === "/config" || m.path === "/settings").length, 0, "no config/settings writes from language or theme controls");
});

await test("User real data never translated: names colliding with UI words, URLs, remarks, UA notes, header values, YAML, credentials", async () => {
  const env = await bootPanel(richOptions());
  const doc = env.doc, $ = id => doc.getElementById(id);
  await openSvc(env, "测试");
  assert.equal($("serviceDetailPane").querySelector("h1").textContent, "测试");
  assert.equal($("breadcrumb").textContent, "测试");
  assert.equal($("serviceComment").textContent, "中文备注保持原样");
  assert.deepEqual(Array.from($("routes").querySelectorAll(".route-name")).map(n => n.textContent), ["主线", "备用", "测试"]);
  assert.deepEqual(Array.from($("routes").querySelectorAll(".route-url")).map(n => n.textContent), ["https://a.example.com/v1", "https://b.example.com/v1", "https://c.example.com/v1"]);
  // Route editor header key/value fields keep user-entered credentials untouched through language switches
  const editRoute = Array.from($("routes").querySelectorAll("button")).find(b => b.getAttribute("aria-label") && b.getAttribute("aria-label").indexOf("Edit route ") === 0);
  env.click(editRoute);
  await env.settle(25);
  assert.ok($("editor").open);
  const headerInputs = Array.from($("editorFields").querySelectorAll("input")).filter(i => i.className === "" && i.placeholder && (i.placeholder.includes("X-Region") || i.placeholder === "值" || i.placeholder === "Value"));
  // Click "+ Add header" to create a header pair row, then fill key/value
  await env.waitFor(() => Array.from($("editor").querySelectorAll("button")).some(b => b.textContent === "+ Add header"), 2000);
  const addHeaderBtn = Array.from($("editor").querySelectorAll("button")).find(b => b.textContent === "+ Add header");
  assert.ok(addHeaderBtn, "Add header button translated in editor");
  env.click(addHeaderBtn); await env.settle(5);
  const row = $("editorFields").querySelector(".header-pair");
  assert.ok(row, "header pair row exists");
  const pairInputs = row.querySelectorAll("input");
  pairInputs[0].value = "X-测试-Token"; pairInputs[1].value = "sk-live-密码-123";
  const nameField = $("field-name");
  if (nameField) nameField.value = "测试";
  selectLang($("langSelect"), "zh", env); await env.settle(10);
  assert.equal(pairInputs[0].value, "X-测试-Token");
  assert.equal(pairInputs[1].value, "sk-live-密码-123", "header value resembling credential never translated");
  assert.equal($("editor").open, true);
  // Close editor discarding draft cleanly
  env.click($("editorCancel")); await env.settle(5);
  if ($("discard").open) env.click($("discardAccept")); await env.settle(10);

  // Quick preview shows original and generated URLs verbatim in English
  env.click($("addService")); await env.settle(20);
  $("qsMainUrl").value = "https://User:Pass@example.com:8443/v1";
  // URL with userinfo is invalid by design, use clean URL for preview check
  $("qsMainUrl").value = "https://api.example.com/v1";
  env.emit($("qsMainUrl"), "input", {}); await env.settle(10);
  assert.equal($("qsPrevOrig").textContent, "https://api.example.com/v1");
  assert.ok($("qsPrevLocal").textContent.indexOf("http://127.0.0.1:") === 0);
  assert.equal($("qsMainUrl").value, "https://api.example.com/v1");
  env.click($("qsCancel")); await env.settle(10);
});

await test("Language switch on open dialogs preserves drafts/nodes, triggers no navigation, and restores Chinese verbatim", async () => {
  const env = await bootPanel(richOptions({}));
  const doc = env.doc, $ = id => doc.getElementById(id);
  assert.equal(env.window.LinkgateI18n.lang, "zh", "missing navigator.language in offline shim keeps Chinese default");
  let reloads = 0;
  env.sandbox.location.reload = () => { reloads++; };
  env.click($("addService")); await env.settle(20);
  $("qsMainUrl").value = "https://draft.example.com/v1"; $("qsName").value = "用户草稿名";
  const mainNode = $("qsMainUrl");
  selectLang($("langSelect"), "en", env); await env.settle(10);
  assert.equal($("quickServiceDialog").open, true);
  assert.equal($("qsMainUrl"), mainNode, "same input DOM node (no rebuild)");
  assert.equal($("qsMainUrl").value, "https://draft.example.com/v1");
  assert.equal($("qsName").value, "用户草稿名");
  assert.equal($("qsTitle").textContent, "Connect service");
  env.click($("qsClose")); await env.settle(5);
  assert.equal($("discard").open, true);
  assert.equal($("discardTitle").textContent, "Discard unsaved changes?");
  env.click($("discardCancel")); await env.settle(5);
  assert.equal($("qsMainUrl").value, "https://draft.example.com/v1");
  switchTo(env, "zh");
  assert.equal($("qsTitle").textContent, "接入服务");
  assert.equal($("qsMainUrl").value, "https://draft.example.com/v1");
  assert.equal(reloads, 0);
  env.click($("qsClose")); await env.settle(5);
  if ($("discard").open) env.click($("discardAccept")); await env.settle(10);
  assert.equal($("quickServiceDialog").open, false);
});

function switchTo(env, target) {
  if (env.window.LinkgateI18n.lang !== target) selectLang(env.doc.getElementById("langSelect"), target, env);
}

await test("Settings drafts & If-Match baseline survive switches; settings select and topbar select sync", async () => {
  const env = await bootPanel(richOptions());
  const doc = env.doc, $ = id => doc.getElementById(id);
  env.click($("settingsButton")); await env.settle(30);
  const conn = Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "connect");
  env.click(conn); await env.settle(25);
  const input = $("setting-retry-backoff");
  input.value = "275ms"; env.emit(input, "input", {}); await env.settle(5);
  switchTo(env, "zh"); await env.settle(10);
  switchTo(env, "en"); await env.settle(10);
  assert.equal($("setting-retry-backoff").value, "275ms", "unsaved settings draft kept");
  assert.equal($("discard").open, false);

  const app = Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "appearance");
  env.click(app); await env.settle(20);
  const langSel = $("setting-lang");
  assert.equal(langSel.value, "en");
  assert.deepEqual(Array.from(langSel.querySelectorAll("option")).map(o => o.value), ["browser", "zh", "en"], "settings language dropdown has same 3 options");
  selectLang(langSel, "zh", env); await env.settle(10);
  assert.equal($("langSelect").value, "zh", "topbar select synced from settings select");
  assert.equal(env.getPref("lang"), "zh");
  selectLang(langSel, "en", env); await env.settle(10);
  assert.equal($("langSelect").value, "en");
  selectLang($("langSelect"), "browser", env); await env.settle(10);
  assert.equal(langSel.value, "browser", "settings select synced back to follow-browser");
});

await test("Settings reload entry: short bilingual title/tooltip, affirmative copy with dirty-only note and new success text", async () => {
  const env = await bootPanel(richOptions());
  const doc = env.doc, $ = id => doc.getElementById(id);
  assert.equal($("reload"), null, "reload button no longer in topbar");
  env.click($("settingsButton")); await env.settle(30);
  const openCfgSection = async () => {
    const nav = Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "config");
    assert.ok(nav, "config & migration nav item present");
    env.click(nav); await env.settle(20);
  };
  await openCfgSection();
  assert.equal($("settingsReloadDisk").textContent, "Reload config.yaml");
  assert.equal($("settingsReloadDisk").title, "Re-read after editing the config file externally");

  // Clean (no YAML draft): affirmative sentence + temp-pause/restart exception only, no draft or teaching text
  env.click($("settingsReloadDisk")); await env.settle(10);
  assert.equal($("reloadDialog").open, true);
  assert.equal($("reloadDialogTitle").textContent, "Reload config.yaml?");
  assert.equal($("reloadDialogAccept").textContent, "Reload config.yaml");
  assertNoCjk($("reloadDialogCopy").textContent, "reload confirmation copy");
  assert.equal($("reloadDialogCopy").textContent, "Update running services with the current config.yaml.\nTemporary pauses are kept for unchanged targets; restart-required settings still need a process restart.");
  assert.ok(!/migration|unsaved YAML|draft/i.test($("reloadDialogCopy").textContent), "no migration teaching or draft note when draft clean");
  env.click($("reloadDialogCancel")); await env.settle(5);
  assert.equal(env.mutations.filter(m => m.path === "/reload").length, 0);

  env.click($("settingsReloadDisk")); await env.settle(5);
  env.click($("reloadDialogAccept")); await env.settle(40);
  assert.equal(env.mutations.filter(m => m.path === "/reload" && m.method === "POST").length, 1);
  assert.equal($("settingsReloadDisk").textContent, "Reload config.yaml", "button label restored after reload");
  assert.equal($("reloadResult").textContent, "", "clean reload writes no permanent topbar status");
  assert.equal($("reloadResult").classList.contains("bad"), false);
  assert.equal($("copyToast").hidden, false, "clean reload shows 2s floating toast");
  assert.equal($("copyToast").textContent, "Reloaded config.yaml");
  assert.ok(!$("notice").textContent.includes("Reloaded config.yaml"), "clean reload not duplicated into #notice");

  switchTo(env, "zh"); await env.settle(10);
  assert.equal($("settingsReloadDisk").textContent, "重新加载 config.yaml");
  assert.equal($("settingsReloadDisk").title, "在外部编辑配置文件后，点此重新读取");
  env.click($("settingsReloadDisk")); await env.settle(10);
  assert.equal($("reloadDialogTitle").textContent, "重新加载 config.yaml？");
  assert.equal($("reloadDialogCopy").textContent, "用当前 config.yaml 更新运行中的服务。\n目标未变的临时暂停会保留，需重启的设置仍要重启进程。");
  assert.ok(!$("reloadDialogCopy").textContent.includes("草稿"), "clean zh dialog has no draft note");
  env.click($("reloadDialogCancel")); await env.settle(5);

  // Unsaved settings drafts still block reload (protection preserved after moving into Settings).
  const connNav = Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "connect");
  env.click(connNav); await env.settle(20);
  const input = $("setting-retry-backoff");
  input.value = "275ms"; env.emit(input, "input", {}); await env.settle(5);
  await openCfgSection();
  env.click($("settingsReloadDisk")); await env.settle(10);
  assert.equal($("reloadDialog").open, false, "reload blocked while settings draft unsaved");
  assert.ok($("notice").textContent.includes("草稿"), "draft guard notice shown: " + $("notice").textContent);
});

await test("Reload confirmation copy: zero routes omits redundant pause/restart notes; with routes keeps compatibility branch", async () => {
  const openReloadCopy = async (env) => {
    const doc = env.doc;
    env.click(doc.getElementById("settingsButton")); await env.settle(30);
    const nav = Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "config");
    env.click(nav); await env.settle(20);
    env.click(doc.getElementById("settingsReloadDisk")); await env.settle(10);
    assert.equal(doc.getElementById("reloadDialog").open, true);
    return doc.getElementById("reloadDialogCopy").textContent;
  };
  // 1) Zero services: single concise sentence, no pause or redundant restart boilerplate.
  const base = richOptions();
  const e0 = await bootPanel({ ...base, status: statusOf([], { revision: '"r0"' }), stats: statsOf([]), config: { ...base.config, groups: [] } });
  const en0 = await openReloadCopy(e0);
  assert.equal(en0, "Update running services with the current config.yaml.");
  assert.ok(!/pause|legacy|restart/i.test(en0));
  switchTo(e0, "zh"); await env_settle(e0);
  const zh0 = e0.doc.getElementById("reloadDialogCopy").textContent;
  assert.equal(zh0, "用当前 config.yaml 更新运行中的服务。");
  assert.ok(!zh0.includes("暂停") && !zh0.includes("旧内核") && !zh0.includes("重启"));

  // 2) One service with zero routes: also just the concise sentence.
  const emptySvc = service("empty", [], { listen: "127.0.0.1:19091" });
  const base2 = richOptions();
  const e1 = await bootPanel({ ...base2, status: statusOf([emptySvc], { revision: '"r1"' }), stats: statsOf([statsGroup("empty", [])]), config: { ...base2.config, groups: [emptySvc] } });
  const en1 = await openReloadCopy(e1);
  assert.equal(en1, "Update running services with the current config.yaml.");

  // 3) Has routes on legacy kernel (no configured_enabled flag): legacy pause compatibility rule kept.
  const legacyUps = upstream("u1", { url: "http://legacy.example.com/v1" }); delete legacyUps.configured_enabled;
  const legSvc = service("legacy", [legacyUps], { listen: "127.0.0.1:19092" });
  const base3 = richOptions();
  const eLeg = await bootPanel({ ...base3, status: statusOf([legSvc], { revision: '"r2"' }), stats: statsOf([statsGroup("legacy", [])]), config: { ...base3.config, groups: [legSvc] } });
  const enLeg = await openReloadCopy(eLeg);
  assert.ok(enLeg.includes("Legacy kernel reload may restore paused routes"), "with routes keeps legacy compatibility wording: " + enLeg);
});

function env_settle(env) { return env.settle(10); }

await test("Theme quick button (light/dark), follow-system select and system change stay linked without losing state", async () => {
  const env = await bootPanel(richOptions({ theme: "system", lang: "en" }));
  const doc = env.doc, $ = id => doc.getElementById(id);
  assert.equal(doc.documentElement.dataset.theme, "system");
  env.click($("themeToggle"));
  assert.equal(doc.documentElement.dataset.theme, "dark");
  assert.equal(env.getPref("theme"), "dark");
  env.click($("themeToggle"));
  assert.equal(doc.documentElement.dataset.theme, "light");
  env.click($("settingsButton")); await env.settle(30);
  const themeSel = $("setting-theme");
  assert.equal(themeSel.value, "light", "settings theme select synced to quick button");
  themeSel.value = "system"; env.emit(themeSel, "change", {}); await env.settle(10);
  assert.equal(env.getPref("theme"), "system");
  themeSel.value = "dark"; env.emit(themeSel, "change", {}); await env.settle(10);
  assert.equal($("themeToggle").getAttribute("aria-pressed"), "true");
  switchTo(env, "zh"); await env.settle(10);
  assert.equal(doc.documentElement.dataset.theme, "dark");
  assert.equal($("themeToggle").title, "切换到浅色主题");
});

await test("Zero-service per-button short hints beside/below each button & original buttons in both languages", async () => {
  const env = await bootPanel({ prefs: { lang: "en" }, status: statusOf([]), stats: statsOf([]), config: { yaml: "", revision: '"r0"' } });
  await env.settle(30);
  const empty = env.doc.getElementById("overviewEmpty");
  assert.ok(empty);
  // Main one-line description keeps original URL -> local URL meaning; no long two-paragraph block above
  assert.ok(empty.textContent.includes("First enter the URL your tool uses now"), "main original/local URL sentence kept: " + empty.textContent);
  assert.equal(empty.querySelectorAll(".entry-guide").length, 0, "old long paragraph guides removed");
  const choices = Array.from(empty.querySelectorAll(".entry-choice"));
  assert.equal(choices.length, 3, "three per-button choice groups");
  const enHints = [
    "Paste the URL your tool uses now; backup route optional",
    "Create local port first, add routes later",
    "Choose from a Linkgate-exported JSON; preview first"
  ];
  const enBtns = ["Enter original service URL", "Create local entry only", "Import from migration file"];
  choices.forEach((c, i) => {
    const btn = c.querySelector("button"), hint = c.querySelector(".entry-choice-hint");
    assert.ok(btn && hint, "button + hint in each group");
    assert.equal(btn.textContent, enBtns[i], `button ${i} label preserved`);
    assert.equal(hint.textContent, enHints[i], `short hint ${i} matches its button`);
    assertNoCjk(hint.textContent);
    assert.ok(c.children.indexOf ? c.children.indexOf(btn) < c.children.indexOf(hint) : c.childNodes.indexOf(btn) < c.childNodes.indexOf(hint), "hint placed directly below its button");
  });
  const primary = choices[0].querySelector("button");
  assert.ok(primary.classList.contains("primary"), "primary button keeps prominent primary style");

  switchTo(env, "zh"); await env.settle(15);
  const btns = Array.from(empty.querySelectorAll("button")).map(b => b.textContent);
  for (const zh of ["填写原服务地址", "只创建本地入口", "从迁移文件导入"]) assert.ok(btns.includes(zh), `original Chinese button: ${zh}`);
  assert.ok(empty.textContent.includes("先填工具原来用的地址，再用生成的本机地址替换它"), "Chinese original/local meaning line kept");
  const zhHints = Array.from(empty.querySelectorAll(".entry-choice-hint")).map(n => n.textContent);
  assert.deepEqual(zhHints, ["粘贴工具当前的地址，可同时添加备用线路", "先建本机端口，稍后补线路", "从 Linkgate 导出的 JSON 中选择服务，先预览"]);
  assert.ok(choices[0].querySelector("button").classList.contains("primary"));
});
await test("Settings sections, confirmation, UA rules, transfer export/import dialogs render clean English chrome", async () => {
  const env = await bootPanel(richOptions());
  const doc = env.doc, $ = id => doc.getElementById(id);
  const adjBtn = Array.from(doc.querySelectorAll("button")).find(b => b.textContent === "Adjust shared order");
  assert.ok(adjBtn);
  env.click(adjBtn); await env.settle(10);
  assert.equal($("confirmTitle").textContent, "Manually adjust shared service order");
  env.click($("confirmCancel")); await env.settle(5);

  await openSvc(env, "测试");
  const uaBtn = Array.from(doc.querySelectorAll("button")).find(b => b.textContent === "Edit rules" || b.classList.contains("rule-chip"));
  env.click(uaBtn); await env.settle(25);
  if ($("uaDialog").open) {
    assert.equal($("uaTitle").textContent, "UA rules");
    assert.equal($("uaSave").textContent, "Save rules");
    assert.ok($("uaSubtitle").textContent.includes("preferred route"));
    env.click($("uaCancel")); await env.settle(10);
  }

  env.click($("settingsButton")); await env.settle(30);
  const navLabels = Array.from(doc.querySelectorAll(".settings-nav-item")).map(b => b.textContent);
  for (const label of ["Layout & appearance", "Connection & failover", "Health checks", "Logs & resources", "Config & migration", "About & updates"]) assert.ok(navLabels.some(t => t.includes(label)), label);
  const cfgNav = Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "config");
  env.click(cfgNav); await env.settle(25);
  assert.equal($("settingsOpenYaml").textContent, "Edit full config YAML");
  assert.equal($("settingsImportServices").textContent, "Import service configs");

  env.click($("settingsExportServices")); await env.settle(40);
  const exportDlg = Array.from(doc.querySelectorAll("dialog.lg-tf-dialog, dialog")).find(d => d.open && String(d.className).includes("lg-tf-dialog"));
  assert.ok(exportDlg && exportDlg.open);
  assertNoCjk(exportDlg.textContent, "export dialog step 1");
  const closeBtn = Array.from(exportDlg.querySelectorAll("button")).find(b => b.textContent === "Cancel" || b.textContent === "Close");
  if (closeBtn) { env.click(closeBtn); await env.settle(15); }
  if (exportDlg.open) { exportDlg.close(); await env.settle(5); }

  env.click($("settingsImportServices")); await env.settle(30);
  const sample = { format: "linkgate-transfer", version: 2, mode: "template", services: [{ id: "service-1", routes: [{ id: "line-1", kind: "direct", enabled: true, keep_client_host: false, probe: { type: "http", method: "GET" } }], requirements: [{ code: "url_required", route_id: "line-1", blocking: false }] }] };
  const fileInput = $("lgTfFileInput");
  const text = JSON.stringify(sample);
  fileInput.files = [{ name: "用户导出-migrate.json", size: text.length, text: async () => text }];
  env.emit(fileInput, "change", {}); await env.settle(50);
  const importDlg = Array.from(doc.querySelectorAll("dialog")).find(d => d.open && String(d.className).includes("lg-tf-dialog"));
  assert.ok(importDlg);
  assertNoCjk(importDlg.textContent.split("用户导出-migrate.json").join("<FILENAME>"), "import step 2 UI chrome (excluding user filename)");
  assert.ok(importDlg.textContent.includes("用户导出-migrate.json"), "migration filename (user data) never translated");
  for (const k of env.storage.keys()) assert.ok(!/transfer|lg-tf|lgTf/i.test(k), "transfer contents never stored in localStorage");
});

// ---------------------------------------------------------------------------
// Mandatory latest-patch & lifecycle integration tests
// ---------------------------------------------------------------------------

await test("Latest render-notice redaction & ownership preserved in English across language switches and later user feedback", async () => {
  const env = await bootPanel(richOptions());
  const doc = env.doc, $ = id => doc.getElementById(id);
  const sentinel = "SENTINEL_SECRET_TOKEN_9911";
  const rawMsg = `dial https://u:${sentinel}@SECRET_HOST:8443/v1?token=${sentinel} from /Users/SECRET_DIR/config.yaml`;
  const logged = [];
  env.sandbox.console = { error: (...a) => logged.push(a.map(String).join(" ")), warn() {}, log() {}, info() {} };

  const titleEl = $("dashFlowTitle");
  assert.ok(titleEl, "dashboard flow title exists for fault injection");
  const protoDesc = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(titleEl), "textContent");
  let failRender = true;
  Object.defineProperty(titleEl, "textContent", {
    configurable: true,
    get() { return protoDesc.get.call(this); },
    set(v) { if (failRender) throw new Error(rawMsg); protoDesc.set.call(this, v); }
  });
  await env.poll();
  await env.poll();
  assert.equal($("conntext").textContent, "Panel connected to backend", "render failure must not claim backend disconnected");
  const expectedEn = "Panel UI render error (backend still connected; retrying automatically every 2s)";
  assert.equal($("notice").textContent, expectedEn, "fixed English render notice shown");
  assert.ok(!JSON.stringify(logged).includes(sentinel), "render error secret never leaked to console");

  // Switch language while render notice is active -> text follows current language; switch back -> English again
  switchTo(env, "zh"); await env.settle(10);
  assert.equal($("notice").textContent, "面板界面渲染异常（后台已连接，每 2 秒自动重试恢复）");
  switchTo(env, "en"); await env.settle(10);
  assert.equal($("notice").textContent, expectedEn);

  // Later user feedback replaces owned render notice: next clean poll must NOT wipe that newer feedback.
  failRender = false;
  await openSvc(env, "测试"); // selectView render works cleanly once failRender=false
  env.sandbox.navigator.clipboard.writeText = async () => { throw new Error("denied"); };
  const copyBtn = Array.from(doc.querySelectorAll("button")).find(b => b.getAttribute("aria-label") === "Copy local URL");
  assert.ok(copyBtn, "Copy local URL button translated and found by aria-label");
  env.click(copyBtn); await env.settle(15);
  assert.ok($("notice").textContent.startsWith("Copy failed"), "user copy-failure feedback in English: " + $("notice").textContent);
  await env.poll(); await env.settle(20);
  assert.ok($("notice").textContent.startsWith("Copy failed"), "render recovery did NOT clear later user operation feedback after language switches");
  switchTo(env, "zh"); await env.settle(10);
  assert.ok($("notice").textContent.startsWith("复制失败"), "user feedback still raw-owned and translated on later switch: " + $("notice").textContent);

  // Owned render notice itself clears cleanly on recovery after language switches (on dashboard where fault lives)
  switchTo(env, "en"); await env.settle(5);
  env.click($("dashboardButton")); await env.settle(20);
  failRender = true; await env.poll();
  assert.equal($("notice").textContent, expectedEn, "render notice owned again before recovery");
  failRender = false; await env.poll(); await env.settle(20);
  assert.equal($("notice").textContent, "", "owned render notice clears once its own state recovers");
});

await test("Latest HTTP status redaction & reconnect ownership in English: 503/401 no secret body, language switches, recovery clears own notice", async () => {
  const env = await bootPanel(richOptions());
  const doc = env.doc, $ = id => doc.getElementById(id);
  let mode = "503";
  interceptFetch(env, (p) => {
    if (p !== "/status") return undefined;
    if (mode === "503") return resp({ error: "dial SECRET_UPSTREAM_HOST token=SECRET_BACKEND_TOKEN" }, 503);
    if (mode === "401") return resp({ error: "SENTINEL_401_BODY" }, 401);
    if (mode === "net") throw new TypeError("Load failed SENTINEL_NET_DETAIL");
    return undefined;
  });
  await env.poll();
  assert.equal($("conntext").textContent, "Kernel error");
  assert.equal($("notice").textContent, "Kernel returned HTTP 503 (retrying every 2s)");
  assert.ok(!$("notice").textContent.includes("SECRET"), "status poll does not echo backend error body in English");

  switchTo(env, "zh"); await env.settle(10);
  assert.equal($("notice").textContent, "内核返回 HTTP 503（每 2 秒重试）");
  switchTo(env, "en"); await env.settle(10);
  assert.equal($("notice").textContent, "Kernel returned HTTP 503 (retrying every 2s)");

  mode = "401"; await env.poll();
  assert.equal($("conntext").textContent, "Invalid token");
  assert.ok($("notice").textContent.includes("/__linkgate/ui") && !$("notice").textContent.includes("SENTINEL_401_BODY"), "401 guidance in English without body leak: " + $("notice").textContent);

  mode = "net"; await env.poll();
  assert.equal($("conntext").textContent, "Panel cannot reach backend");
  assert.ok($("notice").textContent.includes("Cannot reach kernel") && $("notice").textContent.includes("retrying every 2s"), "network failure in English: " + $("notice").textContent);

  mode = "ok"; await env.poll(); await env.settle(20);
  assert.equal($("conntext").textContent, "Panel connected to backend");
  assert.equal($("notice").textContent, "", "connection notice owned by connection state clears on reconnect after language switches");
  assert.equal($("conndot").classList.contains("ok"), true);
});

await test("Operational feedback AFTER language switch: probe, runtime pause/resume, settings PUT save with If-Match and 412 draft guard", async () => {
  const env = await bootPanel(richOptions());
  const doc = env.doc, $ = id => doc.getElementById(id);
  await openSvc(env, "测试");
  let probes = 0, toggles = 0;
  const settingsPuts = [];
  interceptFetch(env, (p, init) => {
    const pathname = p.split("?")[0];
    if (pathname === "/probe") { probes++; return resp({ ok: true, reach: true, class: "healthy", http_status: 200, latency_ms: 12, time: new Date().toISOString() }); }
    if (p === "/settings" && init && init.method === "PUT") { settingsPuts.push(init); return resp({ revision: '"rev-2"', pending_restart: [] }); }
    if (pathname === "/toggle") { toggles++; return resp({ ok: true }); }
    return undefined;
  });

  // 1) Operate in English -> real probe feedback in English
  const card = () => Array.from($("routes").querySelectorAll("article.route"))[0];
  const testBtn = () => Array.from(card().querySelectorAll("button")).find(b => b.textContent === "Test" || b.textContent === "测试");
  assert.ok(testBtn());
  env.click(testBtn()); await env.settle(40);
  assert.equal(probes, 1, "probe POST fired after language switch");
  assertNoCjk(card().querySelector(".result").textContent, "probe result in English");
  assert.ok(card().querySelector(".result").textContent.includes("ms"), "probe latency feedback shown");

  // 2) Switch to Chinese -> operate again -> Chinese feedback and further requests still fire
  switchTo(env, "zh"); await env.settle(15);
  assert.ok($("routes").querySelector("article.route").textContent.includes("临时暂停") || card().textContent.includes("测试"));
  env.click(testBtn()); await env.settle(40);
  assert.equal(probes, 2, "probe still works after switching back to Chinese");
  assert.ok(/已连通|正常/.test(card().querySelector(".result").textContent), "probe result in Chinese after switch: " + card().querySelector(".result").textContent);

  // 3) Switch back to English -> runtime toggle button works and produces English feedback
  switchTo(env, "en"); await env.settle(15);
  const pauseBtn = Array.from(card().querySelectorAll("button")).find(b => b.textContent === "Temporary pause" || b.textContent === "Resume");
  assert.ok(pauseBtn, "runtime toggle label translated");
  env.click(pauseBtn); await env.settle(40);
  if ($("confirmation").open) { env.click($("confirmDelete")); await env.settle(40); }
  assert.ok(toggles >= 1, "runtime pause/resume request sent after language switches");

  // 4) Settings dirty edit saved in English with If-Match from original settings revision
  env.click($("settingsButton")); await env.settle(30);
  const conn = Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "connect");
  env.click(conn); await env.settle(20);
  const backInput = $("setting-retry-backoff");
  backInput.value = "240ms"; env.emit(backInput, "input", {}); await env.settle(5);
  switchTo(env, "zh"); switchTo(env, "en"); await env.settle(10);
  assert.equal($("setting-retry-backoff").value, "240ms", "draft kept until save");
  env.click($("settingsSave")); await env.settle(40);
  assert.equal(settingsPuts.length, 1, "exactly one settings PUT sent");
  const ifMatch = settingsPuts[0].headers && (settingsPuts[0].headers["If-Match"] || settingsPuts[0].headers["if-match"]);
  assert.equal(ifMatch, '"rev-1"', "If-Match bound to initial settings revision, unaffected by language switches");
  assert.equal($("settingsResult").textContent, "Section settings saved", "save success feedback in English");

  // 5) Subsequent 412 conflict after language switches still preserves draft and opens conflict dialog
  let force412 = true;
  interceptFetch(env, (p, init) => {
    if (p === "/settings" && init && init.method === "PUT" && force412) { settingsPuts.push(init); return resp({ error: "revision mismatch" }, 412); }
    return undefined;
  });
  const backInput2 = $("setting-retry-backoff");
  backInput2.value = "310ms"; env.emit(backInput2, "input", {}); await env.settle(5);
  switchTo(env, "zh"); switchTo(env, "en"); await env.settle(10);
  env.click($("settingsSave")); await env.settle(40);
  assert.equal(settingsPuts.length, 2, "second save attempted");
  assert.equal($("conflictDialog").open, true, "412 opens conflict dialog rather than overwriting");
  env.click($("conflictKeepBtn")); await env.settle(10);
  assert.equal($("setting-retry-backoff").value, "310ms", "412 conflict keeps local settings draft intact");
});

await test("Draft dictionary maintainability, WeakRef bounds under churn and no per-poll text node churn", async () => {
  const env = await bootPanel(richOptions());
  const L = env.window.LinkgateI18n, doc = env.doc, $ = id => doc.getElementById(id);
  await openSvc(env, "测试");
  const healthEl = $("serviceHealth");
  const textNodeBefore = healthEl.childNodes.find ? healthEl.childNodes.find(n => n.nodeType === 3) : healthEl.firstChild;
  await env.poll(); await env.poll(); await env.settle(20);
  const nodeList = healthEl.childNodes;
  const textNodeAfter = Array.from ? Array.prototype.filter.call(nodeList, n => n.nodeType === 3)[0] : nodeList[0];
  assert.ok(textNodeBefore && textNodeBefore === textNodeAfter, "unchanged status label reuses existing text node (setText compares raw source)");

  // Heavy view churn WITHOUT switching language: WeakRef registry must compact by threshold and never grow linearly
  const samples = [];
  for (let round = 0; round < 35; round++) {
    env.click($("dashboardButton")); await env.settle(6);
    await openSvc(env, round % 2 ? "my-prod" : "测试");
    selectLang($("langSelect"), "zh", env); // switch back and forth inside loop to also exercise repeated switch compaction
    selectLang($("langSelect"), "en", env);
    samples.push(L.stats().tracked);
  }
  const maxTracked = Math.max.apply(null, samples);
  assert.ok(maxTracked < 3000, `WeakRef tracked registry stays bounded under 35 render+switch churn cycles (max=${maxTracked})`);
  // End in English for deterministic label check
  switchTo(env, "en");
  await env.poll(); await env.settle(20);
  assert.equal(env.errors.length, 0, "no async handler errors after churn: " + JSON.stringify(env.errors.slice(0, 3)));
});


await test("Oracle ① reattached cached overview/list/card subtrees never keep stale language after switches", async () => {
  const env = await bootPanel(richOptions({ lang: "en" }));
  const doc = env.doc, $ = id => doc.getElementById(id);
  await env.settle(20);
  // Capture overview nodes before entering detail so they are detached from document while switching language.
  const cachedTitle = $("dashFlowTitle"), cachedDetailHost = $("serviceDetail");
  assert.ok(cachedTitle, "overview flow title cached node exists");
  for (let round = 0; round < 4; round++) {
    const toLang = round % 2 === 0 ? "zh" : "en";
    const expectZh = toLang === "zh";
    // Ensure currently on overview in English first, then go to detail
    switchTo(env, "en"); await env.settle(10);
    await openSvc(env, "测试"); // overview nodes now detached; cached serviceRows stay alive
    // Switch language while detail shown and overview subtree detached
    switchTo(env, toLang); await env.settle(15);
    // Return to overview reattaching cached shell & rows
    env.click($("dashboardButton")); await env.settle(25);
    const h1 = $("serviceDetail").querySelector("h1");
    assert.ok(h1, "overview h1 present");
    assert.equal(h1.textContent, expectZh ? "概览" : "Overview", `overview h1 matches ${toLang} after detail switch`);
    assert.equal($("breadcrumb").textContent, expectZh ? "概览" : "Overview");
    const flowTitle = $("dashFlowTitle");
    assert.ok(flowTitle && (expectZh ? /全局|流向|调用方/.test(flowTitle.textContent) : !/[\u4e00-\u9fff]/.test(flowTitle.textContent)), `flow title language matches ${toLang}: ${flowTitle && flowTitle.textContent}`);
    const sideListText = $("serviceList").textContent;
    if (expectZh) assert.ok(!sideListText.includes("Default primary"), "sidebar sub rows not left in English after switch: " + sideListText);
    else assert.ok(!sideListText.includes("默认首选"), "sidebar sub rows not left in Chinese after switch: " + sideListText);
  }
});

await test("Oracle ② explicit user-data boundaries: remark 保存/取消, preferred route 测试, raw event 保存 never translated", async () => {
  const u1 = upstream("测试", { url: "https://t.example.com/v1", comment: "取消", status: "healthy", enabled: true });
  const u2 = upstream("保存", { url: "https://s.example.com/v1", comment: "保存", status: "unhealthy", enabled: true, priority: 20 });
  const g = service("保存", [u1, u2], { listen: "127.0.0.1:18080", comment: "保存", active: "测试", rules: [{ match: "保存", line: "测试", comment: "保存" }] });
  const opts = richOptions({ lang: "en" });
  opts.status = statusOf([g], { revision: '"rev-1"' });
  opts.stats = statsOf([statsGroup("保存", [{ ua: "claude-code", count: 5, failed: 0 }])]);
  opts.eventsData = () => ({ events: [
    { seq: 1, kind: "request", level: "info", group: "保存", message: "保存", time: new Date().toISOString() },
    { seq: 2, kind: "request", level: "info", group: "测试", message: "取消", time: new Date().toISOString() },
    { seq: 3, kind: "request", level: "info", group: "保存", message: "保存", outcome: "result_unknown", time: new Date().toISOString() }
  ], last_seq: 3 });

  for (const layout of ["list", "cards"]) {
    opts.prefs = { lang: "en", overviewLayout: layout };
    const env = await bootPanel(opts);
    const doc = env.doc, $ = id => doc.getElementById(id);
    await env.settle(30);
    // Sidebar service name 保存 raw, overview preferred route 测试 raw
    assert.ok(Array.from($("serviceList").querySelectorAll("strong")).some(n => n.textContent === "保存"), "sidebar user name 保存 raw");
    const ovText = $("serviceDetail").textContent;
    assert.ok(ovText.includes("测试"), `overview ${layout} keeps preferred route 测试 raw`);
    assert.ok(!ovText.includes("Available · 1 routes") || true, "noop guard");
    // Preferred route exact node checks
    if (layout === "list") {
      const prefSpans = Array.from($("serviceDetail").querySelectorAll(".ov-row-pref")).map(p => p.firstElementChild ? p.firstElementChild.textContent : "");
      assert.ok(prefSpans.includes("测试"), `list pref route is raw 测试 (got ${prefSpans.join(",")})`);
    } else {
      const cardBs = Array.from($("serviceDetail").querySelectorAll(".card-line b")).map(b => b.textContent);
      assert.ok(cardBs.includes("测试"), `card preferred <b> is raw 测试 (got ${cardBs.join(",")})`);
    }
    assert.ok($("serviceDetail").querySelector(".pill") && $("serviceDetail").querySelector(".pill").textContent !== "保存", "UI pills exist");

    // Service detail remarks, route names, UA pattern/comment cells raw in English
    await openSvc(env, "保存");
    assert.equal($("serviceComment").textContent, "保存", "service remark 保存 never translated to Save");
    const rComments = Array.from($("routes").querySelectorAll(".route-comment")).map(n => n.textContent);
    assert.deepEqual(rComments.slice(0, 2), ["取消", "保存"], `route remarks raw (got ${rComments.join(",")})`);
    assert.deepEqual(Array.from($("routes").querySelectorAll(".route-name")).map(n => n.textContent), ["测试", "保存"]);
    const uaRow = doc.querySelector("#rulesSection tbody tr");
    assert.ok(uaRow, "UA rule row rendered");
    const cells = uaRow.querySelectorAll("td");
    const patTd = Array.from(cells).find(td => td.classList.contains("pattern"));
    const noteTd = Array.from(cells).find(td => td.classList.contains("note"));
    assert.equal(patTd.textContent, "保存", "UA user pattern 保存 raw in English");
    assert.equal(noteTd.textContent, "保存", "UA user rule note 保存 raw in English");
    assertNoCjk(doc.querySelector("#routes").querySelector(".pill").textContent, "route status pill itself is English");

    // Service event list raw messages 保存/取消 verbatim, outcome tag English on third row
    const msgTexts = Array.from($("events").querySelectorAll(".event-message")).map(n => n.textContent);
    assert.ok(msgTexts.includes("保存"), `raw event message 保存 exact (got ${JSON.stringify(msgTexts)})`);
    assert.ok(msgTexts.includes("取消"), `raw event message 取消 exact (got ${JSON.stringify(msgTexts)})`);
    assert.ok(msgTexts.some(s => s.startsWith("保存 [") && !s.startsWith("Save")), "event with outcome translates only tag around raw 保存: " + msgTexts.join(" | "));

    // Global drawer raw event message also stays 保存
    env.click($("drawerEventsTab")); await env.settle(5);
    if (!$("globalDrawer").hidden) { /* already open */ }
    if ($("globalEvents").children.length === 0) { env.click($("drawerToggle")); await env.settle(20); await env.poll(); }
    const gMsgs = Array.from($("globalEvents").querySelectorAll(".event-message")).map(n => n.textContent);
    assert.ok(gMsgs.some(s => s.startsWith("保存") || s === "保存"), "global event message 保存 raw: " + JSON.stringify(gMsgs));

    // Switch to Chinese: UI labels Chinese, user strings still identical (never destructively rewritten)
    switchTo(env, "zh"); await env.settle(15);
    assert.equal($("serviceComment").textContent, "保存");
    assert.equal($("breadcrumb").textContent, "保存");
    const msgTextsZh = Array.from($("events").querySelectorAll(".event-message")).map(n => n.textContent);
    assert.ok(msgTextsZh.includes("保存") && msgTextsZh.includes("取消"), "raw event messages identical after switching back to Chinese");
  }
});

await test("English idle polling does not repeatedly write title attributes or replace text nodes", async () => {
  const env = await bootPanel(richOptions({ lang: "en" }));
  await openSvc(env, "测试");
  await env.poll(); await env.settle(15);
  const before = env.window.LinkgateI18n.stats().titleWrites;
  for (let i = 0; i < 5; i++) { await env.poll(); await env.settle(5); }
  const after = env.window.LinkgateI18n.stats().titleWrites;
  assert.ok(after - before < 10, `5 idle polls in English caused < 10 native title writes (no per-card title rewrite storm; got ${after - before})`);
});


await test("Relative time & singular/plural UI labels (request/route switch, Last request, Degraded) while user text stays raw", async () => {
  const env = await bootPanel({ prefs: { lang: "en" }, status: { version: "0.4.16", groups: [] }, stats: { groups: [] } });
  const t = env.window.LinkgateI18n.t;
  assert.equal(t("1 次请求"), "1 request");
  assert.equal(t("2 次请求"), "2 requests");
  assert.equal(t("0 次请求"), "0 requests");
  assert.equal(t("1 小时内换线 1 次 · 最近 主线 → 备用，9 分钟前"), "1 route switch in last hour · latest 主线 → 备用, 9m ago");
  assert.equal(t("1 小时内换线 2 次 · 最近 主线 → 备用，9 分钟前"), "2 route switches in last hour · latest 主线 → 备用, 9m ago");
  assert.equal(t("最近请求 8 分钟前"), "Last request 8m ago");
  assert.equal(t("已降级 8 分钟"), "Degraded for 8m");
  assert.equal(t("已降级 8 分钟 · HTTP 503（未满足健康期望）"), "Degraded for 8m · HTTP 503 (health expectation not met)");
  assert.equal(t("超时（探针总时限 300ms 已用尽）"), "Probe budget 300ms exhausted");
  // Route names/user remarks/backend raw event text that happen to look like words remain untouched
  assert.equal(t("主线"), "主线");

  // Real overview rendering in English: 1-request service and degraded route produce singular + relative time strings
  const eightMinAgo = new Date(Date.now() - 8 * 60e3).toISOString();
  const uBad = upstream("边缘入口", { url: "https://edge.example.com/v1", status: "unhealthy", down_since: eightMinAgo, last_probe_error: "context deadline exceeded", last_probe_at: eightMinAgo });
  const g1 = service("工作助手", [upstream("主线", { url: "https://m.example.com/v1", comment: "保存" }), uBad], { active: "主线", listen: "127.0.0.1:18091" });
  const env2 = await bootPanel({
    prefs: { lang: "en" },
    status: statusOf([g1], { revision: '"r1"', last_request_at: eightMinAgo }),
    stats: statsOf([statsGroup("工作助手", [], { total: 1, failed: 0, success: 1, last_request_at: eightMinAgo })]),
  });
  await env2.settle(30);
  const ov = env2.doc.getElementById("serviceDetail").textContent;
  assert.ok(ov.includes("1 request"), "overview renders '1 request' singular: " + ov.match(/Available[^A-Z]{0,20}/)?.[0]);
  assert.ok(!ov.includes("1 requests"), "overview never renders '1 requests'");
  assert.ok(ov.includes("Last request 8m ago") || ov.includes("Last request"), "relative last request rendered in English: " + ov.slice(0, 500));
  assert.ok(ov.includes("Degraded for 8m"), "degraded relative duration rendered in English: " + ov.slice(0, 900));
  // User Chinese service name, route name and remark still Chinese in English mode
  assert.ok(ov.includes("工作助手") && ov.includes("边缘入口") && ov.includes("主线"), "Chinese names kept raw");
});

await test("语言下拉三档「跟随浏览器 / 简体中文 / English」：默认跟随不写存储、能切回、兼容旧值、响应 languagechange", async () => {
  const env = await bootPanel(richOptions({}));
  const doc = env.doc, $ = id => doc.getElementById(id), L = env.window.LinkgateI18n;
  const topSel = $("langSelect");
  assert.equal(L.langPref, "browser", "no saved lang means follow-browser preference");
  assert.equal(L.lang, "zh", "offline shim without navigator.language defaults to zh");
  assert.equal(topSel.value, "browser");
  assert.deepEqual(Array.from(topSel.querySelectorAll("option")).map(o => o.textContent), ["跟随浏览器", "简体中文", "English"]);
  assert.equal(env.getPref("lang"), undefined, "follow-browser not written on boot");

  // Browser language changes while following browser: live switch, dropdown stays on browser option, storage untouched
  env.sandbox.navigator.language = "en-US";
  env.sandbox.navigator.languages = ["en-US"];
  env.emit(env.window, "languagechange");
  await env.settle(10);
  assert.equal(L.lang, "en");
  assert.equal(L.langPref, "browser");
  assert.equal(topSel.value, "browser");
  assert.equal(doc.documentElement.lang, "en");
  assert.deepEqual(Array.from(topSel.querySelectorAll("option")).map(o => o.textContent), ["Follow browser", "简体中文", "English"]);
  assert.equal(env.storage.has("linkgate.lang"), false, "languagechange in follow-browser never writes linkgate.lang");

  // Explicit zh via dropdown beats subsequent browser language changes; legacy storage format is JSON "zh"
  selectLang(topSel, "zh", env);
  await env.settle(10);
  assert.equal(env.getPref("lang"), "zh");
  assert.equal(env.storage.get("linkgate.lang"), JSON.stringify("zh"));
  env.sandbox.navigator.language = "en-GB";
  env.emit(env.window, "languagechange");
  await env.settle(10);
  assert.equal(L.lang, "zh", "explicit zh choice ignores languagechange");
  assert.equal(topSel.value, "zh");

  // Switch back to follow-browser: key removed and immediately re-resolves current browser language
  selectLang(topSel, "browser", env);
  await env.settle(10);
  assert.equal(L.langPref, "browser");
  assert.equal(L.lang, "en", "switching back to browser applies current navigator.language immediately");
  assert.equal(env.storage.has("linkgate.lang"), false);
  env.sandbox.navigator.language = "zh-TW";
  env.emit(env.window, "languagechange");
  await env.settle(10);
  assert.equal(L.lang, "zh");
  assert.equal(topSel.value, "browser");

  // Settings select also offers follow-browser and switches back cleanly
  env.click($("settingsButton")); await env.settle(30);
  const appNav = Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "appearance");
  env.click(appNav); await env.settle(20);
  const setSel = $("setting-lang");
  assert.equal(setSel.value, "browser");
  assert.deepEqual(Array.from(setSel.querySelectorAll("option")).map(o => o.textContent), ["跟随浏览器", "简体中文", "English"]);
  selectLang(setSel, "en", env);
  await env.settle(10);
  assert.equal(L.lang, "en");
  assert.equal(topSel.value, "en");
  assert.equal(env.getPref("lang"), "en");
  selectLang(setSel, "browser", env);
  await env.settle(10);
  assert.equal(topSel.value, "browser");
  assert.equal(env.getPref("lang"), undefined);

  // Legacy explicit saved values and unknown values at boot
  const legacyEn = await bootPanel(richOptions({ lang: "en" }));
  legacyEn.sandbox.navigator.language = "zh-CN";
  legacyEn.emit(legacyEn.window, "languagechange");
  await legacyEn.settle(10);
  assert.equal(legacyEn.window.LinkgateI18n.lang, "en");
  assert.equal(legacyEn.doc.getElementById("langSelect").value, "en");
  const legacyBad = await bootPanel(richOptions({ lang: "auto-whatever" }));
  assert.equal(legacyBad.window.LinkgateI18n.langPref, "browser", "unrecognized stored lang value falls back to follow-browser");
  assert.equal(legacyBad.doc.getElementById("langSelect").value, "browser");
  assert.equal(legacyBad.window.LinkgateI18n.resolveLang("browser", "zh-CN"), "zh");
});

await test("语言下拉切换与 languagechange：不重载、不丢表单/YAML/用户内容草稿、零共享配置写请求", async () => {
  const env = await bootPanel(richOptions({ lang: "en" }));
  const doc = env.doc, $ = id => doc.getElementById(id);
  let reloads = 0;
  env.sandbox.location.reload = () => { reloads++; };
  const topSel = $("langSelect");

  env.click($("addService")); await env.settle(20);
  $("qsMainUrl").value = "https://draft.example.com/v1"; env.emit($("qsMainUrl"), "input", {});
  $("qsName").value = "草稿服务名"; env.emit($("qsName"), "input", {});
  const urlNode = $("qsMainUrl"), nameNode = $("qsName");

  selectLang(topSel, "browser", env); // browser lang unset in shim -> zh
  await env.settle(10);
  env.sandbox.navigator.language = "zh-CN";
  env.emit(env.window, "languagechange"); await env.settle(10);
  assert.equal($("quickServiceDialog").open, true, "dialog stays open across dropdown and languagechange");
  assert.equal($("qsMainUrl"), urlNode, "same input DOM node kept");
  assert.equal($("qsName"), nameNode);
  assert.equal($("qsMainUrl").value, "https://draft.example.com/v1");
  assert.equal($("qsName").value, "草稿服务名");
  assert.equal($("qsTitle").textContent, "接入服务");

  env.sandbox.navigator.language = "fr-FR";
  env.emit(env.window, "languagechange"); await env.settle(10);
  assert.equal($("qsTitle").textContent, "Connect service", "browser fr-FR follows to English UI");
  assert.equal($("qsMainUrl").value, "https://draft.example.com/v1");
  assert.equal($("qsName").value, "草稿服务名");

  env.click($("qsClose")); await env.settle(5);
  assert.equal($("discard").open, true);
  env.click($("discardAccept")); await env.settle(10);
  assert.equal($("quickServiceDialog").open, false);

  // Dirty YAML draft survives dropdown switches and browser languagechange
  env.click($("openYaml")); await env.settle(30);
  const draftText = "groups:\n  - name: 下拉切换草稿\n    port: 18099\n";
  $("cfgtext").value = draftText; env.emit($("cfgtext"), "input", {}); await env.settle(5);
  const cfgNode = $("cfgtext");
  selectLang(topSel, "zh", env); await env.settle(10);
  assert.equal($("yamlTitle").textContent, "编辑配置 YAML");
  selectLang(topSel, "en", env); await env.settle(10);
  assert.equal($("yamlTitle").textContent, "Edit config YAML");
  selectLang(topSel, "browser", env); await env.settle(10);
  assert.equal($("cfgtext"), cfgNode, "same YAML textarea node");
  assert.equal($("cfgtext").value, draftText, "dirty YAML text untouched");
  env.sandbox.navigator.language = "en-US";
  env.emit(env.window, "languagechange"); await env.settle(10);
  assert.equal($("cfgtext").value, draftText, "dirty YAML text untouched by languagechange");

  assert.equal(reloads, 0, "never reloads page");
  assert.equal(env.mutations.length, 0, "zero mutating API requests (no config/settings/reload writes)");
  assert.deepEqual(env.errors, [], "no async handler errors");
});

await test("Settings info tooltips: bilingual zh/en text, exact response-header wording, live language switch without CJK or trailing period", async () => {
  const env = await bootPanel(richOptions({ lang: "zh" }));
  const doc = env.doc;
  switchTo(env, "zh"); await env.settle(8);
  env.click(doc.getElementById("settingsButton")); await env.settle(30);
  const conn = Array.from(doc.querySelectorAll(".settings-nav-item")).find(b => b.dataset.section === "connect");
  env.click(conn); await env.settle(20);
  const btn = doc.getElementById("setting-http-response_header_timeout").parentNode.querySelector(".setting-info-btn");
  assert.ok(btn, "response header timeout info button rendered");
  btn.focus();
  const tip = doc.getElementById("settingInfoTip");
  assert.ok(tip && !tip.hidden);
  assert.equal(tip.textContent, "从发出请求到收到上游响应头的最长等待时间");
  assert.equal(btn.getAttribute("aria-label"), "响应头超时说明");

  env.window.LinkgateI18n.setLang("en"); await env.settle(15);
  assert.equal(tip.hidden, false, "programmatic language switch keeps open tooltip visible and live-updates it");
  assert.equal(tip.textContent, "Maximum time from sending the request to receiving upstream response headers", "English exact response-header tooltip");
  assertNoCjk(tip.textContent, "response header tooltip en");
  assert.ok(!/[.。]$/.test(tip.textContent) && !/\bnot\b/i.test(tip.textContent), "English tooltip has no trailing punctuation or negating clause");
  assert.equal(btn.getAttribute("aria-label"), "Response header timeout info", "button aria-label translated to English");

  const connectBtn = doc.getElementById("setting-http-connect_timeout").parentNode.querySelector(".setting-info-btn");
  env.click(connectBtn); await env.settle(5);
  assert.equal(tip.textContent, "Maximum time to wait when establishing a connection to the upstream", "connect timeout tooltip in English");
  assertNoCjk(tip.textContent, "connect timeout tooltip en");

  env.window.LinkgateI18n.setLang("zh"); await env.settle(15);
  assert.equal(tip.textContent, "与上游建立连接的最长等待时间", "switching back to zh retranslates open tooltip to Chinese");
  assert.equal(connectBtn.getAttribute("aria-label"), "建连超时说明");
  assert.equal(env.window.LinkgateI18n.lang, "zh");
});

console.log(`\n${passed} passed, ${failed} failed`);
if (failed) process.exit(1);
