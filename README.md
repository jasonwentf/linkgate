# Linkgate

[![中文文档](https://img.shields.io/badge/文档-中文-red.svg)](README.zh.md)
![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)
![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)
![macOS](https://img.shields.io/badge/macOS-000000?logo=apple&logoColor=white)
![Windows](https://custom-icon-badges.demolab.com/badge/Windows-0078D6?logo=windows11&logoColor=white)
![Linux](https://img.shields.io/badge/Linux-FCC624?logo=linux&logoColor=black)

Linkgate is a transparent HTTP reverse proxy that runs locally. It gives every client tool on your machine one fixed local address, and silently fails over between multiple upstream routes in the background.

![Linkgate dashboard](docs/images/dashboard.png)

When you run tools like Claude Code, Cursor, Codex, or OpenCode against a remote inference service, that backend usually sits behind several paths at once — Tailscale, ZeroTier, a Cloudflare Tunnel, a self-hosted FRP relay. Hardcode any one of those addresses into every tool, and the moment that tunnel flaps or drops, everything errors at once and you end up editing configs by hand. Linkgate listens on a fixed local port instead. Clients point at localhost; it picks the first reachable route and forwards. Clients never see the switch.

Everything it forwards stays transparent. It moves bytes without touching the request body, the `Authorization` header, or model parameters, and it leaves gzip handling alone by default. It does not parse traffic to count tokens — it only counts requests, failures, failovers, and latency. To prevent double-billing or duplicated work upstream, it only fails over before a single byte has been sent. Once a connection is established, a stalled header or a broken stream returns `502`; it never replays a request on another route.

## How it works

A **service** (`groups` in the config) is a local listen port plus the backend it forwards to. You can run several, one port each. Under every service you attach **routes** (`upstreams`) — the paths that reach that backend — each tagged with a **channel** (`kind`: Tailscale, ZeroTier, Cloudflare Tunnel, FRP, direct, or your own label). When the top route can't establish a connection, Linkgate moves down the priority list.

Timeouts are layered so failover stays fast without punishing slow inference: connect `2s`, TLS handshake `5s` so a dead route fails quickly; upload idle `60s` measured on actual progress, so a big request body still finishes on a slow route; response-header and stream idle `900s` for thinking models that take minutes to emit a first byte; and `reconnect_after_idle` (default `60s`) redials pooled connections that went stale, turning a silent reuse failure into a clean connect failure that can legitimately trigger failover.

## Features

**Multi-route failover with request buffering.** Routes sort by priority, lowest number first. The request body is fully buffered on ingress (under `8 MiB` in memory, above that into a temp file, `128 MiB` cap) so a failed connect can be replayed to the next route intact. Per-route guards handle channel quirks — e.g. Cloudflare Tunnel's ~100s edge timeout can be excluded from large bodies via `max_body_bytes`, and `failure_statuses: [524]` marks that status as a route fault. Ordinary upstream `5xx` is treated as the backend's own problem, not a route failure.

**Reachability-aware health probes.** Background probes (`http` or `tcp_connect`) plus real-request feedback track route health; routes past the failure threshold drop out of rotation, with unhealthy routes kept as last-resort fallbacks. A probe classifies results as `healthy`, `auth`, `notfound`, `server_error`, or `unreachable` — a `401` or `404` counts as *connected*, not broken, so an auth-gated endpoint doesn't look like a dead route.

**UA rules (`ua_rules`).** Per service, ordered rules pin matching clients to a preferred route: `[{match, line, comment}]`, with substring / `exact:` / `prefix:` / `regex:` matching (case-insensitive). A pin is a preference, not a lock — an unhealthy target is still tried first and falls back on a clean connect failure. Rules are frozen per request, so in-flight requests keep their original target across config reloads.

**Dashboard and caller→route flows.** A zero-dependency single-page panel (embedded HTML + vanilla JS) serves the UI. The dashboard shows every service with live route, health, and counters, sortable by config order / recency / volume. Each service page shows route cards plus a caller→route flow graph — callers are normalized to friendly classes (Claude Code, Codex, OpenCode, ZCode, curl, Python, …) and line width tracks request volume. Raw `User-Agent` strings are never stored.

![Dashboard](docs/images/dashboard.png)

**Structured editing with transactional saves.** Add, edit, delete services and routes through forms, or drag to reorder — no YAML hand-editing needed (a full-YAML editor remains under Settings → advanced). Every save validates, stages new listeners, writes a `.bak`, then atomically swaps the config; a failed preflight leaves the old runtime untouched.

**Bottom drawer with dual event rings.** `⌘J` / `Ctrl+J` or a drag handle opens a global event and runtime drawer. Lifecycle events (failover, health, config) live in a separate ring from request logs, so a burst of request errors can't flush important entries.

**Grouped settings with honest effect labels.** Settings are grouped (events & logs, health probe, retry, concurrency, HTTP timeouts, startup resources) with per-field labels: hot, next cycle, or restart-required. Startup resources save but only apply on restart.

**Pure Go, cross-platform.** The kernel is dependency-free Go (no cgo): one static binary for macOS (arm64/amd64), Linux (amd64/arm64), Windows (amd64). An optional tray (`linkgate-tray`) shows the active route per service in the macOS menu bar / Windows tray.

![Service page with flow graph](docs/images/service.png)

## Getting started

Requires Go 1.27.1+.

```bash
make build                 # build kernel to bin/linkgate
./bin/linkgate -init       # write ~/.linkgate/config.yaml (won't overwrite)
./bin/linkgate -check      # validate config
./bin/linkgate -doctor     # probe every route, no listeners
./bin/linkgate             # run
```

The panel opens at `http://127.0.0.1:8766/__linkgate/ui`. A `0600` admin token is generated at `~/.linkgate/admin.token` on first run. `make dist` cross-compiles all platform binaries into `bin/dist/`.

## Config example

```yaml
version: 1
admin:
  listen: 127.0.0.1:8766

groups:
  - name: axonhub
    listen: 127.0.0.1:8765
    protocol: http
    ua_rules:
      - match: claude-code
        line: tailscale
        comment: prefer Tailscale for Claude Code
    upstreams:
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
        max_body_bytes: 2097152
        failure_statuses: [524]
```

See `configs/linkgate.example.yaml` for the full field reference.

## Deployment

### macOS

Download `Linkgate-x.y.z.dmg` from [Releases](https://github.com/jasonwentf/linkgate/releases) and drag `Linkgate.app` into **Applications**. Alternatively, use the [project tap](https://github.com/jasonwentf/homebrew-tap) once its first supported release lands (0.4.2 is disabled):

```bash
brew install --cask jasonwentf/tap/linkgate
```

If Homebrew asks for trust, trust only this cask with `brew trust --cask jasonwentf/tap/linkgate`, then retry. Launch Linkgate from Applications, not the mounted DMG. On a fresh install, the menu bar app registers a per-user LaunchAgent and starts the kernel. The app has an ad-hoc signature and is not notarized. If Gatekeeper blocks it, choose **System Settings → Privacy & Security → Open Anyway**. An upgrade may require approval again.

Upgrade with `brew upgrade --cask jasonwentf/tap/linkgate`. Open Linkgate from Applications, then choose **恢复后台服务** (Restore background service) in the menu bar to restore the missing registration. Reopening the app alone does not restore it. If you previously ran the kernel’s `-uninstall`, the menu will not undo it. `brew uninstall --cask jasonwentf/tap/linkgate` keeps everything under `~/.linkgate`, including with `--zap`. If a script installation owns the same service, Linkgate refuses to stop or replace it.

For command-line installs, prebuilt `.tar.gz` archives are still included in each release, and `./scripts/install-macos.sh` (with `./scripts/uninstall-macos.sh`) remains available.

### Windows

![Windows](https://custom-icon-badges.demolab.com/badge/Windows-0078D6?logo=windows11&logoColor=white)

For Windows 10/11 x64, use the graphical setup wizard. No Go toolchain or administrator account is needed.

1. Download `Linkgate-Setup-x.y.z-win64.exe` from [Releases](https://github.com/jasonwentf/linkgate/releases), for example `Linkgate-Setup-0.4.0-win64.exe`.
2. Double-click the installer. Because the binary is unsigned, SmartScreen will prompt "Windows protected your PC". Click **More info**, then **Run anyway**.
3. Step through the wizard from the welcome page (**Next** three times, then **Install**). "Start the tray and kernel at sign-in" is checked by default. On the completion page, keep **Launch Linkgate and open panel** checked and click **Finish**.
4. A colored Linkgate icon stays in the bottom-right system tray (click `^` if Windows hides it). On a fresh install, `~/.linkgate\config.yaml` starts with an empty `groups` list, and the panel guides you through adding your services and routes.

Files are installed to `%LOCALAPPDATA%\Linkgate`. `linkgate.exe -install` no longer registers a scheduled task. When you enable "Start the tray and kernel at sign-in", a shortcut in your Startup folder opens the tray at sign-in. The tray starts the kernel without a console window if no instance is already using the management port. It will not restart a stopped kernel on its own; choose **重试连接** (Retry connection) to try again.

Reinstalling or upgrading keeps your configuration and token. If an older Linkgate scheduled task belongs to your Windows account and this installation, the installer removes it. A console window may still flash during setup; the tray-started kernel does not keep one open. Tray diagnostics are in `%LOCALAPPDATA%\Linkgate\logs\tray.log`.

**Portable ZIP and updates.** Releases also retain `linkgate_x.y.z_windows_amd64.zip` as a portable fallback (binaries and example config only; it does not register startup entries — use the wizard installer for installation). In the tray menu, choose **检查更新** (Check for updates), then open the release page if a newer version is available. The tray does not download or install updates for you.

### Linux

**Recommended: install the deb/rpm package.** Download the package for your architecture from [Releases](https://github.com/jasonwentf/linkgate/releases) and install it with your package manager:

```bash
# Debian / Ubuntu / Mint (use arm64 instead of amd64 on ARM machines)
# Replace 0.4.0 with the latest version shown on the Releases page
curl -fLO https://github.com/jasonwentf/linkgate/releases/download/v0.4.0/linkgate_0.4.0_amd64.deb
sudo apt install ./linkgate_0.4.0_amd64.deb

# Fedora / RHEL
sudo dnf install ./linkgate_0.4.0_amd64.rpm  # same version note as above
```

The service is enabled and started automatically (`systemctl status linkgate` to confirm). The config is generated at `/etc/linkgate/config.yaml` on first install; follow the panel to add your services and routes. To upgrade, install the newer package the same way — a running service restarts automatically while your config and token are preserved.

You can also install from source (`make build`, copy `bin/linkgate` to `/usr/bin/`, set up `deploy/linkgate.service`, then `systemctl enable --now linkgate`) if you prefer not to use a package manager. The unit checks the config before starting and uses `ProtectSystem=strict` with only `/etc/linkgate` and `/var/lib/linkgate` writable.

When upgrading from a `.deb` or `.rpm` package at version 0.3.0 or earlier, the old package's removal script stops and disables Linkgate once. On RPM systems this can happen after the new package has tried to restart it. After the upgrade finishes, run `sudo systemctl enable --now linkgate` once if you want the service running.

When upgrading from this release or later, the installer restarts Linkgate only if it is running. A stopped service stays stopped, even if enabled at boot. Upgrades do not change whether Linkgate starts at boot.

## Management API

Listens on `127.0.0.1:8766` only. All `/__linkgate/v1/*` endpoints (except `/health` and the panel) need the `X-Linkgate-Token` header; mutating calls also check `Origin`.

| Method | Path | Purpose |
| :--- | :--- | :--- |
| `GET` | `/__linkgate/ui` | Web panel |
| `GET` | `/__linkgate/v1/health` | Liveness (no token) |
| `GET` | `/__linkgate/v1/status` | Live service/route state |
| `GET` | `/__linkgate/v1/stats` | Counters, caller matrix, ring usage |
| `GET` | `/__linkgate/v1/events` | Event stream (`group`/`stream`/`kind`/`after`/`limit`) |
| `GET`/`PUT` | `/__linkgate/v1/settings` | Read / patch global settings (hot / next-cycle / restart) |
| `PUT` | `/__linkgate/v1/ui/order` | Persist service sort |
| `GET`/`PUT` | `/__linkgate/v1/config` | Read / submit full YAML |
| `POST` | `/__linkgate/v1/reload` | Reload from disk (≈ `SIGHUP`) |
| `POST`/`PUT`/`DELETE` | `/__linkgate/v1/groups[/<name>/upstreams]` | Service & route CRUD |
| `PUT` | `/__linkgate/v1/groups/<name>/upstreams/order` | Reorder routes |
| `POST` | `/__linkgate/v1/probe` | Probe one route |
| `POST` | `/__linkgate/v1/toggle` | Runtime enable/disable a route |

## Roadmap

- Generic TCP forwarding (SSH, database ports) — `protocol: tcp` is already reserved in the schema.
- HarmonyOS support (verification in progress).

## License

[MIT](LICENSE)
