# Linkgate

[![中文文档](https://img.shields.io/badge/文档-中文-red.svg)](README.zh.md)
![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)
![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)
![macOS](https://img.shields.io/badge/macOS-000000?logo=apple&logoColor=white)
![Windows](https://custom-icon-badges.demolab.com/badge/Windows-0078D6?logo=windows11&logoColor=white)
![Linux](https://img.shields.io/badge/Linux-FCC624?logo=linux&logoColor=black)

Linkgate is a local transparent HTTP reverse proxy. Point your tools at one local address; when the preferred route cannot connect, Linkgate tries a backup route. Prebuilt packages require **no Go installation**.

## Download and quickstart

Download only from the official [GitHub Releases](https://github.com/jasonwentf/linkgate/releases) page. Each release note links the two most-used files at the top, or find them in the assets list.

- **Windows 10/11 (x64):** [Open Releases](https://github.com/jasonwentf/linkgate/releases) and download `Linkgate-Setup-x.y.z-win64.exe` (wizard installer). `linkgate_x.y.z_windows_amd64.zip` is only a portable ZIP without startup registration.
- **macOS (Apple Silicon & Intel):** [Open Releases](https://github.com/jasonwentf/linkgate/releases) and download `Linkgate-x.y.z.dmg`, then drag `Linkgate.app` on the left of the window onto **Applications** on the right (dragging only copies files and does not launch the app).
- **Linux (deb / rpm / ipk):** [Open Releases](https://github.com/jasonwentf/linkgate/releases) and download `linkgate_x.y.z_amd64.deb` or `linkgate_x.y.z_amd64.rpm` (use `arm64` on ARM). Commands and details are in [Linux packages](#linux-packages).
- **Homebrew (macOS cask):** `brew install --cask jasonwentf/tap/linkgate` from the [project tap](https://github.com/jasonwentf/homebrew-tap). See [Homebrew notes](#homebrew-macos-cask) if Homebrew asks you to trust the cask.

The Windows installer and macOS DMG are uploaded by follow-up workflows shortly after the release page is created. If an asset is missing right after publish, refresh after a few minutes. Linkgate is under pre-1.0 active development; this README covers the 0.4.x series.

**Three steps to your first working request:**

1. **Install and open the panel.** Run the Windows wizard with "Start the tray and kernel at sign-in" and "Launch Linkgate and open panel" checked, or open `Linkgate.app` from **Applications** in Finder on macOS after dragging it there. Once the backend connection is verified, the panel opens in your default browser; if the background service is registered but not loaded, the app asks once, strictly re-verifies the existing registration after confirmation, then starts it and opens the panel. If no browser opens, click **打开面板** (Open panel) or **重试连接** (Retry connection) in the Linkgate tray menu bar icon, or open `http://127.0.0.1:8766/__linkgate/ui` in your browser.
2. **Enter addresses and create the service at once.** Click **添加服务** in the sidebar or on overview (on an empty overview the primary button is **填写原服务地址**). Paste **原服务地址** and optional **备用地址（可选）**; **服务名** is an editable host-derived suggestion (not tool detection, immutable after creation); the suggested **本地监听端口** only excludes Linkgate's existing service and management ports (another program may still hold it — edit or click **换建议端口**). Under **示例请求路径（可切换对照）** click `/v1/messages` or `/messages` (or type your own) to compare against **按示例将发往** — **sample path and route inputs are always yours to confirm; the panel never auto-selects or deduplicates them**. Click **创建并生成本机地址** for one atomic submit. For field-by-field setup, expand **更多设置** → **只创建本地入口** (local port only, add routes later).
3. **Copy the local address into your tool and verify.** On the service detail page, click **复制客户端地址** on the banner (manual-copy address is shown if clipboard write fails), replace the tool's base URL (keep secrets in the tool), and send one cheap test request. Watch the banner change from **还没收到请求。把这个地址填回工具，再发一次测试请求。** to **此入口已收到 N 次请求**, or press `⌘J` / `Ctrl+J` for events. A green probe or **测试** only proves reachability; the request count only proves traffic hit this entry, not which tool sent it. On failure the dialog stays open with your draft. Details in [First connection](#first-connection-verify-paths-and-results).

Linkgate only switches routes **before** a connection to an upstream is established. Once connected, slow responses, HTTP errors, or broken streams are never replayed on another route.

## Platform install notes

### Windows details

- Follow the wizard pages (**Next**, then **Install**). "Start the tray and kernel at sign-in" is checked by default. The standard installer uses the default path `%LOCALAPPDATA%\Linkgate` for program files; config, token, and logs go to your user `.linkgate` folder (`C:\Users\<you>\.linkgate`). Tray menus are in Chinese.
- The installer is unsigned, so SmartScreen **may** show "Windows protected your PC". If it appears and you downloaded the file from the official Releases page, click **More info** → **Run anyway**. On organization-managed PCs where policy blocks unsigned apps, ask your administrator rather than bypassing policy.
- Sign-in startup uses a shortcut (`Linkgate Tray.lnk`) in your Windows Startup folder to open the tray, not a scheduled task. The tray starts the kernel without a console window when the management port is free. If you stop the kernel by hand, the tray does not restart it on its own — click **重试连接** (Retry connection) in the tray menu. Tray logs are at `%LOCALAPPDATA%\Linkgate\logs\tray.log`.

### macOS details

- Run Linkgate from **Applications** (or `~/Applications`), not from the mounted DMG. The app is ad-hoc signed and not notarized. If macOS blocks the first launch, confirm the download came from official Releases, then open **System Settings → Privacy & Security** and click **Open Anyway** (**仍要打开**). You may need to approve again after replacing the app with a newer version.
- The DMG uses the original Y app icon and a revised drag-to-install window (title, primary/backup route motif, and drag-to-Applications guide); `Linkgate.app` sits on the left and the Applications icon on the right. Dragging left to right copies the app into Applications and does not start it. Open the installed app (in `/Applications` or `~/Applications`) with a double-click in Finder, or open/reopen it from Finder while it is already running. The tray verifies the backend and management connection first (up to about 10 seconds, coalescing repeated triggers), then hands the panel URL to the default browser with `/usr/bin/open` (a normal browser tab or window, not a Chromium app window, with no token in the URL). Existing **打开面板** (Open panel), **重试连接** (Retry connection) and other tray entries remain; macOS adds a tray language submenu.
- Automatic browser opening only applies to verified user-initiated Finder open/reopen events. It excludes login items, login services, window state restoration, `open -g` and other non-Finder background events, and does not guarantee that every login item or launch method opens a browser: login-start and background launches do not pop up the panel. If a trusted backend connection cannot be verified, the backend is updating or restoring, or macOS cannot open the default browser, a single alert explains why. Follow its prompt to check the cause from the menu bar icon, click **重试连接**, or double-click again after the update finishes.
- If the background service is registered but not loaded, only a trusted Finder open/reopen while disconnected asks once (**启动 Linkgate 后台并打开面板？**, cancel by default). After confirmation it strictly re-verifies the same existing registration under the install lock: install marker not uninstalled, existing plist structure and ownership, program/config/marker/plist matching the pre-confirmation snapshot, admin interface not disabled, not updating, job unloaded and not disabled, and no running process or admin/service port conflict; any change during confirmation aborts. It only runs `launchctl bootstrap` with the existing plist; it never bootouts, reinstalls, enables, rewrites, or retries, and never takes over a manually started or old kernel. Missing registration still uses **恢复后台服务** in the menu bar; explicit uninstall, disabled admin interface, or conflicts are refused without stopping any process.
- The macOS tray menu includes a Language submenu: Follow System (default, from system preferred languages), 简体中文, English. It changes only tray menu, tooltip, and native dialog copy, stored in local macOS defaults (`dev.linkgate.tray.preferences`, key `TrayLanguage`); it never writes `config.yaml` or changes the browser panel language. The Windows tray remains Chinese.
- On a fresh install from Applications, the app registers a per-user LaunchAgent (`dev.linkgate.kernel`, listed as a background item in macOS login/background settings) and starts the kernel. The DMG registers the kernel's background LaunchAgent; it does not register a separate login item for the menu bar icon. Command-line installs via `scripts/install-macos.sh` register separate LaunchAgents for the kernel and tray — do not mix script-managed tray startup with app-managed startup for the same installation. See [macOS background service](docs/macos-background-service.md).
- Within the current session, a kernel you stop is not started again automatically; polling, **重试连接**, and **恢复后台服务** do not start a registered-but-unloaded background service automatically (with a preserved login registration, the next login still starts it by registration), and the tray does not take over a manually started kernel. After a management port change, check the old panel URL or start the tray with `-admin 127.0.0.1:<old-port>` (IPv6 `[::1]`); it does not scan ports or save credentials. **恢复后台服务** only restores this installation's missing LaunchAgent registration; if the port is occupied or cannot be verified free, nothing is started automatically. Automatic recovery stops after 3 consecutive failures and needs manual checking or a reinstall; explicit `-uninstall` is never undone.
- Releases also include `.tar.gz` archives and `scripts/install-macos.sh` / `scripts/uninstall-macos.sh` for command-line installs.

### Homebrew (macOS cask)

Install from the live cask:

```bash
brew install --cask jasonwentf/tap/linkgate
```

If Homebrew asks for trust, run `brew trust --cask jasonwentf/tap/linkgate` (trusts only this cask) and retry. Open Linkgate from **Applications**. Update with `brew upgrade --cask jasonwentf/tap/linkgate`. Uninstall with `brew uninstall --cask jasonwentf/tap/linkgate` (keeps `~/.linkgate`, including with `--zap`).

### Linux packages

The Linux packages contain the kernel only (the kernel serves the web panel). Install a downloaded package with your package manager:

```bash
# Replace x.y.z with the version shown on the Releases page; use arm64 on ARM machines
VER="x.y.z"

# Debian / Ubuntu / Mint
curl -fLO "https://github.com/jasonwentf/linkgate/releases/download/v${VER}/linkgate_${VER}_amd64.deb"
sudo apt install "./linkgate_${VER}_amd64.deb"

# Fedora / RHEL
curl -fLO "https://github.com/jasonwentf/linkgate/releases/download/v${VER}/linkgate_${VER}_amd64.rpm"
sudo dnf install "./linkgate_${VER}_amd64.rpm"
```

A fresh install creates `/etc/linkgate/config.yaml` (`0640`, root:`linkgate`) and enables and starts `linkgate.service`. Check status with `systemctl status linkgate`. Because the unit sets `HOME=/var/lib/linkgate`, the default admin token is at `/var/lib/linkgate/admin.token` (unless configured otherwise) and service state lives in `/var/lib/linkgate`. Open `http://127.0.0.1:8766/__linkgate/ui` in a browser on that machine. You can also install manually from source into `/usr/bin/` with `deploy/linkgate.service`; the unit checks config before starting and uses `ProtectSystem=strict` with only `/etc/linkgate` and `/var/lib/linkgate` writable.

### Checking file checksums and sources

Only official [Releases](https://github.com/jasonwentf/linkgate/releases) assets are covered by the project's build workflows. Checksums are published in two places:

- `checksums.txt` (from GoReleaser) covers the primary GoReleaser archives and packages (`.tar.gz`, `.zip`, `.deb`, `.rpm`, `.ipk`).
- Follow-up workflows upload the Windows wizard and macOS DMG **separately**, each with its own SHA-256 sidecar file: `Linkgate-Setup-x.y.z-win64.exe.sha256` and `Linkgate-x.y.z.dmg.sha256`. Verify the EXE/DMG against its matching `.sha256` file, not by assuming its hash line is in `checksums.txt`. Windows also attaches `update-manifest-windows-inno.json` when an update signer is configured.

## First connection: verify paths and results

Linkgate starts with an empty `groups` list on fresh desktop installs. A **service** (`groups` in YAML) is one local listening address forwarding to a backend; **routes** (`upstreams`) are the paths to that backend, ordered by `priority` (smaller numbers first).

![Linkgate dashboard](docs/images/dashboard.png)

*Dashboard from an earlier build (v0.2.1); the panel address is unchanged and the current layout and empty state differ.*

1. **Open the panel.** Use `http://127.0.0.1:8766/__linkgate/ui` in the address bar or click **打开面板** in the tray menu. On loopback, opening that URL directly gives your browser a local session cookie, so you normally do not paste the token. If you see "令牌无效" (invalid token), re-open the plain URL without extra query strings or fragments.
2. **Choose quick primary/backup creation or the local-entry-only entry.** The default entry is **添加服务** in the sidebar or overview (**填写原服务地址** on an empty overview). The dialog titled **接入服务** creates the service and primary/backup routes atomically in one `POST /__linkgate/v1/groups` (`path_mode: "segments"`, sent with the current `If-Match` revision). It starts listening on loopback and background health checks without sending business requests to the target. **First use does not require creating an empty service first.** For per-field setup, click **只创建本地入口** inside **更多设置** or the secondary **只创建本地入口** button on empty pages: it creates only the local listening port first (no `path_mode`, so default `legacy` path rules), and you add routes later with **+ 添加线路** on its page. Closing a modified quick dialog or clicking **只创建本地入口** from it asks to discard changes first and does not carry typed fields over. Unsaved YAML drafts or unsaved global settings block opening until resolved.
3. **Check address and path previews.**
   - The quick dialog live-previews **工具原来填的地址**, **创建后填回工具的地址**, **按示例将发往** (and **按示例备用线路将发往** once a backup is entered). Under **示例请求路径（可切换对照）** (default `/v1/messages`), click the `/v1/messages` or `/messages` button or type to switch manually — **never auto-chosen or auto-rewritten by the panel**. Preview runs locally in `segments` mode and **sends no requests**. The sample must be an explicit encoded path (no `#` fragment, multiple `?`, backslashes, `.`/`..` segments, or unencoded space/non-ASCII characters); otherwise the preview line gives a short reason. Client queries pass through. Route URLs must use `http://` or `https://` with canonical percent-encoding and no credentials, query (`?`), or fragment (`#`), and must not point to this service's own listen address (static anti-self-loop validation).
   - If the URL path ends in `/v1` and the sample path also starts with `/v1` while **去掉路径前缀** is empty, a one-line warning containing **路径可能重复** appears. It warns only, never blocks submit, and never deduplicates. To strip the client's `/v1` intentionally, fill `/v1` in **更多设置 → 去掉路径前缀** and recheck the preview. `strip_prefix` strips only whole segments (`/v1` does not strip `/v10` or a segment-internal `%2F`).
   - **legacy vs `segments` rules:** with `path_mode` omitted, `""`, or `legacy`, the old rules apply: plain-text prefix stripping on the decoded path (`/v1` turns `/v10/models` into `/0/models`), joined to the route URL path with the client's query passed through and `%2F` decoded to `/`. With `segments` (used by the quick dialog), `strip_prefix` is compared by whole decoded segments (split on literal `/`, never on `%2F`); non-matching prefixes leave the path untouched; `%2F` and query encoding stay encoded; `..`, `//`, and overlapping `/v1` are **not** cleaned or deduplicated. In `segments`, route URLs also reject userinfo, queries (even `?`), and fragments (even `#`), and `strip_prefix` must be a canonical percent-encoded path starting with `/`. Switching between legacy and `segments` changes route identity and resets inherited counters, health, pauses, and probe history (in-flight buffering requests keep their incoming generation's policy). HTTP probe paths join onto the route URL base path without `strip_prefix` (in `segments` they must be valid query-free encoded paths and keep `%2F`; legacy double-escapes `%2F` to `%252F`).
   - `path_mode` itself lives in service YAML or `POST`/`PUT /__linkgate/v1/groups` (JSON string `"legacy"`, `""`, or `"segments"`; `null`/invalid → `400`, omitted on `PUT` preserves it, `""` resets to default legacy). The quick dialog writes `segments`, **只创建本地入口** omits it (legacy), and editing an existing service preserves its current `path_mode`. Full rules are in the configuration section of [docs/architecture.md](docs/architecture.md).
4. **Verify after copying and what happens on failure.** On success, the service page shows a **本机地址已生成：`http://127.0.0.1:<port>`** banner (kept only in this page session's memory, hidden on reload; the service header's copy icon button with tooltip **复制本地地址** remains available). Click **复制客户端地址** on the banner (it briefly changes to **已复制客户端地址** for about 1.8 seconds; the service-header copy icon and overview **复制本地地址** show a bottom floating toast **已复制本地地址** for 2 seconds without occupying connection/save notices, and clipboard failures show the full address in a top error notice for manual copying) and replace your tool's base URL with that address, then send one low-cost test request. The banner shows **还没收到请求。把这个地址填回工具，再发一次测试请求。** until the service's request count is above zero, then **此入口已收到 N 次请求** (traffic reached this local entry during this kernel run; it does not identify which tool). **知道了** dismisses the banner. Cross-check with request events in the bottom drawer (`⌘J` / `Ctrl+J`) and route counters.

   On submit failure, **the dialog stays open with all inputs intact**. Client-side validation flags bad URLs, invalid/duplicate service names, invalid ports (1–65535 integer, recommended ≥1024, not colliding with known Linkgate service or management ports), or bad `strip_prefix` encoding inline and focuses the first error. Suggested ports exclude existing Linkgate service and management ports only — **another program can still occupy one**, which surfaces on submit. `409` port or name conflicts add inline hints; click **换建议端口** to replace only the port (it avoids the conflicting one but still does not guarantee no other program holds it). `412`/`428` open the conflict dialog (quick create uses the non-YAML branch: **查看差异** shows status summary such as service names/order without reading raw disk YAML; **保留草稿** keeps your inputs). If the backend rejects the batch `path_mode`/`upstreams` fields (`400`), it prompts to upgrade the backend: **no empty service was created**, and the panel never splits into two requests.

Enabled routes that are marked unhealthy remain last-resort candidates in priority order.

Layout, lists/cards, sorting, and Sankey views: the sidebar and breadcrumb both say **概览** (narrow windows keep only the single-line top service navigation). Overview defaults to **服务列表** (rows expand for route summary; **详情** opens the service) and can switch to **卡片** via the overview **列表 / 卡片** toggle or Settings → **布局与外观** → **概览风格**. Both overview styles share the same flow Sankey section below (**全局流向**: callers → services → lines, vs **各服务**: per-service small graphs; mutually exclusive tabs, default global, hidden on zero services). A service opens in one shared detail pane with a **← 返回概览** link: route cards, UA rules, the **调用方 → 线路** Sankey with graph/table toggle, and service events below. The service list stays in the left sidebar on wide windows; collapsing the sidebar shows the pane's own service switcher, and narrow windows use the top service navigation only.

Overview sort (**配置顺序** / **最近调用** / **请求量**) is browser-local and reorders the current view only. Click **调整共享顺序** and confirm **开始调整** (the button shows **退出调整** while adjusting) to switch to the 配置顺序 and preview in this window. Dragging a sidebar service or using the overview move controls then stages a window-local order only (the top bar shows **有未保存的服务顺序调整（仅本窗口预览）** with a **共享排序方式** select (手动顺序 / 最近调用 / 添加顺序), **保存服务顺序**, and **放弃调整**). **保存服务顺序** asks for confirmation and only then writes the chosen shared sort mode and/or service order with the revision captured when adjustment began (412/428 opens the conflict dialog); **放弃调整** or **退出调整** drops both staged order and sort-mode changes.

## When Linkgate switches routes and when it refuses to

Linkgate forwards request bytes, `Authorization` headers, and model parameters unchanged, and never parses model bodies to count tokens. By default `disable_compression: true` keeps Go from transparently gzip-decoding responses, and the kernel ignores OS proxy environment variables.

- **Failover only before an upstream connection is acquired (`GotConn` not triggered).** Request bodies are buffered on arrival (under `8 MiB` in memory; larger bodies in a temp file up to `128 MiB` by default) so a failed connect can be replayed intact to the next route, up to `retry.max_attempts` (default `3`; `retry.mode: none` disables failover). Once a connection is established, slow headers, upstream HTTP error statuses, and broken streams never trigger replay on another route.
- **Connected slow responses, HTTP errors, and stream breaks.** Ordinary upstream `5xx` responses are returned to the client and counted as upstream HTTP errors, not route health failures. Codes in `failure_statuses` (inherited as `[524]` for `kind: cf` unless set explicitly; `[]` disables) count as route faults in health statistics, but still do not replay an already-connected request. Header timeout or pre-header failures that happen before response headers reach the client return a structured `502` JSON error (`linkgate_upstream_result_unknown`, `linkgate_upstream_unreachable`, or a local rejection type). If a stream stalls or breaks after headers have already been sent to the client, Linkgate aborts the connection (`http.ErrAbortHandler`) so the client sees an interrupted/truncated transfer rather than a clean end — it never appends a `502` after partial output. Client disconnects are recorded as client-canceled, not upstream faults.
- **Timeouts: built-in default is 600s, examples use 900s.** Connect `2s`, TLS handshake `5s`, upload idle `60s` (measured on write progress), and `reconnect_after_idle` `60s` (redials stale pooled connections before sending). When `response_header_timeout` or `stream_idle_timeout` is omitted or `0` in YAML, the kernel's built-in default is **600s**; the `-init` starter file, `configs/linkgate.example.yaml`, and the example below explicitly write **900s**. Check your own config file or Settings dialog to see which applies. `response_header_warn_after` (`120s`) only logs a slow-header warning and never switches routes mid-wait.

## Channels, health, rules, and the panel

### Channel `kind` is not just a label

`kind` carries channel-specific defaults. Cloudflare Tunnel (`kind: cf`) gets an HTTP probe timeout default of `8s` (other channels default to `3s` when neither line-level `probe.timeout` nor a non-legacy global timeout is set) and default `failure_statuses: [524]` unless you set `failure_statuses` yourself. `max_body_bytes` (default `0` = unlimited) skips a route for request bodies larger than that byte count, which is useful to steer large uploads around Cloudflare Tunnel's ~100s edge limit. Other `kind` values (`ts`, `zt`, `frp`, `direct`, or custom labels) do not apply extra forwarding timeout overrides.

### Probes, UA rules, and temporary pause

- Probes use `http` (default path `/health`) or `tcp_connect` (TCP handshake check only, not TCP forwarding). HTTP probe paths join onto the route URL's base path, never `strip_prefix`. In legacy mode a `%2F` in the probe path is double-escaped; in `segments` mode the probe path must be a valid percent-encoded path without a query string and its escapes (such as `%2F`) reach upstream intact. After `fail_threshold` (default `2`) consecutive failures, a route is marked degraded and moved out of normal rotation, though enabled unhealthy routes remain fallbacks. Probe cooldown/pacing does not throttle business traffic.
- `ua_rules` on a service prefer a route for matching `User-Agent` strings (substring by default, or `exact:`, `prefix:`, `regex:`; substring, `exact:`, and `prefix:` are case-insensitive, while `regex:` uses Go's case-sensitive regexp unless `(?i)` is given). A rule is a preference, not a lock: if the route is enabled and fits size limits, it is tried first even if unhealthy, falling back on clean pre-connect failure. Rules are frozen per request across reloads. Raw `User-Agent` strings are never stored — only normalized classes (Claude Code, Codex, OpenCode, ZCode, curl, Python, …).
- **临时暂停** (Temporary pause) / **恢复使用** (Resume) on a route card changes runtime state only and does not write `config.yaml`. Across config saves or reloads, a pause is inherited when the same service and route names keep the same target identity fingerprint and both old and new config have the route enabled. It resets on route rename or target-identity change (including switching `path_mode` to/from `segments`), config disabling, or kernel restart. Clicking **测试** (`POST /probe`) only counts into health and may affect later routing while the route is enabled (**启用线路：测试结果计入健康检查，可能影响后续选路**); on a paused or config-disabled route the test is diagnostic only and does not update health, and its result adds **停用期间仅供诊断**. The **启用线路** (Enabled) switch inside the edit form writes to `config.yaml`. If a route is disabled in config, the card opens the enable editor so you save that setting (runtime resume returns `409` and cannot enable it). Settings → **配置与迁移** → **重新加载 config.yaml** (the top bar no longer hosts this entry) first opens a confirmation dialog titled **重新加载 config.yaml？** with the same confirm button label and body **用当前 config.yaml 更新运行中的服务。** (Update running services with the current config.yaml). Confirming applies disk `config.yaml` to the running backend with one `POST .../reload`. The dialog and button tooltip state that it is not importing a migration file and not refreshing panel data: use **编辑 YAML** to edit config text, or **配置与迁移** to import per service. An unsaved YAML draft text is kept with a note that it is based on the older version; success reports **已重新加载 config.yaml** and keeps the draft note.

### Forms, YAML editor, drawer, settings, and TLS

- Services, routes, and UA rules are edited in forms, or reordered with move buttons / dragging (service order changes apply after **保存服务顺序**). The full YAML editor opens from **编辑 YAML** in the top bar (not at the bottom of the Settings page). Unsaved YAML drafts block structured edits and reordering until saved or discarded.
- Structured forms now cover the remaining fields. The service form has a **路径模式** select (default (legacy prefix) / legacy / segments) and the full `timeout_overrides` group (nine timeout/reconnect/Keep-Alive/warn fields, max idle connections per host, and the three-state disable response compression select); editing one field copies the baseline object and preserves sibling overrides, and only changed fields are sent; changing the path mode or segments prefix when existing insecure HTTPS routes are affected asks for TLS risk confirmation again. The route form adds **保留客户端 Host** (`keep_client_host`, overrides Host when enabled), **证书服务器名** (`tls_server_name`, clear to reset), read-only **私有 CA 文件** (`tls_ca_file`, local YAML only), and probe type/timeout/path/method/expected status/busy skip (merged with the baseline `probe` object so other keys survive); saving a non-GET/HEAD route probe method asks once before save (possible side effects; saving does not run a probe immediately). Skip-verify authorization is bound to the target identity (URL, Host/`keep_client_host`, `tls_server_name`, enabled state), so target changes or re-enabling ask again. `health_path` remains the legacy fallback; YAML `probe.path` takes precedence.
- Every save validates fields and pre-binds new listeners before touching disk, writes a `.bak` backup of the old file, atomically replaces `config.yaml` (`0600`), and swaps runtime state only on success. Form saves re-serialize YAML; old comments stay in `.bak`. Failed preflights leave running traffic and old config untouched.
- On a zero-service overview the three entry buttons do different jobs. **填写原服务地址** (primary) opens the quick primary/backup dialog to create routes in one step. **只创建本地入口** creates only a local listener port so you can add routes later on its detail page. **从迁移文件导入** imports a previously exported migration JSON file with preview and field fill-in before adding services, never overwriting same-name local services. Two guide lines above the buttons explain this distinction in both Chinese and English. None of them is the same as 设置 → 配置与迁移 → **重新加载 config.yaml** (reloading disk `config.yaml` into the running backend).
- The bottom drawer (`⌘J` / `Ctrl+J` or **展开全局面板**) has **全局事件** (lifecycle/failover/health) and **运行状况** (runtime summary) tabs backed by separate memory rings (lifecycle default `2000` entries, request log up to `500`), so request error bursts cannot flush lifecycle events. Filter by service or event type and toggle "follow latest" when reviewing history.
- Settings has a secondary section nav (**布局与外观**, **连接与换线**, **健康检查**, **日志与资源**, **配置与迁移**, **关于更新**). The left nav, heading, and footer stay fixed while only the right fields pane scrolls (opening or switching sections returns to the top). Long static descriptions collapse into ⓘ buttons beside selected fields (hover/focus/click to pin; Esc, outside click, or scroll dismisses); only safety warnings, legacy notes, and the manual-test note stay inline. **布局与外观** applies immediately and only offers **返回**: theme (**跟随系统** / **浅色** / **深色**, following the OS by default), interface language (**跟随浏览器** / **简体中文** / **English**), overview style (**服务列表（默认）** / **摘要卡片**), and ten accent swatches (**蓝** default, **靛蓝**, **紫**, **梅紫**, **玫瑰**, **珊瑚**, **琥珀**, **橄榄**, **绿**, **青蓝**; these recolor buttons/links/selected states only, never green/orange/red status colors) are stored in browser `localStorage`, with no section save. Other sections keep drafts across section switches (dirty dot on the nav item); **保存本区设置** submits only the current section's changed fields with the revision captured when its draft began. Without a captured revision the panel refuses to send; on 412/428 it keeps all drafts and opens the conflict dialog. **还原本区** reverts that section; **取消并返回** or Esc confirms discarding all unsaved drafts. Other view/drawer preferences are also browser-local. Immediate-effect fields carry no timing badge; non-immediate fields show **下一轮检查** or **需重启** (and **待重启** once saved pending restart): `data_dir`, `admin.listen`/`admin.token_file`, and log file/format/rotation parameters require restart. New editable hot fields: `buffer.max_request_bytes`, `buffer.spill_threshold`, `buffer.global_max_concurrent`, `buffer.read_idle_timeout`, `http.max_idle_conns_per_host`, `http.disable_compression`; new fields and clearing `health.probe.suppress_on_recent_success` to `null` (restoring inheritance) require the initial revision (428 if missing), changing max request bytes or spill threshold submits both with a threshold ≤ max check, and that probe flag can always be set back to **跟随全局设置**. Read-only fields `version` (config schema version), `admin.disabled` (admin interface disabled, local YAML/startup config only), and `buffer.temp_dir` (spill temp dir, local YAML only) are disabled in the UI and rejected by `PUT /settings`. Settings → **配置与迁移** groups restart fields, full YAML, **重新加载 config.yaml**, and service transfer entries. The status bar's **面板已连接后台** / **面板连不上后台** text only reports the panel's connection to the backend, not upstream reachability; **处理中 n/limit** counts requests currently buffering or forwarding (queued requests excluded, shown as **处理中的请求** in **运行状况**).
- On the right of the top bar, a language select (**跟随浏览器** / **简体中文** / **English**, next to a moon/sun theme button) stays in sync with the **界面语言** and **主题** selects in Settings → **布局与外观**. Language defaults to **跟随浏览器**: Chinese when the browser language starts with `zh`, English otherwise, and follows `languagechange`; choosing 简体中文/English stores `zh`/`en` in `linkgate.lang`, while choosing follow-browser removes that key. The theme button switches between light and dark for the current view (`linkgate.theme`), and the select keeps the **跟随系统** (`system`) option. Both only affect this browser, never write `config.yaml`, and never submit backend settings. Switching language never translates user-entered service names, URLs, comments, UA rule notes, header values or raw YAML, and never clears unsaved form, settings or YAML drafts. The macOS tray menu has a separate native language submenu (Follow System / 简体中文 / English, tray only), independent of the browser panel; the Windows tray is unchanged.
- Connection state and errors are reported in separate categories rather than blaming the network for local rendering bugs. The earlier false "kernel unreachable" on switching from a newly created service back from the zero-service overview (caused by a DOM restore ordering error) is fixed. Real network failures still show **面板连不上后台** and `无法连接内核：…（每 2 秒重试）`, retry every 2 seconds, and clear that disconnect notice on recovery. HTTP 401 shows **令牌无效** with instructions to open the current admin port directly from the address bar. Other HTTP failures show **内核错误** and `内核返回 HTTP <status>（每 2 秒重试）` without echoing arbitrary backend error bodies in status polling. A local page rendering fault instead shows the fixed notice `面板界面渲染异常（后台已连接，每 2 秒自动重试恢复）`: it does not mark the backend disconnected, never writes raw render error text into the notice or console (which could expose addresses or config), and clears itself on the next successful render. Connection recovery and render recovery each clear only their own notice, so an operation result like **已重新加载 config.yaml** arriving in the meantime is not wiped.
- Service transfer starts from **导出服务配置** / **导入服务配置** in Settings → **配置与迁移**, **导出此服务** on a service detail page, or **从迁移文件导入** on an empty page. **模板模式** strips names, ports, target addresses, keys, custom headers, and certificates; **本人迁移模式** can optionally keep names, ports, and origin hosts only (no path). Import only adds new services — it never overwrites or acts as a full backup. The preview asks you to fill in the target URL and route path where the file requires them, and shows **使用文件中的目标地址** only for personal files with explicit consent; even then, a route whose original URL had a non-root path still needs its full URL and path filled in, not just the origin. Template files never offer that option. Blocked services (name/port conflict, missing path, paused target, forwarding loop, or settings that cannot migrate safely such as custom headers, TLS options, probe method, or probe status mismatch) can be skipped without affecting others; complex items need manual rebuild. Before download, the panel flags items that cannot be imported automatically (including custom probe policies, which are never silently carried over); if all selected services are blocked nothing is downloaded, and partial blocks require re-selecting or explicitly continuing. Nothing writes until you confirm the preview, and the import adds services only; the export step only hands the file to the browser, so the panel cannot claim the download completed.
- HTTPS certificates are verified by default. Use `tls_ca_file` for custom CA roots (the route form shows the current path read-only; local YAML only, no PEM/file upload) and `tls_server_name` for expected names when connecting by IP or alias (editable in the form; clear to reset). Per-route TLS skip verification is an explicit opt-in with a confirmation warning because it disables server identity checks; authorization is bound to the target identity and asks again when URL, Host/`keep_client_host`, `tls_server_name`, or enabled state changes. Full YAML preview never reads local CA files, never rewrites disk, and never returns credentials or raw config; newly unverified or changed HTTPS routes (including services whose `path_mode`/segments prefix change affects them) re-evaluate and require confirmation at preview/save.

## Version, source, updates, reinstall, and uninstall

### Checking version and install source

- **Panel:** the bottom status bar shows the running kernel version (`—` when disconnected). The **运行状况** tab in the bottom drawer shows kernel version, start time, uptime, active config path, pending-restart fields, and requests currently processing (**处理中的请求**). **设置** → **关于更新** shows current version, `install_method`, and check results.
- **Tray:** the top menu item `Linkgate · x.y.z` shows the connected kernel's version (or the tray's own version when disconnected). Tooltips show route and config summary details. Because the title shows the connected kernel's version, you can spot when a newly replaced app is still connected to an older running kernel.
- **Install method and CLI:** the kernel detects `install_method` from its executable location and package markers (`inno`, `dmg`, `brew`, `deb`, `rpm`, `tarball`, `portable`, or `unknown`). On macOS/CLI you can run `linkgate -version` or `linkgate-tray -version`; on Windows the tray binary's version is stored in its PE version resource rather than CLI `-version` output.

### Updating

Linkgate never silently downloads or installs updates in the background. It contacts GitHub Releases only when you click **检查更新** in the tray or panel **设置 → 关于更新**. How to apply an update depends on your install method:

| Install method | How to update | How to uninstall |
| :--- | :--- | :--- |
| Windows wizard (`inno`) | Use **检查更新** to check. Built-in one-click download/install is gated on Windows offline-recovery qualification and may be disabled in release builds (prompting you to install manually from Releases). Download the newer `Linkgate-Setup-x.y.z-win64.exe` and run it in place; config and token in `~/.linkgate` are kept. | Uninstall Linkgate via Windows Settings or the Start menu shortcut **卸载 Linkgate**. It stops processes, removes the Startup shortcut and owned legacy startup entries, and removes program files, while keeping `~/.linkgate` (config, token, logs). |
| Windows portable ZIP (`portable`) | Download a newer ZIP, exit the tray, and replace the extracted binaries manually. Portable ZIP does not register startup. | Exit tray and kernel, then delete the extracted folder yourself. `~/.linkgate` remains. |
| macOS DMG (`dmg`) | Download the newer DMG, replace `Linkgate.app` in **Applications**, choose **退出托盘** in the menu bar to close the old icon, and reopen Linkgate from **Applications**. Connecting to a healthy kernel alone does not prove the new binary is running — check the version in the menu title or panel. If LaunchAgent registration is missing after upgrade while config and state are intact, click **恢复后台服务** (Restore background service) in the menu bar. Reopening alone does not restore missing registration, and **恢复后台服务** will not undo an explicit `-uninstall`. | While `Linkgate.app` is still in `/Applications` (or `~/Applications`), run `"/Applications/Linkgate.app/Contents/MacOS/linkgate" -uninstall` to remove this install's LaunchAgent, then move `Linkgate.app` to the Trash yourself. `~/.linkgate` is kept. |
| Homebrew cask (`brew`) | Run `brew upgrade --cask jasonwentf/tap/linkgate`. Open from **Applications**; if LaunchAgent registration is missing, click **恢复后台服务** in the menu bar. | `brew uninstall --cask jasonwentf/tap/linkgate` keeps `~/.linkgate` (even with `--zap`). |
| macOS script / tarball (`tarball`) | Qualified manual installs can use the tray's local update transaction (snapshots locally, installs, verifies version/config/token health, and attempts rollback to its local snapshot on failure — rollback is attempted, not guaranteed). Or download a newer `.tar.gz` or re-run `scripts/install-macos.sh`. Do not apply manual updates over Brew or DMG installs. | `./scripts/uninstall-macos.sh` for script installs. App-owned and script-owned services refuse to stop or overwrite each other. |
| Linux `.deb` / `.rpm` (`deb` / `rpm`) | Install the newer package with `sudo apt install ./linkgate_<ver>_<arch>.deb` or `sudo dnf install ./linkgate_<ver>_<arch>.rpm`. Package scripts restart Linkgate only if it was already running; a stopped service stays stopped and boot enablement is unchanged. | `sudo apt remove linkgate` / `sudo dnf remove linkgate`. Package scripts keep `/etc/linkgate/config.yaml` and `/var/lib/linkgate` (state and token). |

### Reinstalling, legacy upgrades, and startup items

- **Reinstall after explicit uninstall on macOS.** Running `-uninstall` records uninstall intent. Reopening the app, Homebrew upgrades, or **恢复后台服务** will not undo it. To intentionally reinstall, open Terminal in your macOS graphical login session and run `"/Applications/Linkgate.app/Contents/MacOS/linkgate" -install` (or `~/Applications/Linkgate.app/Contents/MacOS/linkgate -install` for user-local Applications; append `-config '/path/to/config.yaml'` if you use a custom config). Existing config is kept, and the install marker is flipped back only after verification succeeds. Do not manually delete marker files or plists. For Linux packages at **0.3.0 or earlier**, the old package's removal script stops and disables Linkgate once during upgrade (on RPM systems possibly after the new package's post-install step); run `sudo systemctl enable --now linkgate` once afterward if you want it running.
- **Windows legacy tasks and `-install`.** `linkgate.exe -install` remains supported for command-line setup and removes a legacy `Linkgate` scheduled task only when its owner and configuration match your user and this installation. Uninstallers and scripts refuse to stop or remove tasks, processes, or plists whose ownership or config paths do not match.
- **Mac menu bar vs. quit behavior.** **退出托盘** (Quit tray) closes only the menu bar icon; the kernel keeps forwarding under `dev.linkgate.kernel`. **退出并停止内核** (Quit and stop kernel, shown for bundled app installs) also stops the current kernel — interrupting in-flight requests — without removing its launchd registration for next login. Neither action unregisters the LaunchAgent (only `-uninstall` does). The DMG registers the kernel's background LaunchAgent, not an icon login item; if you created your own login item to launch `Linkgate.app`, keep only one startup mechanism per app/kernel to avoid competing registrations.

## Privacy and local data

- **Not stored on disk or kept across restarts:** Linkgate does not parse model bodies for token counts, never stores raw `User-Agent` strings (only normalized caller classes), and keeps request/lifecycle event rings and counters in memory only (cleared on restart).
- **Written to disk:** `config.yaml` and `.bak` backups (`0600`), the admin token (`~/.linkgate/admin.token` or `$data_dir/admin.token`, `0600`, created on first run; `/var/lib/linkgate/admin.token` by default on Linux packages), and rotating log files if `log.file` is configured (`~/.linkgate/kernel.log` in the example config; otherwise stdout, which launchd or systemd may capture). Request bodies above `buffer.spill_threshold` (`8 MiB`) are buffered to temporary files during the request and deleted when it finishes.
- **Metadata:** Logs record timestamps, service and route names, HTTP status or failure category, durations, and fixed error summaries. Request paths and query strings still reach the target backend, but are not written into request events, `/status`, or `/stats`; request error details use fixed diagnostic categories, and URL strings in error text are compressed to `scheme://host`. Avoid putting secrets in route URLs, because route URLs themselves are saved in `config.yaml`.
- **Local exposure:** The management server defaults to `127.0.0.1:8766` for local use only. All `/__linkgate/v1/*` endpoints except `/health` require `X-Linkgate-Token` or the loopback browser cookie, and non-GET requests with an `Origin` header must have an `Origin` matching `Host`. Other local processes or users who can read the token file can also call the API. Binding a service's `listen` to `0.0.0.0` exposes that proxy port to your LAN — keep `127.0.0.1` unless LAN sharing is intended.
- **Outbound network calls:** Forwarding and probes go only to upstream URLs you configure (plus DNS and CA verification). Requests to GitHub Releases happen only when you click **检查更新** or call the update check API.

## Configuration example

Default path is `~/.linkgate/config.yaml` (override with `-config` or `LINKGATE_CONFIG`). Linux packages use `/etc/linkgate/config.yaml` via systemd. The `900s` values below are explicit (matching `-init` and `configs/linkgate.example.yaml`); omitting them uses the built-in `600s`.

```yaml
version: 1

admin:
  listen: 127.0.0.1:8766

log:
  level: info
  format: text
  ring_size: 2000

buffer:
  max_request_bytes: 134217728
  spill_threshold: 8388608
  max_concurrent: 64
  global_max_concurrent: 64

http:
  connect_timeout: 2s
  tls_handshake_timeout: 5s
  response_header_timeout: 900s
  stream_idle_timeout: 900s
  upload_idle_timeout: 60s
  response_header_warn_after: 120s
  keep_alive: 30s
  disable_compression: true

retry:
  max_attempts: 3
  mode: connect
  backoff: 150ms

health:
  enabled: true
  interval: 15s
  timeout: 3s
  fail_threshold: 2
  recover_threshold: 2
  cooldown: 20s
  probe:
    type: http
    path: /health
    method: GET

groups:
  - name: axonhub
    listen: 127.0.0.1:8765
    protocol: http
    # path_mode: legacy  # default when omitted: "legacy" (old text join) or "segments"
    comment: main model gateway
    ua_rules:
      - match: claude-code
        line: tailscale
        comment: prefer Tailscale for Claude Code
    upstreams:
      - name: relay
        kind: frp
        url: https://relay.example.com
        priority: 5
        host: relay.example.com

      - name: tailscale
        kind: ts
        url: http://100.64.0.10:8090
        priority: 10

      - name: zerotier
        kind: zt
        url: http://10.147.20.10:8090
        priority: 20

      - name: cloudflare
        kind: cf
        url: https://cf-tunnel.example.com
        priority: 30
        host: cf-tunnel.example.com
        headers:
          CF-Access-Client-Id: "<YOUR_CLIENT_ID>"
          CF-Access-Client-Secret: "<YOUR_CLIENT_SECRET>"
        max_body_bytes: 2097152
        failure_statuses: [524]
```

See `configs/linkgate.example.yaml` for comments on the common fields above; `path_mode` is described in [First connection](#first-connection-verify-paths-and-results).

## Build from source

Building requires Go **1.27.1+**. Prebuilt packages above do not.

```bash
make build                 # build kernel to bin/linkgate
./bin/linkgate -init       # write ~/.linkgate/config.yaml (won't overwrite)
./bin/linkgate -check      # validate config
./bin/linkgate -doctor     # probe every route, no listeners
./bin/linkgate             # run
```

The panel opens at `http://127.0.0.1:8766/__linkgate/ui`. A `0600` admin token is generated at `~/.linkgate/admin.token` on first run (or `<data_dir>/admin.token`). Run Go tests with `make test` (`go test ./... -race -count=1`). The panel also has offline Node-only test entry points (no browser, server, or network needed): `node scripts/flow-regression.mjs` (global / per-service / detail Sankey behavior), `node internal/ui/layout_settings_test.mjs` (list/card overview, split detail, and settings section drafts), and `node internal/ui/panel_frontend_test.cjs` (first-use, path preview, and safety), plus `node internal/ui/transfer_ui_test.cjs` (service transfer export/import preview and revision guards), `node internal/ui/overview_connectivity_test.mjs` (overview empty/non-empty round trips, real disconnect vs. render error separation, notice ownership and draft recovery), and `node internal/ui/i18n_test.mjs` (language select/theme toggles, ten accent colors, untranslated user data, draft/revision guards and reload wording), `node internal/ui/global_fields_test.mjs` (new global settings fields, read-only guards, nullableBool tri-state and shared sort mode), `node internal/ui/group_editor_test.mjs` (service form path_mode/full timeout_overrides and TLS re-confirmation), `node internal/ui/settings_guard_test.mjs` (in-flight settings save guard and reset after failure), and `node internal/ui/upstream_editor_test.mjs` (route probe/keep_client_host/tls_server_name/read-only tls_ca_file/tri-state and risk confirmation). The macOS DMG Finder layout records also have a stdlib-only Python test `python3 -I deploy/macos/test-dmg-layout.py` (mount-free; the CoreFoundation alias check runs on macOS only); `make dist` cross-compiles kernels for target platforms plus macOS/Windows trays into `bin/dist/`.

The core `linkgate` is pure Go without cgo (macOS arm64/amd64, Linux amd64/arm64, Windows amd64). Optional `linkgate-tray` runs in the macOS menu bar and Windows tray to show active routes, open the panel, reload config, and open the config file. Quitting the tray does not stop the kernel.

## Management API

Listens on `127.0.0.1:8766` by default. All `/__linkgate/v1/*` endpoints except `/health` need `X-Linkgate-Token` (or the loopback panel cookie). Non-GET requests carrying an `Origin` header require `Origin` to match `Host`.

### Version guard: strong ETag and `If-Match`

`GET /__linkgate/v1/config` returns an `ETag` response header with the current strong revision tag (for example `"<instance>-<generation>"`, also in the JSON `revision` field). `GET /__linkgate/v1/settings` also returns `ETag` (equal to `revision`) and `Cache-Control: no-store`, with JSON `revision`, `settings`, `active_settings`, `fields`, and `pending_restart`; `fields` marks read-only entries (`version`, `admin.disabled`, `buffer.temp_dir`) with `read_only: true`, and `PUT /settings` rejects those paths. A successful `PUT /settings` returns the new `revision` as its commit receipt. Config write endpoints check `If-Match` against that exact tag so stale editors or scripts cannot overwrite newer changes:

- **Required `If-Match`:** `PUT` or `POST /__linkgate/v1/config`, `POST /__linkgate/v1/config/preview`, and `PUT /__linkgate/v1/ui/order`.
  - Missing `If-Match` returns **HTTP 428 Precondition Required**.
  - A mismatched tag, wildcard `*`, weak tag (`W/...`), multiple tags, or malformed value returns **HTTP 412 Precondition Failed**.
  - For `PUT /config` and `POST /config/preview`, send YAML text directly (`Content-Type: application/yaml` or `text/plain`), or JSON `{"yaml":"..."}` (`Content-Type: application/json`, single key only).
- **Optional `If-Match`:** incremental endpoints (`POST`/`PUT`/`DELETE /groups`, `/groups/<name>/upstreams`, `PUT /groups/<name>/upstreams/order`, `PUT /settings`, `POST /toggle`). If you send `If-Match` and it is stale or invalid, the response is **412**; if omitted, they run against the current generation for compatibility with older clients. Within `PUT /settings`, new writable fields (`buffer.max_request_bytes`, `buffer.spill_threshold`, `buffer.global_max_concurrent`, `buffer.read_idle_timeout`, `http.max_idle_conns_per_host`, `http.disable_compression`) and requests clearing `health.probe.suppress_on_recent_success` to `null` require `If-Match` (missing returns 428); older settings fields remain optional. The panel sends the baseline revision captured for the form or draft, never a newer polled revision.
- **Handling 412:** scripts and external clients must not blindly resend an old body; re-read `GET /config`, review differences, and retry with the fresh `ETag`. The official panel protects user input and never rebases-and-replays automatically: **full YAML** preview or save on `412`/`428` closes the dialog but keeps the local draft text in memory; its conflict dialog offers only **查看差异** (compares local read-time baseline with local draft, masking header values, credentials, and queries, without reading raw disk YAML) and **保留草稿** — use **重新读取** in **编辑 YAML** (with discard confirmation) or merge manually. **Ordering** (service order and route move up/down) on `412`/`428` offers **查看差异** (service/route names and order status summary only) and **放弃本次旧顺序并读取最新**, which drops staged order and reloads latest state so you re-order on fresh data, never resending an old order under a new tag. **UA rules** (API field `ua_rules`) refuse to save without a revision and, on `412`/`428`, show the backend error inline inside the UA dialog with rows preserved (no global conflict dialog or auto-retry). **Settings sections** save only their changed fields with the revision captured when their draft began; without a captured revision the panel refuses to send and opens the `428` conflict dialog, and a stale revision keeps all drafts, opens the `412` conflict dialog, and never auto-retries.
- `POST /reload` reads from disk and applies without writing or creating `.bak`, and does not take `If-Match`.

### Endpoint table

| Method | Path | Purpose |
| :--- | :--- | :--- |
| `GET` | `/__linkgate/ui` | Web panel (also at `/`) |
| `GET` | `/__linkgate/v1/health` | Liveness (no token required) |
| `GET` | `/__linkgate/v1/status` | Kernel version, config path, service/route state, pending restarts |
| `GET` | `/__linkgate/v1/stats` | Counters, caller matrix, ring usage, storage footprint |
| `GET` | `/__linkgate/v1/events` | Event stream (`group`/`stream`/`kind`/`after`/`limit` query params) |
| `GET`/`PUT` | `/__linkgate/v1/settings` | Read settings, `active_settings`, fields (with `read_only`), `pending_restart`, and `revision` (with `ETag`) / patch global settings; nested objects merge recursively and only changes are submitted; `health.probe.suppress_on_recent_success` accepts `null` to clear the override (inherit global), other null values are rejected; new writable fields and the null reset require `If-Match`, older fields stay optional; returns the new `revision` |
| `PUT` | `/__linkgate/v1/ui/order` | Persist `sort_mode` (`manual`/`recent`/`added`; `""` resets to `added`) and/or `service_order` (requires `If-Match`); the panel's adjust-shared-order bar provides a shared sort mode select saved after confirmation |
| `GET`/`PUT` (also `POST`) | `/__linkgate/v1/config` | Read YAML, groups, and `ETag` / write full YAML (write requires `If-Match`) |
| `POST` | `/__linkgate/v1/config/preview` | Dry-run diff preview (`revision`, `affected_services`, `new_tls_skip_verify`, `pending_restart`) without writing, filesystem access, network access, or returning credentials, file contents, or raw config (requires `If-Match`); target identity changes on existing unverified HTTPS routes (URL, Host/keep-client-Host, TLS server name, re-enabling) and service path-mode/segments prefix changes re-evaluate risk before confirmation |
| `POST` | `/__linkgate/v1/reload` | Reload config from disk without creating `.bak` (≈ `SIGHUP`) |
| `POST`/`PUT`/`DELETE` | `/__linkgate/v1/groups` | Create service (may include `upstreams`, returns 201), update fields, or delete (`{"name":"..."}`); name is in the JSON body; omitted top-level fields are preserved on `PUT`. Accepts `path_mode` (`"legacy"`, `""`, or `"segments"`; `null`/invalid → 400, omitted on `PUT` keeps current, `""` resets to legacy). `timeout_overrides` replaces that object when written (all 11 HTTP fields; `0`/`0s` and omitted `disable_compression` inherit, explicit `false` overrides; copy the baseline object then change only target keys so siblings survive); `ua_rules` replaces the whole list (`[]` clears, `null` → 400); `add_headers` is replaced only when edited; `upstreams` is allowed on POST only and rejected on PUT |
| `POST`/`PUT`/`DELETE` | `/__linkgate/v1/groups/<name>/upstreams` | Create (returns 201), update, or delete a route under service `<name>` (name in JSON body; `DELETE` accepts only `name`); omitted top-level fields are preserved on update. `keep_client_host` takes precedence over `host`; `tls_server_name` accepts `""` to clear; `tls_ca_file` is local YAML only (form shows it read-only); `probe` replaces that object; merge the baseline probe with changed keys to keep siblings; `failure_statuses` omitted preserves, `null` inherits, `[]` explicitly disables, a list replaces; `priority: 0` and `enabled: false` are explicit; `headers` is replaced only when edited; error messages never echo custom header values |
| `PUT` | `/__linkgate/v1/groups/<name>/upstreams/order` | Reorder via `{"order":["a","b",...]}` (priorities rewritten 10, 20, 30…; optional `If-Match`) |
| `POST` | `/__linkgate/v1/probe` | Probe one route now (`group`, `upstream` query params) |
| `GET` | `/__linkgate/v1/probes` | Probe history for a route (`group`, `upstream` query params) |
| `POST` | `/__linkgate/v1/toggle` | Runtime-only pause/resume (`group`, `upstream`, `enabled` query params; `enabled=false` pauses, omitting resumes). No config write; 409 if disabled in config |
| `POST` | `/__linkgate/v1/update/check` | Query GitHub Releases for a newer release |
| `GET` | `/__linkgate/v1/update/status` | Read update check state and `install_method` |
| `POST`/`DELETE` | `/__linkgate/v1/update/download` | Download or cancel a release asset download (loopback peer and loopback `Host` required, plus `X-Linkgate-Token` header) |
| `POST` | `/__linkgate/v1/transfer/export` | Export selected services as a template or personal migration file (`If-Match` required); never writes config |
| `POST` | `/__linkgate/v1/transfer/preview` | Pure in-memory preview of an import file and choices (`If-Match` required); returns issues, route targets, and a preview token when ready; opens no listeners |
| `POST` | `/__linkgate/v1/transfer/apply` | Apply the exact previewed file/choices with its token and the same `If-Match`; adds new services only, never overwrites existing ones |

## Roadmap

- Generic TCP forwarding (SSH, database ports): `protocol: tcp` is reserved in the schema and `tcp_connect` probes test TCP handshakes, but **neither provides TCP port forwarding yet**.
- HarmonyOS support: verification in progress, not a committed release target.

## License

[MIT](LICENSE)
