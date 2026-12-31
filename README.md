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
- **macOS (Apple Silicon & Intel):** [Open Releases](https://github.com/jasonwentf/linkgate/releases) and download `Linkgate-x.y.z.dmg`, then drag `Linkgate.app` into **Applications**.
- **Linux (deb / rpm / ipk):** [Open Releases](https://github.com/jasonwentf/linkgate/releases) and download `linkgate_x.y.z_amd64.deb` or `linkgate_x.y.z_amd64.rpm` (use `arm64` on ARM). Commands and details are in [Linux packages](#linux-packages).
- **Homebrew (macOS cask):** `brew install --cask jasonwentf/tap/linkgate` from the [project tap](https://github.com/jasonwentf/homebrew-tap). See [Homebrew notes](#homebrew-macos-cask) if Homebrew asks you to trust the cask.

The Windows installer and macOS DMG are uploaded by follow-up workflows shortly after the release page is created. If an asset is missing right after publish, refresh after a few minutes. Linkgate is under pre-1.0 active development; this README covers the 0.4.x series.

**Three steps to your first working request:**

1. **Install and open the panel.** Run the Windows wizard with "Start the tray and kernel at sign-in" and "Launch Linkgate and open panel" checked, or open `Linkgate.app` from **Applications**. On Windows, if the browser does not open, click **打开面板** (Open panel) in the Linkgate tray icon menu. Or open `http://127.0.0.1:8766/__linkgate/ui` in your browser.
2. **Create a service and add a route.** On an empty panel, click **添加服务** (+ Add service), keep a local port like `127.0.0.1:8765`, and save. Open the service and click **添加线路** to add your backend URL (`kind: direct` for ordinary HTTP/HTTPS), saving the highest-priority (lowest `priority` number) route first and backups after it. If your backend path needs `/v1` and your tool sends `/models`, put `/v1` in the route URL; if your tool already sends `/v1/models`, keep the route URL's path prefix empty to avoid `/v1/v1/models`.
3. **Point one tool at the local address and send one cheap request.** Set one client's base URL to `http://127.0.0.1:8765` (keep its API key unchanged) and send a small test request. Press `⌘J` / `Ctrl+J` to open the bottom drawer and check that a new request entry appears. Details on checking paths and probe results are in [First connection](#first-connection-verify-paths-and-results).

Linkgate only switches routes **before** a connection to an upstream is established. Once connected, slow responses, HTTP errors, or broken streams are never replayed on another route.

## Platform install notes

### Windows details

- Follow the wizard pages (**Next**, then **Install**). "Start the tray and kernel at sign-in" is checked by default. Program files go to `%LOCALAPPDATA%\Linkgate`; config, token, and logs go to your user `.linkgate` folder (`C:\Users\<you>\.linkgate`). Tray menus are in Chinese.
- The installer is unsigned, so SmartScreen **may** show "Windows protected your PC". If it appears and you downloaded the file from the official Releases page, click **More info** → **Run anyway**. On organization-managed PCs where policy blocks unsigned apps, ask your administrator rather than bypassing policy.
- Sign-in startup uses a shortcut (`Linkgate Tray.lnk`) in your Windows Startup folder to open the tray, not a scheduled task. The tray starts the kernel without a console window when the management port is free. If you stop the kernel by hand, the tray does not restart it on its own — click **重试连接** (Retry connection) in the tray menu. Tray logs are at `%LOCALAPPDATA%\Linkgate\logs\tray.log`.

### macOS details

- Run Linkgate from **Applications** (or `~/Applications`), not from the mounted DMG. The app is ad-hoc signed and not notarized. If macOS blocks the first launch, confirm the download came from official Releases, then open **System Settings → Privacy & Security** and click **Open Anyway** (**仍要打开**). You may need to approve again after replacing the app with a newer version.
- On a fresh install from Applications, the app registers a per-user LaunchAgent (`dev.linkgate.kernel`, listed as a background item in macOS login/background settings) and starts the kernel. The DMG registers the kernel's background LaunchAgent; it does not register a separate login item for the menu bar icon. Command-line installs via `scripts/install-macos.sh` register separate LaunchAgents for the kernel and tray — do not mix script-managed tray startup with app-managed startup for the same installation. See [macOS background service](docs/macos-background-service.md).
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
2. **Create the service, then add routes.** Current forms create a service first (**添加服务** in the sidebar or empty overview) and add routes from its page (**添加线路**). For ordinary HTTP/HTTPS backends choose `kind: direct`; choose `ts`, `zt`, `frp`, or `cf` for Tailscale, ZeroTier, FRP, or Cloudflare Tunnel.
3. **Check path prefixes.** The final upstream path is `trimRight(route.url.path, "/") + (incoming path with strip_prefix removed)`. `strip_prefix` (去掉路径前缀) is under the service's **高级设置** (Advanced settings) and defaults to empty. Compare the path your tool actually sends, the route URL's path prefix, and the final path. A tool that sends `/v1/models` needs no `/v1` in the route URL; a tool that sends `/models` needs `/v1` somewhere (route URL or client base URL).

   Three exact rules to keep in mind: `strip_prefix` and URL joining are plain text path operations, not segment-aware deduplication (stripping `/v1` from `/v10/models` produces `/0/models`); the client's query string is forwarded while query parameters in the route URL are not merged; and escaped characters like `%2F` are decoded to `/` by Go's HTTP parser before forwarding. Linkgate does not assume what a specific client auto-appends.
4. **Probe, then send one low-cost real request.** Click **测试** (Test) on a route card to probe it. Results separate reachability (`reach`) from business health (`ok`) and classify `healthy`, `auth`, `notfound`, `server_error`, and `unreachable`. A `401` or `404` means the network reached an HTTP server — not that the route is dead. Then point one client tool's base URL to `http://127.0.0.1:8765` (API key unchanged) and send one small request. Check the bottom drawer (`⌘J` / `Ctrl+J`, filtered to request events) for a new entry and watch route counters increase. A green probe alone does not prove your client is connected. If a request fails, check target URL, API key/auth headers, path prefix, and upstream status before retrying.

Enabled routes that are marked unhealthy remain last-resort candidates in priority order.

## When Linkgate switches routes and when it refuses to

Linkgate forwards request bytes, `Authorization` headers, and model parameters unchanged, and never parses model bodies to count tokens. By default `disable_compression: true` keeps Go from transparently gzip-decoding responses, and the kernel ignores OS proxy environment variables.

- **Failover only before an upstream connection is acquired (`GotConn` not triggered).** Request bodies are buffered on arrival (under `8 MiB` in memory; larger bodies in a temp file up to `128 MiB` by default) so a failed connect can be replayed intact to the next route, up to `retry.max_attempts` (default `3`; `retry.mode: none` disables failover). Once a connection is established, slow headers, upstream HTTP error statuses, and broken streams never trigger replay on another route.
- **Connected slow responses, HTTP errors, and stream breaks.** Ordinary upstream `5xx` responses are returned to the client and counted as upstream HTTP errors, not route health failures. Codes in `failure_statuses` (inherited as `[524]` for `kind: cf` unless set explicitly; `[]` disables) count as route faults in health statistics, but still do not replay an already-connected request. Header timeout or pre-header failures that happen before response headers reach the client return a structured `502` JSON error (`linkgate_upstream_result_unknown`, `linkgate_upstream_unreachable`, or a local rejection type). If a stream stalls or breaks after headers have already been sent to the client, Linkgate aborts the connection (`http.ErrAbortHandler`) so the client sees an interrupted/truncated transfer rather than a clean end — it never appends a `502` after partial output. Client disconnects are recorded as client-canceled, not upstream faults.
- **Timeouts: built-in default is 600s, examples use 900s.** Connect `2s`, TLS handshake `5s`, upload idle `60s` (measured on write progress), and `reconnect_after_idle` `60s` (redials stale pooled connections before sending). When `response_header_timeout` or `stream_idle_timeout` is omitted or `0` in YAML, the kernel's built-in default is **600s**; the `-init` starter file, `configs/linkgate.example.yaml`, and the example below explicitly write **900s**. Check your own config file or Settings dialog to see which applies. `response_header_warn_after` (`120s`) only logs a slow-header warning and never switches routes mid-wait.

## Channels, health, rules, and the panel

### Channel `kind` is not just a label

`kind` carries channel-specific defaults. Cloudflare Tunnel (`kind: cf`) gets an HTTP probe timeout default of `8s` (other channels default to `3s` when neither line-level `probe.timeout` nor a non-legacy global timeout is set) and default `failure_statuses: [524]` unless you set `failure_statuses` yourself. `max_body_bytes` (default `0` = unlimited) skips a route for request bodies larger than that byte count, which is useful to steer large uploads around Cloudflare Tunnel's ~100s edge limit. Other `kind` values (`ts`, `zt`, `frp`, `direct`, or custom labels) do not apply extra forwarding timeout overrides.

### Probes, UA rules, and temporary pause

- Probes use `http` (default path `/health`) or `tcp_connect` (TCP handshake check only, not TCP forwarding). After `fail_threshold` (default `2`) consecutive failures, a route is marked degraded and moved out of normal rotation, though enabled unhealthy routes remain fallbacks. Probe cooldown/pacing does not throttle business traffic.
- `ua_rules` on a service prefer a route for matching `User-Agent` strings (substring by default, or `exact:`, `prefix:`, `regex:`; substring, `exact:`, and `prefix:` are case-insensitive, while `regex:` uses Go's case-sensitive regexp unless `(?i)` is given). A rule is a preference, not a lock: if the route is enabled and fits size limits, it is tried first even if unhealthy, falling back on clean pre-connect failure. Rules are frozen per request across reloads. Raw `User-Agent` strings are never stored — only normalized classes (Claude Code, Codex, OpenCode, ZCode, curl, Python, …).
- **临时暂停** (Temporary pause) / **恢复使用** (Resume) on a route card changes runtime state only and reverts on config reload or restart. The **启用线路** (Enabled) switch inside the edit form writes to `config.yaml`. If a route is disabled in config, the card opens the enable editor so you save that setting. **从磁盘应用配置** (Apply config from disk) in the top bar reloads `config.yaml` from disk (equivalent to `POST .../reload`); it is not a browser refresh and can lift runtime pauses.

### Forms, YAML editor, drawer, settings, and TLS

- Services, routes, and UA rules are edited in forms, or reordered with move buttons / dragging (service order changes apply after **保存服务顺序**). The full YAML editor opens from **编辑 YAML** in the top bar (not at the bottom of the Settings page). Unsaved YAML drafts block structured edits and reordering until saved or discarded.
- Every save validates fields and pre-binds new listeners before touching disk, writes a `.bak` backup of the old file, atomically replaces `config.yaml` (`0600`), and swaps runtime state only on success. Form saves re-serialize YAML; old comments stay in `.bak`. Failed preflights leave running traffic and old config untouched.
- The bottom drawer (`⌘J` / `Ctrl+J` or **展开全局面板**) has **全局事件** (lifecycle/failover/health) and **运行状况** (runtime summary) tabs backed by separate memory rings (lifecycle default `2000` entries, request log up to `500`), so request error bursts cannot flush lifecycle events. Filter by group or kind and toggle "follow latest" when reviewing history.
- Settings group global options and label each field as immediate for new requests, next probe cycle, or restart-required. Changing `admin.listen`, log file/format/rotation fields, `data_dir`, or `admin.token_file` requires a kernel restart and is flagged as pending restart. Theme (**跟随系统** / **浅色** / **暗色**, following OS `prefers-color-scheme` by default), sort, drawer, and flow-graph display preferences live in the browser's `localStorage`, not in kernel config.
- HTTPS certificates are verified by default. Use `tls_ca_file` for custom CA roots and `tls_server_name` for expected names when connecting by IP or alias. Per-route TLS skip verification is an explicit opt-in with a confirmation warning because it disables server identity checks.

## Version, source, updates, reinstall, and uninstall

### Checking version and install source

- **Panel:** the bottom status bar shows the running kernel version (`—` when disconnected). The **运行状况** tab in the bottom drawer shows kernel version, start time, uptime, active config path, pending-restart fields, and in-flight requests. **设置** → **软件更新** shows current version, `install_method`, and check results.
- **Tray:** the top menu item `Linkgate · x.y.z` shows the connected kernel's version (or the tray's own version when disconnected). Tooltips show route and config summary details. Because the title shows the connected kernel's version, you can spot when a newly replaced app is still connected to an older running kernel.
- **Install method and CLI:** the kernel detects `install_method` from its executable location and package markers (`inno`, `dmg`, `brew`, `deb`, `rpm`, `tarball`, `portable`, or `unknown`). On macOS/CLI you can run `linkgate -version` or `linkgate-tray -version`; on Windows the tray binary's version is stored in its PE version resource rather than CLI `-version` output.

### Updating

Linkgate never silently downloads or installs updates in the background. It contacts GitHub Releases only when you click **检查更新** in the tray or panel **设置 → 软件更新**. How to apply an update depends on your install method:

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
- **Metadata:** Logs record timestamps, group/route names, HTTP status or failure category, durations, and error summaries. Error messages redact URLs, but avoid putting secrets in URL paths or query strings.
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

See `configs/linkgate.example.yaml` for full field comments.

## Build from source

Building requires Go **1.27.1+**. Prebuilt packages above do not.

```bash
make build                 # build kernel to bin/linkgate
./bin/linkgate -init       # write ~/.linkgate/config.yaml (won't overwrite)
./bin/linkgate -check      # validate config
./bin/linkgate -doctor     # probe every route, no listeners
./bin/linkgate             # run
```

The panel opens at `http://127.0.0.1:8766/__linkgate/ui`. A `0600` admin token is generated at `~/.linkgate/admin.token` on first run (or `<data_dir>/admin.token`). Run tests with `go test ./... -race`. `make dist` cross-compiles kernels for target platforms plus macOS/Windows trays into `bin/dist/`.

The core `linkgate` is pure Go without cgo (macOS arm64/amd64, Linux amd64/arm64, Windows amd64). Optional `linkgate-tray` runs in the macOS menu bar and Windows tray to show active routes, open the panel, reload config, and open the config file. Quitting the tray does not stop the kernel.

## Management API

Listens on `127.0.0.1:8766` by default. All `/__linkgate/v1/*` endpoints except `/health` need `X-Linkgate-Token` (or the loopback panel cookie). Non-GET requests carrying an `Origin` header require `Origin` to match `Host`.

### Version guard: strong ETag and `If-Match`

`GET /__linkgate/v1/config` returns an `ETag` response header with the current strong revision tag (for example `"<instance>-<generation>"`, also in the JSON `revision` field). Config write endpoints check `If-Match` against that exact tag so stale editors or scripts cannot overwrite newer changes:

- **Required `If-Match`:** `PUT` or `POST /__linkgate/v1/config`, `POST /__linkgate/v1/config/preview`, and `PUT /__linkgate/v1/ui/order`.
  - Missing `If-Match` returns **HTTP 428 Precondition Required**.
  - A mismatched tag, wildcard `*`, weak tag (`W/...`), multiple tags, or malformed value returns **HTTP 412 Precondition Failed**.
  - For `PUT /config` and `POST /config/preview`, send YAML text directly (`Content-Type: application/yaml` or `text/plain`), or JSON `{"yaml":"..."}` (`Content-Type: application/json`, single key only).
- **Optional `If-Match`:** incremental endpoints (`POST`/`PUT`/`DELETE /groups`, `/groups/<name>/upstreams`, `PUT /groups/<name>/upstreams/order`, `PUT /settings`, `POST /toggle`). If you send `If-Match` and it is stale or invalid, the response is **412**; if omitted, they run against the current generation for compatibility with older clients. The panel always sends the `revision` from its last read.
- **Handling 412:** do not blindly resend your old body. Re-read `GET /config`, review differences against the new YAML, then retry with the fresh `ETag`.
- `POST /reload` reads from disk and applies without writing or creating `.bak`, and does not take `If-Match`.

### Endpoint table

| Method | Path | Purpose |
| :--- | :--- | :--- |
| `GET` | `/__linkgate/ui` | Web panel (also at `/`) |
| `GET` | `/__linkgate/v1/health` | Liveness (no token required) |
| `GET` | `/__linkgate/v1/status` | Kernel version, config path, service/route state, pending restarts |
| `GET` | `/__linkgate/v1/stats` | Counters, caller matrix, ring usage, storage footprint |
| `GET` | `/__linkgate/v1/events` | Event stream (`group`/`stream`/`kind`/`after`/`limit` query params) |
| `GET`/`PUT` | `/__linkgate/v1/settings` | Read settings / patch global settings (`PUT` optional `If-Match`) |
| `PUT` | `/__linkgate/v1/ui/order` | Persist `sort_mode` (`manual`/`recent`/`added`) and/or `service_order` (requires `If-Match`) |
| `GET`/`PUT` (also `POST`) | `/__linkgate/v1/config` | Read YAML, groups, and `ETag` / write full YAML (write requires `If-Match`) |
| `POST` | `/__linkgate/v1/config/preview` | Dry-run diff preview (`affected_services`, `new_tls_skip_verify`, `pending_restart`) without writing (requires `If-Match`) |
| `POST` | `/__linkgate/v1/reload` | Reload config from disk without creating `.bak` (≈ `SIGHUP`) |
| `POST`/`PUT`/`DELETE` | `/__linkgate/v1/groups` | Create service (may include `upstreams`, returns 201), update fields, or delete (`{"name":"..."}`); name is in the JSON body. `PUT` rejects `upstreams` changes |
| `POST`/`PUT`/`DELETE` | `/__linkgate/v1/groups/<name>/upstreams` | Create (returns 201), update, or delete a route under service `<name>` (name in JSON body; `DELETE` accepts only `name`) |
| `PUT` | `/__linkgate/v1/groups/<name>/upstreams/order` | Reorder via `{"order":["a","b",...]}` (priorities rewritten 10, 20, 30…; optional `If-Match`) |
| `POST` | `/__linkgate/v1/probe` | Probe one route now (`group`, `upstream` query params) |
| `GET` | `/__linkgate/v1/probes` | Probe history for a route (`group`, `upstream` query params) |
| `POST` | `/__linkgate/v1/toggle` | Runtime-only pause/resume (`group`, `upstream`, `enabled` query params; `enabled=false` pauses, omitting resumes). No config write; 409 if disabled in config |
| `POST` | `/__linkgate/v1/update/check` | Query GitHub Releases for a newer release |
| `GET` | `/__linkgate/v1/update/status` | Read update check state and `install_method` |
| `POST`/`DELETE` | `/__linkgate/v1/update/download` | Download or cancel a release asset download (loopback peer and loopback `Host` required, plus `X-Linkgate-Token` header) |

## Roadmap

- Generic TCP forwarding (SSH, database ports): `protocol: tcp` is reserved in the schema and `tcp_connect` probes test TCP handshakes, but **neither provides TCP port forwarding yet**.
- HarmonyOS support: verification in progress, not a committed release target.

## License

[MIT](LICENSE)
