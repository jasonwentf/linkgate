# Linkgate 架构

> 一句话：给各类调用工具一个固定的本地地址，背后挂多条通往同一个后端的网络线路，哪条通用哪条。

## 1. 定位与边界

Linkgate 是**传输层**的透明反向代理。它不理解模型、渠道、Token、计费、请求体结构，只做四件事：

1. 收下请求（含完整请求体）；
2. 按优先级挑一条线路；
3. 原样转发，原样流回；
4. 记录每条线路的成败与切换次数。

明确不做：模型路由、渠道管理、Token 统计、协议转换、改请求头/请求体、接管系统路由、修改 DNS 或 Clash 规则。

## 2. 进程结构

```
cmd/linkgate          内核（纯 Go，无 cgo，darwin/windows/linux 都能编译）
cmd/linkgate-tray     托盘外壳（macOS 用 cgo，Windows 纯 Go；Linux 不提供）
internal/app          配置、状态、代理引擎、健康检查、管理接口
internal/ui           内嵌单页面板（原生 JS，无框架）
```

托盘是可选壳：内核单独跑在服务器上也能用（面板用浏览器打开）。

macOS 安装包内的托盘在 App 位于 `/Applications` 或 `~/Applications`（排除 `/Volumes` 与 App Translocation）时进入安装包运行模式（`runInstalledTray`）：用 `systray.RunWithExternalLoop` 配合 Cocoa 主线程（`LSUIElement=true`），由 `LinkgateAppDelegate` 接管 `kAEOpenApplication` 与 `kAEReopenApplication` AppleEvent。只有发送方验证为 Finder（或发送方为 LaunchServices 且事件原始地址为 Finder）、且非登录项/登录服务项/状态恢复等后台事件时才投递打开面板意图。`installedPanelRequest`（`cmd/linkgate-tray/installed_panel.go`）在托盘循环内合并并发触发并在 10 秒期限内核实后台归属与管理目标（URL 不含 token），随后用 `/usr/bin/open` 交给系统默认浏览器（普通浏览器页面，不走 Chromium app 窗口）；核实不到可信连接、后台更新/恢复中或默认浏览器打开失败时各只弹一次 `NSAlert` 引导用户去菜单栏处理。后台服务已登记但未加载时，只有可信 Finder 主动打开/重开且后台断连才弹一次确认；确认后在安装锁内严格核验同一份既有登记（安装标记/plist 结构归属/程序与配置字节/管理接口未禁用/未更新/job 未加载且未禁用/无进程或端口冲突），确认期间变化即中止，只用既有 plist `launchctl bootstrap`，不 bootout、不重装、不启用、不改写也不重试，不接管手工或旧内核；登记缺失仍走菜单栏「恢复后台服务」。登录项、后台启动或 `open -g` 不保证触发打开面板；原有「打开面板」「重试连接」等托盘入口保留，macOS 托盘另增语言子菜单（跟随系统/简体中文/English，仅本机托盘，独立于浏览器面板），Windows 托盘保持中文。DMG 窗口布局由 `deploy/macos/dmg/layout.json` 定义（窗口 660×420，图标 128px，`Linkgate.app` 在左 `[168,192]`，`Applications` 在右 `[492,192]`），背景图提示从左往右拖拽复制；构建时 `deploy/macos/dmg-layout.py` 直接写入 `.DS_Store`（`hdiutil makehybrid` 全程不挂载镜像、不与 Finder 交互），产出 UDZO 后做字节往返核对。拖入「应用程序」只是复制 App，不会启动它。

## 3. 一次请求的生命周期

```
client → linkgate:8765
  ├─ 读完整请求体（<8MiB 用内存，否则落临时文件；上限默认 128MiB）
  │    · 超限、本地读失败、无符合候选线路 → 本地拒绝（outcome=local_rejected），不发往上游
  ├─ 候选排序：可用线路（按 priority）→ 不可用线路（按 priority，兜底）
  │    · 配置禁用或运行时临时暂停的线路、请求体超过该线路 max_body_bytes 的线路直接排除
  │    · UA 规则命中且目标仍具备候选资格时移到最前（见 UA pinning）
  │    · 目标 URL 按服务 path_mode 策略合并线路 base 与请求路径（legacy 文本拼接 / segments 分段 RawPath 拼接，见第 8 节）
  ├─ 尝试：connect(2s) → TLS → 发请求 → 等响应头（内置默认 600s，组可覆盖；-init 与示例 YAML 写 900s）
  │    ├─ 拿到响应头 → 立刻回写状态行/头，逐块 flush 流式转发（outcome=response_received；流中途断为 response_interrupted）
  │    └─ 失败 → 用 httptrace 区分「连接建没建成」（换线许可）与「是否收到响应」（outcome 分类）
  │         ├─ GotConn 未触发（connect_failed）→ 可换下一条线路重试（安全）
  │         └─ GotConn 已触发（含部分写出/等响应头超时/流前中断）→ 不重发，outcome=result_unknown；
  │              尚未向客户端写出响应头时返回 502 结构化错误
  └─ 记录：选了哪条、试了几次、建连耗时、总耗时、状态码、outcome 与归一 UA 类别；不记请求路径/查询串或原始 UA
```

请求终态用 `RequestOutcome`（定义见 `internal/app/outcome.go`）表达传输层证据，与业务成败分开：

| `outcome` | 含义 | 是否换路 | 计数与展示边界 |
|---|---|---|---|
| `local_rejected` | 本地拒绝（如请求体超上限 413、读体失败 400、无候选线路 503），未发往上游 | 不换路（503 无候选即终态） | 计入线路无关的服务请求失败事件；`ua_lines` 空线路单元的候选类别之一 |
| `connect_failed` | 到上游连接未建立（`GotConn` 未触发），未收到上游响应 | 可换路（受 `retry.mode` / `max_attempts` 限制） | 可换线失败记尝试与换线；空线路单元标「连接未建立」 |
| `result_unknown` | 拿到连接或已写请求头，但未收到上游响应头；上游可能已处理 | 绝不换路 | 返回 502 `linkgate_upstream_result_unknown`；空线路单元标「结果未知」并提示勿盲目重发 |
| `response_interrupted` | 收到响应头后传输中断：流空闲超时、响应被截断，或客户端仍在线时向客户端写出失败 | 绝不换路 | 计入线路失败与 `outcomes`；响应头已发出时只能中止流（`http.ErrAbortHandler`），不能再承诺返回 HTTP 502 |
| `response_received` | 收到完整上游响应（包括 4xx、5xx 或命中 `failure_statuses` 的响应） | 绝不因状态码换路 | 记在真实线路落点；5xx 或 `failure_statuses` 仍按原规则计 `requests_failed` 与线路故障，但不改变 `outcome=response_received` |
| `client_canceled` | 客户端主动取消（请求 context 在收尾时已取消，含流中途客户端断开） | 不换路 | 只用于事件：服务 `total` 与 `canceled` 各加一，不进 `ua_lines` 与 `outcomes` 统计，不算线路故障 |

「无落点」不等于「未送达」：`ua_lines` 里 `line == ""` 表示没有可归入真实线路的上游响应记录。内核为单元维护 `outcomes` 五类计数（缺省为 0、不序列化零值）；单个单元只有在单一已知类别精确占满其 `count` 且无未知字段时才显示对应细分标签（本地拒绝 / 连接未建立 / 结果未知 / 应答后中断 / 有上游响应记录），否则单元本身回落为「未取得上游响应记录」。同一服务的多个空线路单元聚合到同一虚拟节点时，若各单元标签种类不同，面板标为「结果不一（含未知）」并按是否含结果未知给出勿盲目重发提示，避免把已发出的 POST 误称「未送达」。发给客户端的 502 JSON 形如 `{"error":{"type":"linkgate_local_rejected|linkgate_upstream_unreachable|linkgate_upstream_result_unknown","group":...,"upstream":...,"message":...,"outcome":...}}`。

## 4. 为什么只在「连接未建立」时换线路

- 连接没建立（`GotConn` 未触发）= 不会把完整请求交给上游处理，重发不会重复计费，此时失败分类为 `connect_failed`。
- 拿到连接（`GotConn` 已触发）后，即使一个字节都没收到响应，也无法证明上游没收到请求体或已开始处理；这类无响应失败分类为 `result_unknown`，宁可返回 502 交给调用方核实也不重发。
- 流已经开始输出后中断（`response_interrupted`），任何代理都无法在另一条连接上续写；必须由调用方自己处理重试。上游已经返回的 4xx/5xx 是 `response_received`，同样不换线。
  这是权责边界，不是缺陷。`outcome` 只用于观测与错误说明，换路许可本身仍只看 `GotConn`。

判定不用错误类型、更不用错误字符串——评审实测过两次：

- TLS 层可以在服务端读完整个 POST 之后才返回畸形记录；
- Happy Eyeballs 下一个地址拨号失败、另一个成功，请求头已经写出若干字节才报错，
  而 `WroteHeaders` 还没触发。

部分写出的字节通过 httptrace 观察不到，所以许可条件只有一个：

| 信号 | 含义 |
|---|---|
| `GotConn` 从未触发 | 从未拿到连接，DNS/TCP/TLS 全部失败，零字节发出 → 允许换路 |
| `GotConn` 已触发 | 连接已建立（可能是复用的），此后任何失败都不换路 → 502 |

代价：连接池里的旧连接失效时会直接 502。缓解办法是 `reconnect_after_idle`
（默认 60s）：闲置超过该时长的线路在下次请求前先关掉空闲连接、强制重新拨号，
线路已死时就会表现为干净的拨号失败，从而可以安全换路。

Go 的 `http.Transport` 对复用的空闲连接还有一条内置重试：仅当连接是复用的、且请求还没写出去时才会重试。这条重试是安全的，我们依赖它。

## 5. 超时的分层

| 层次 | 默认 | 说明 |
|---|---|---|
| 建连 | 2s | 线路不通要快速失败，不能拖住请求 |
| TLS 握手 | 5s | |
| 上传无进展 | 60s | 对端接受连接却不读时，请求体不能无限期阻塞；看的是“有没有进展”，不是总时长；直到 `WroteRequest` 才停表 |
| 等响应头 | 600s（组可覆盖；`-init` 生成模板与 `configs/linkgate.example.yaml` 显式写 900s） | 模型思考很久是正常现象，不能当故障 |
| 流空闲 | 600s（同上的默认/示例区分） | 流中途这么久没有任何数据才判定卡死并中断（`response_interrupted`） |
| 空闲连接 | 90s | 连接池回收 |
| 慢速预警 | 120s 未出首字节 | 只记事件，不判定失败 |

所有超时都可配置，面板里也能改。没有「一刀切」的超时。

上游如果把请求体读完了却迟迟不给响应头，上传计时会自动切换成响应头超时，覆盖“最后一块已发完但仍阻塞在 socket 写”的窗口。

## 6. 健康状态与探针策略

- 主动探针：默认每 15s 对每条**运行时启用**（`enabled` 为 true，即配置启用且未临时暂停）的线路发一次探测（默认 `GET /health`，超时 3s 起按通道策略解析，连续 2 次失败判死，恢复需连续 2 次成功，冷却默认 20s）。周期探针在准入时跳过临时暂停和配置禁用的线路。
- 通道 `kind` 参与探针与故障码策略解析（不只是标签）：未显式指定线路 `probe.timeout`、全局 `health.probe.timeout` 或非默认旧 `health.timeout` 时，`tcp_connect` 默认 3s；HTTP 探针下 `kind` 去空格且忽略大小写为 `cf` 时通道默认探针超时 8s，其余 HTTP 通道默认 3s。未显式设置 `failure_statuses`（`nil`）时 `cf` 默认 `[524]`；显式写 `failure_statuses: []` 表示显式关闭、任何状态码都不计为线路故障（`0`/非空数组则按给定列表替换）。解析结果在 `status` 的每条线路 `effective_policy` 中返回：`probe_timeout` 与 `probe_timeout_source`（`line_explicit` / `global` / `channel_default`）、`failure_statuses` 与 `failure_statuses_source`（`line_explicit` / `channel_default`）。
- 流量节流（判定顺序：线路 `probe.suppress_on_recent_success` 布尔指针 → 全局 `health.probe.suppress_on_recent_success` 布尔指针 → `health.suppress_on_recent_success`；各层显式 `true`/`false` 均生效，显式 `false` 同样优先于下一级）：只对当前 `healthy`、上次探针成功、最近一个探测间隔内有合格完整成功请求（`last_qualified_success_at`）且距上次探针不超过 `max(5m, 探测间隔)` 的线路跳过周期探针；降级线路仍走冷却逻辑探测，暂停/禁用线路本就不探。
- 手动「测试」（`POST /probe`）是真实探针：只在启用身份下计入健康检查、可能影响后续选路；对临时暂停或配置禁用的停用线路也会发起探测，仅供诊断（样本写入探针历史环，`live=false`，不改运行健康）。面板按钮提示按启用/停用身份区分说明，停用线路的结果行附「停用期间仅供诊断」。探针票（`probeTicket`）记录配置代际与启停代次（`enableRevision`）：若结果回来时配置代已替换则丢弃；若线路在暂停/启用间切换过或探测起点本就未启用，手动探针样本仍写入探针历史环供查看，但 `live=false`，**不改变运行健康状态、连续成败计数或选路资格**，手动探针事件照常记录结果。周期探针在结果失效时不写样本也不改状态。探针错误文本统一经 `redactURLText` 脱敏。
- 被动失败：真实请求的传输层失败同样计入同一套阈值，但请求观察也受入站/选路时的启停代次约束，避免暂停前的在途失败覆盖恢复后的新状态。配置更新（同线路同名且身份指纹未变）继承探针环、分钟桶、计数与健康状态；身份指纹变化则按新线路重建。
- 判死的线路不参与优先选择，但保留为兜底：三条全死时仍按顺序尝试，并把每条线路的失败原因写进返回体。
- 5xx **不**计入线路故障（那是后端或更深层的问题，不是线路问题）；显式配置的 `failure_statuses`（含 `cf` 通道默认 524）除外，按配置计为线路故障。

## 7. 管理 API（仅回环地址）

所有 `/v1` 接口要求 `X-Linkgate-Token` 头；令牌首次启动生成在 `~/.linkgate/admin.token`（0600）。
写接口额外校验 `Origin`，防止浏览器里的恶意页面改配置。

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/__linkgate/v1/health` | 存活检查（不需令牌） |
| GET | `/__linkgate/v1/status` | 版本、`revision`、运行时长、待重启项、每组每条线路的状态与计数（含 `configured_enabled`、`enabled`、`effective_policy`、`ua_rules`） |
| GET | `/__linkgate/v1/events?after=N&limit=200` | 增量事件（带 `outcome`、`request_class` 等字段） |
| GET | `/__linkgate/v1/stats` | 服务级统计、UA 规则与 `ua_lines` 聚合（含每单元 `outcomes`） |
| GET | `/__linkgate/v1/config` | `{path, yaml, groups, revision}`；带强 `ETag` 响应头（值等于 `revision`）与 `Cache-Control: no-store` |
| PUT / POST | `/__linkgate/v1/config` | 整写 YAML，必须带 `If-Match`；校验、预检、原子写盘后热加载，成功返回 `{ok: true}` |
| POST | `/__linkgate/v1/config/preview` | 纯内存预览整份 YAML 变更，必须带 `If-Match`；返回 `{revision, affected_services, new_tls_skip_verify, pending_restart}`，不写盘、不改运行态 |
| POST | `/__linkgate/v1/reload` | 重读磁盘配置并应用（不写盘、不产生 `.bak`）；失败按防覆盖条件恢复原配置 |
| GET | `/__linkgate/v1/probes` | 读取内存探针历史环（支持 `after` 增量与 `window` 参数） |
| POST | `/__linkgate/v1/probe?group=&upstream=` | 立即真实探测一条线路（启用线路计入健康检查；暂停/配置禁用线路也可探测，仅供诊断，不改运行健康） |
| POST | `/__linkgate/v1/toggle?group=&upstream=&enabled=false` | 运行时临时暂停/恢复使用（不写盘）；可带可选 `If-Match`；对配置禁用线路传 `enabled=true` 返回 409 `code: "configured_disabled"` |
| POST / PUT | `/__linkgate/v1/groups` | 创建 / 按不可变 `name` 更新服务（`POST` 可在同一请求里携带 `upstreams` 数组与 `path_mode` 一次原子创建服务与线路；`PUT` 拒绝改 `upstreams`）；可选 `If-Match` |
| PUT / DELETE | `/__linkgate/v1/groups/<name>/upstreams` | 更新 / 删除线路；可选 `If-Match` |
| PUT | `/__linkgate/v1/groups/<name>/upstreams/order` | 原子保存整组线路顺序并重排优先级；可选 `If-Match` |
| GET / PUT | `/__linkgate/v1/settings` | 读取全局设置字段与元数据（带 `ETag` 与 `revision`）/ 补丁更新设置；`PUT` 可选 `If-Match`，成功返回新的 `revision` |
| PUT | `/__linkgate/v1/ui/order` | 保存共享服务顺序与 `sort_mode`（必须带 `If-Match`；带 `service_order` 时必须恰好列全现有服务且不重复，并同步重排配置里的 `groups` 顺序） |
| POST | `/__linkgate/v1/transfer/export` | 按服务导出模板（template）或本人迁移（personal）文件，必须带 `If-Match`；只读配置，不写盘 |
| POST | `/__linkgate/v1/transfer/preview` | 纯内存预览迁移文件与勾选/补录，必须带 `If-Match`；返回逐服务问题项、目标地址与就绪时的预览凭据，不写盘、不监听端口、不连接目标 |
| POST | `/__linkgate/v1/transfer/apply` | 携带与预览完全一致的 file/choices 与预览凭据、同一 `If-Match` 应用；只新增服务，失败不改磁盘与运行态 |
| GET | `/__linkgate/ui` | 面板 |

`status` 返回结构：

```json
{
  "version": "0.4.9",
  "revision": "\"<instance>-12\"",
  "started_at": "2026-10-27T00:00:00Z",
  "uptime_seconds": 1234,
  "config_path": "/Users/x/.linkgate/config.yaml",
  "last_seq": 42,
  "groups": [
    {
      "name": "axonhub",
      "listen": "127.0.0.1:8765",
      "active": "tailscale",
      "upstreams": [
        {
          "group": "axonhub", "name": "relay", "url": "https://<CF_HOST>",
          "priority": 10, "status": "healthy", "configured_enabled": true, "enabled": true,
          "consecutive_failures": 0, "consecutive_successes": 3,
          "last_probe_at": "...", "last_probe_latency_ms": 45,
          "last_probe_error": "",
          "last_request_at": "...", "last_request_latency_ms": 812,
          "last_request_error": "",
          "requests_ok": 120, "requests_failed": 1,
          "failovers_out": 1, "selected_total": 118, "selected_as_backup": 2,
          "effective_policy": {
            "probe_timeout": "8s", "probe_timeout_source": "channel_default",
            "failure_statuses": [524], "failure_statuses_source": "channel_default"
          }
        }
      ]
    }
  ]
}
```

`status` 取值：`healthy` / `unhealthy` / `unknown` / `disabled`。其中 `configured_enabled` 是配置文件里的启用值（`enabled` 省略时默认 true），`enabled` 是运行时实际生效资格（配置启用且未临时暂停）：`configured_enabled=true, enabled=false` 表示「临时暂停」，`configured_enabled=false` 表示「配置禁用」，两者在运行态快照里都可对应 `status=disabled`，但恢复途径不同（临时暂停走 `toggle` 恢复，配置禁用必须改配置保存）。

事件 `kind`：`start` / `request` / `failover` / `health` / `probe` / `config`。请求与换线事件可带 `outcome`（上表六种，含仅事件的 `client_canceled`）、归一后的 `request_class` 与 `status`；事件与统计只保留归一 UA 类别，不存原始 UA 字符串或 UA 规则命中值。

### 强 ETag / `If-Match` 契约

配置版本号 `revision` 是形如 `"<instance>-<generation>"` 的强 ETag（带双引号；`instance` 为进程内随机标识，`generation` 每次成功发布配置代递增，进程重启后变化）。`GET /config` 在响应头返回 `ETag` 并设 `Cache-Control: no-store`，JSON 中的 `revision` 与之相同；`/status` 的 `revision` 也来自同一计数器；`GET /settings` 同样返回 `ETag`（等于 `revision`）与 `no-store`，`PUT /settings` 成功响应返回新的 `revision` 作为提交回执。

- 解析（`configIfMatch`）：要求**单个、非空**的 `If-Match` 值，且必须与当前 `revision` 字符串完全相等；通配符 `*`、弱标签 `W/"..."` 或多值列表都不会匹配当前版本，多个 `If-Match` 头直接判 412。
- 强制接口：`PUT`/`POST /config`、`POST /config/preview`、`PUT /ui/order` 与 `POST /transfer/export`、`/transfer/preview`、`/transfer/apply` 缺 `If-Match` 返回 **428 Precondition Required**（`请先读取配置，并在 If-Match 中提交编辑基线版本`）；版本不匹配或格式非法返回 **412 Precondition Failed**（版本过期提示保留草稿、重新读取审阅差异）。
- 可选接口：`/groups` CRUD、`/groups/<name>/upstreams` CRUD、`/groups/<name>/upstreams/order`、`PUT /settings` 与 `POST /toggle` 接受可选 `If-Match`：带则先核对（过期 412），不带则沿用串行写事务。外部脚本与面板编辑操作都应带上初读 ETag。
- 磁盘并发守卫：HTTP 写事务在入口（持写锁）和原子 rename 前都比对磁盘配置文件字节仍等于本管理器已接受的 `raw`；若文件被外部编辑器改动、删除或变成非普通文件，返回 **412**（`磁盘配置已变更；请先审阅并重载，再重新提交草稿`），运行态不变、不写盘。同目录 staged 临时文件 rename 失败或提交前二次核对失败时恢复原 `.bak`。这是事务级字节比对，不承诺外部编辑器与进程在同一瞬间无竞态写入。

### 整写（commit）与纯预览（preview）

`PUT`/`POST /config`（整写）与 `POST /config/preview`（预览）共用 `wholeConfigLive` 的生效视图计算：若已有 staged 待重启项，则对候选逐项携带待重启字段（`carryPending`，可单独更新或取消待重启值），其余启动资源字段（log 文件/格式/轮转参数、`data_dir`、`admin.token_file`）若与运行值不一致仍报 **409**。

- 预览（`internal/app/config_preview.go`）：用 `decodeConfig` 严格解析、应用默认值后调用 `validate(false)`（只做内存语法与结构校验，**不打开 `tls_ca_file` 等本地 CA 文件**），随后套用 `wholeConfigLive` 复核合并后的生效配置。预览短暂持 `m.mu` 核对 `revision` 并取不可变配置快照后即释放，不执行提交发布；不写 `config.yaml` 或 `.bak`、不创建任何文件、不预绑新监听端口、不联系上游、不改 `m.raw`/`revision`/ETag，响应带 `no-store`。返回：
  - `revision`：本次预览所基于的基线版本；
  - `affected_services`：`[{group, change: "added"|"changed"|"removed"}]`（全局 `retry` / `buffer` / `health` 变化会使各服务按组定义或 HTTP 生效配置差异标 `changed`，纯管理/UI 偏好不算）；
  - `new_tls_skip_verify`：`[{group, upstream}]`，列出 HTTPS 线路中本次新增开启 `tls_insecure_skip_verify`、目标指纹（URL/Host/ServerName/keep_client_host）变更或原本禁用改为启用的线路对象（`keep_client_host` 为 true 时 Host 覆盖不计入目标）；
  - `pending_restart`：预览生效后仍待重启的字段列表。
- 整写（`saveAtRevision`）：先用 `Parse` 完整解析与 `Validate`（含真实加载 `tls_ca_file` 证书材料、检查监听冲突），在写锁内预建 HTTP transports、编译路由与预建监听 plan，失败不改变运行态或磁盘；通过后走 `.bak` 备份与同目录 `0600` 原子替换，并在 `gate` 写锁内一次性发布 store、engine、admin、monitor、事件容量与监听，递增 `generation` 并刷新 `revision`。成功只对新请求与后续探针生效，在飞请求继续使用入站时的配置代与 UA 规则快照。
- 重载（`Reload`）：从磁盘读取并走同一 `commit`（`save=false`，不写 `.bak`）；若失败且磁盘内容仍逐字节等于本次失败的草稿（`restoreConfigFile` 先校验再 rename），才把 `m.raw` 恢复到磁盘；若失败原因是版本过期 412 或外部已再次修改文件，则不覆盖磁盘上的新内容。进程启动创建 `ConfigManager` 时也会核对启动加载的原始字节与当前磁盘字节一致，避免把启动后才写入磁盘的草稿误当作当前运行基线。

### 路径与隐私脱敏

- 业务转发仍按原设计透传路径与查询（除配置的路径前缀拼接/剥离规则外），但成功请求事件只写固定文案「上游返回 `<code>`」，其他请求事件只写「响应流异常结束（可能被截断）: <固定详情>」「客户端取消请求」「切换线路；<固定摘要>」等，不含 `orig.URL.Path` 或原始查询串；`/events`、`/status`、`/stats` 不回显请求路径与查询参数。
- 上游请求错误经 `requestErrorDetail`（`internal/app/outcome.go`）收敛为有限诊断集合（证书类别摘要、网络类别摘要、`EOF`、`unexpected EOF`、`upload made no progress`、`context canceled`、`timeout awaiting response headers`、`TLS handshake timeout`、`i/o timeout`，兜底 `request transport error`），防止底层错误字符串把请求 URI、响应片段或自定义请求头名带进日志和接口。
- 探针错误、API 校验与保存错误返回前统一过 `redactURLText`（`internal/app/redact.go`），把文本中出现的 URL 压成 `scheme://host`（协议相对为 `//host`），剥掉路径、查询和 userinfo 凭据。

## 8. 配置

见 [configs/linkgate.example.yaml](../configs/linkgate.example.yaml)。真实地址只写在用户自己的 `~/.linkgate/config.yaml`，不进仓库、不进示例。

优先级用整数表示，越小越优先；同优先级保持书写顺序。线路 `enabled`（布尔指针，省略为 true）是配置启用开关；运行时临时暂停不写回该字段，通过 `configured_enabled` 与 `enabled` 区分返回。线路可单独设置 `host`、`headers`（CF Access 的 Service Token 放这里）、`tls_insecure_skip_verify`、`failure_statuses`（`null`/省略 = 跟随通道默认，`[]` = 显式关闭）、`probe.timeout` / `probe.suppress_on_recent_success`、独立的建连/响应头超时。`ui.service_order` 与 `ui.sort_mode` 保存共享服务顺序；面板「配置顺序 / 最近调用 / 请求量」查看排序本身只存浏览器 `localStorage`，不写 `ui` 配置。顶栏语言下拉（跟随浏览器/简体中文/English）与主题按钮，以及「布局与外观」的主题、界面语言、概览风格、10 种强调色同样只存 `localStorage`（`linkgate.theme`、`linkgate.lang`、`linkgate.overviewLayout`、`linkgate.accent`；语言默认跟随浏览器并随 `languagechange` 更新，只有显式选择中文/English 才写 `zh`/`en`，选跟随浏览器移除 `linkgate.lang`；`accent` 为 `blue`/`indigo`/`purple`/`plum`/`rose`/`coral`/`amber`/`olive`/`green`/`teal`），不发 `PUT /settings`、不写 `config.yaml`、不触发重载。面板顶栏语言下拉/主题按钮与「布局与外观」下拉双向同步；切换语言不改动用户数据文本或草稿；macOS 托盘另有独立的原生语言子菜单（`dev.linkgate.tray.preferences` / `TrayLanguage`），不写配置。

面板「重新加载 config.yaml」入口与首屏选项分开：零服务首屏的「填写原服务地址」「只创建本地入口」「从迁移文件导入」分别对应主备快速建组、只建本地端口与导入既有迁移文件；磁盘重载只由 设置 → 配置与迁移 →「重新加载 config.yaml」确认框（正文「用当前 config.yaml 更新运行中的服务。」）触发一次 `POST /__linkgate/v1/reload`（把磁盘 `config.yaml` 应用到运行态，不是导入迁移文件，也不是刷新面板页面）。有未保存 YAML 草稿时重载成功后草稿文本仍保留并提示基于旧版本。重载成功提示「已重新加载 config.yaml」不会被随后的断线恢复轮询清掉。

面板 2 秒轮询区分连接故障与本地渲染故障。只有 `GET /status` 的网络错误或 HTTP 非 2xx 进入 `connectionFailure`：401 给固定令牌指引，其他 HTTP 状态只显示状态码（如 `内核返回 HTTP 503（每 2 秒重试）`）而不回显后端 `error` 正文，网络失败显示浏览器 fetch 错误摘要，三者都保持 2 秒重试并在恢复后清除自己的提示。`/status` 成功后的渲染步骤异常进入 `safeRender`/`reportRenderFailure`：状态栏保持「面板已连接后台」，只显示固定文案「面板界面渲染异常（后台已连接，每 2 秒自动重试恢复）」，异常原文不进通知或 `console.error`（防泄露地址/凭据/配置），不抛未处理拒绝，也不写表单、设置或 YAML 草稿；下一次完整渲染成功自动清除。断线提示与渲染提示各自记录所有权文本，只在当前通知仍为自己所设时才清空，因此不会误清「已重新加载 config.yaml」或复制失败等后续操作反馈；真断线提示也不会被渲染提示覆盖。具体写操作（如 `POST /reload`）仍在各自弹窗内显示真实后端错误，不走状态轮询的脱敏简写。

### 路径拼接模式（`path_mode`）

服务级字段 `path_mode`（YAML/JSON 同名，`omitempty`）支持 `legacy` 与 `segments` 两种路径模式，路径策略在配置代编译时定稿（`compileRequestPath`），请求入站绑定代际后不再随中途配置切换改变。

- **取值与默认：** 省略、`""` 或 `"legacy"` 都是旧行为（legacy），转发目标拼接与既有版本完全一致；`"segments"` 启用分段模式。其他任何字符串在配置校验时报 `path_mode 只支持 legacy 或 segments`。
- **结构化接口与面板入口（`POST`/`PUT /__linkgate/v1/groups`）：** 接受字符串 `path_mode`；`null`、布尔值或非法字符串一律返回 400（`null` 报 `path_mode 必须为字符串`），且不替换运行快照或回显非法值。`PUT` 省略该字段保留原模式；显式传 `""` 回到缺省 legacy 别名。字段持久化到 YAML，非空时也在 `GET /config` 的结构化 `groups` 里返回。面板「接入服务」主备弹窗固定写入 `path_mode: "segments"`；进阶「只创建本地入口」省略该字段（legacy）；编辑已有服务表单不提供 `path_mode` 下拉、保持原值不变。直接修改 `path_mode` 本身走 YAML 或结构化接口。
- **上游 URL 校验：**
  - legacy：沿用原有解析规则（拼接只用线路 `url` 的路径部分，客户端查询串透传、线路 URL 查询参数不合并，也不校验下面的严格编码限制）。
  - segments（`g.upstreamBase`）：线路 `url` 不允许携带 userinfo、查询串（含空 `?`）或 fragment（含空 `#`），报错统一为固定文案 `segments 模式的上游 url 不允许 userinfo、query 或 fragment`，不回显其中的敏感值；若解析出的 `RawPath` 非空且不等于规范 `EscapedPath()`（如路径中混有未编码空格与 `%2F`），拒绝并报 `segments 模式的上游 url 路径须正确使用百分号编码`。
- **防自指校验（所有 `path_mode` 生效）：** 在 `upstreamBase` 解析通过后，后端用 `validateUpstreamSelfReference(g.Listen, base)` 做**纯静态**比对（不发 DNS、不外呼）：把默认端口（http 80 / https 443）归一，比对服务 `listen` 与上游 URL 的主机/端口，识别 `localhost`/`127.0.0.1`/`::1` 回环别名及通配监听对本机回环的覆盖；命中时校验报错 `上游 URL 指向本服务自身监听地址/端口（自指），请改用不同的主机或端口`，防止误把 Linkgate 本机入口填回上游形成转发环。
- **legacy 转发拼接（不变）：** `path = incoming.Path`（Go 已把 `%2F` 解码成 `/`）；若 `TrimSuffix(strip_prefix, "/")` 非空且 `strings.HasPrefix(path, prefix)` 成立就做纯文本 `TrimPrefix`（所以 `/v1` 会把 `/v10/models` 剥成 `/0/models`），结果为空时补 `"/"`；再与 `TrimSuffix(base.Path, "/")` 直接拼接，`RawQuery = incoming.RawQuery`。`url.URL` 只设 `Path` 不设 `RawPath`，重发时编码统一重算，原 `%2F` 会变成真正的路径分隔符 `/`。不清理 `..`、不去重 `/v1` 重叠，也不因 `kind` 是 `cf`/`frp` 而特殊去重。
- **segments 转发拼接：**
  - `strip_prefix` 先去掉末尾一个 `/`；非空时必须以 `/` 开头且满足规范百分号编码（`url.PathUnescape` 成功，且重建的 `EscapedPath()` 与原串逐字节相等，避免保留字符未编码或非法转义），否则报 `strip_prefix 在 segments 模式下须为以 / 开头的有效 URL 路径` 或 `须为有效 URL 路径，保留字符需使用百分号编码`。
  - 前缀先按字面 `/` 切成段、再逐段百分号解码；匹配请求路径 `EscapedPath()` 时同样先按字面 `/` 切段再比较各段的解码值。因此只有完整段都匹配才剥离：`/v1` 不会剥 `/v10/models`，`/v1` 也不会剥 `/v1%2Fmodels/a`（`%2F` 在段内不是分隔符）；而编码写法不同但解码值相同的段可以匹配（如 `%761` 可对应 `v1`）。任何一段不匹配就原样保留整条请求路径。全部剥完剩余为空时路径为 `"/"`。
  - 拼接用 `TrimSuffix(base.EscapedPath(), "/") + path` 得到 `RawPath`，同时写入其 `url.PathUnescape` 结果到 `Path`，只去掉接缝处一个字面 `/`；`RawQuery` 与 `ForceQuery` 原样透传。保留 `%2F`（及原始十六进制大小写）、`+` 与查询编码，不清洗 `//` 或 `..`，也**不做**线路 URL 路径与客户端路径的去重（`/v1` + `/v1/models` 仍拼成 `/v1/v1/models`）。`req.Host` 未配覆盖时取目标 `target.Host`。
- **探针路径：** 探针相对线路目标 URL 的基础路径拼接，**不套用服务的 `strip_prefix`**。legacy 用 `&url.URL{Path: ...}` 拼接（含 `%2F` 的探测路径会被二次转义成 `%252F`）；segments 先经 `probeRequestPath` 校验（空值默认 `/health`，缺开头 `/` 自动补，之后须满足 `parseEscapedPath` 规范路径、不能含查询串，否则配置校验报 `segments 模式的探测路径 ...`、运行期探测报 `探测路径 ...`），再走 segments 的 `RawPath` 拼接，使 `%2F` 等编码原样发到上游。
- **身份与在途冻结：** `upstreamIdentity` 只在 `path_mode == "segments"` 时把 `path_mode` 与去尾斜杠的 `strip_prefix` 纳入身份指纹；省略与显式 `"legacy"` 指纹相同、不触发计数或健康重置。从 legacy 切到 segments（或反向切换）、或在 segments 下修改 `strip_prefix`，都视为线路身份变化：不继承累计计数、健康状态、临时暂停与探针环。请求在入站缓冲体时已绑定所属代际的 `pathPolicy`，缓冲期间修改 `path_mode` 不会改变这笔在途请求的目标路径，新入站请求用新代策略。

## 9. 配置事务与协议边界

`ConfigManager` 是 YAML 保存、JSON CRUD、SIGHUP/API reload 的唯一写入口，串行处理更新（写锁 `m.mu` 与发布门 `gate` 顺序固定：先 `m.mu` 后 `gate`）。HTTP 写接口在锁内先核对 `If-Match` 基线与磁盘文件字节（见上节），再从上次已接受的 `saved` 克隆变更，保证 staged 的待重启字段在无关 CRUD 中不丢失。事务先严格解析并全量校验，预建 HTTP transports、路由与监听 plan；任何准备失败都不改变运行态。写盘采用同目录 `0600` 临时文件、Sync、rename，提交前后各做一次磁盘字节核对，成功保存保留上一份已接受 YAML 到 `.bak`；rename 或核对失败时恢复原 `.bak`（若连恢复也失败则明确报错）。提交阶段（短 `gate` 写锁内）发布新状态表 `store.Load`、engine 代际、admin、monitor、事件容量与监听并递增 `generation`，没有可失败操作。临时暂停只在相邻两代「同服务名 + 同线路名 + 身份指纹（URL、Host、keep_client_host、TLS 校验开关、ServerName、CA 指纹与合并请求头；segments 模式另含 `path_mode` 与 `strip_prefix`）相同 + 新旧配置均启用 + 旧运行态处于暂停」时继承；身份相同也继承探针环、分钟桶和累计计数，被删后重建或身份变化不继承。外部 reload 成功不创建 `.bak`；失败仅在磁盘仍等于本次失败草稿时恢复上次接受的 YAML，恢复失败会明确报错且不覆盖外部新写入。进程崩溃/断电与外部编辑器在最后一次字节核对之后同一瞬间写入不在跨文件事务保证内。

`ListenerManager` 只负责地址到 `ListenerHandler` 的 socket 生命周期，不含 HTTP 路由。`ListenerHandler` 提供 Serve/Update/Shutdown。当前适配器为 `HTTPListener`，未来 TCP 引擎可提供自己的 serving loop。相同地址复用 socket，新的 handler 通过原子指针替换，keep-alive 下次请求也用新 handler；移除监听立即关闭端口，已有请求最多 5s drain。

组 `protocol` 默认 http，tcp forward 暂未支持；线路 `kind` 影响默认探针时限与默认 `failure_statuses` 策略（见「健康状态与探针策略」节），但不改变 `priority` 顺序或路径去重。健康探针通过 `healthProbe` 按 `probe.type` 分派，当前提供 HTTP 和纯 dial 的 `tcp_connect`。探针包含线路目标基础路径与自身探测路径的拼接、组级头及 timeout_overrides，不依赖转发引擎实现，也不套 `strip_prefix`。全局并发 budget 在 reload 前后共享，默认所有组合计 64；每组上限仍为 64。

结构化 API 的完整方法、字段、合并语义和错误码见 README 的“结构化配置 API”。PUT 按 name 更新已给字段；maps/lists 整体替换；CRUD 会重新序列化 YAML，原注释在 `.bak` 中保留，当前文件注释不保留。日志文件/格式/级别/轮转参数（level、ring_size 除外；`log.ring_size` 与 `log.level` 可热更新）、`data_dir`、`admin.token_file` 为启动资源，整写直接改值返回 409，经 `PUT /settings` 保存则记为 `pending_restart` 并在重启后生效；`PUT /ui/order` 必须携带强 `If-Match` 才能写共享服务顺序，避免并发窗口互相覆盖整份顺序。

### 批量建组（面板主备一次创建的接口基础）

`POST /__linkgate/v1/groups` 严格解码为完整 `GroupConfig`，可以在一次 `POST` 里同时带 `upstreams` 数组（服务端按 name 校验重复、按组校验线路规则）与 `path_mode`。整个回调在 `manager.mutateAtRevision` 的一次写事务里执行：`checkWrite`（可选 `If-Match` + 磁盘字节核对）→ 克隆 `saved` → 追加整组（含线路）→ `commit` 做全量 `Parse`/`Validate`、`upstreamBase` 与路径/探测路径校验、预建 transports 与全部监听 plan、原子写盘（含 `.bak`）并在发布锁内一次切换。任一步失败都不会发布，磁盘与运行态不变，也不会留下只有服务没有线路的空服务组。后端天然支持「先建空服务、后逐条加线路」的分步 CRUD（`POST` 不带 `upstreams` 合法），但 `PUT /groups` 明确拒绝用该接口改 `upstreams`（400，引导用线路子接口）。

面板首用主备弹窗复用这条批量 `POST`（写死 `protocol: "http"`、`path_mode: "segments"`，主线路优先级 10、可选备用 20，带 `If-Match`），它**不拆成两次请求、失败也不回退成空服务重试**，这样失败只发生在事务外，保稿由前端保留表单值完成；若内核过旧不认识 `path_mode` 或批量 `upstreams` 字段返回 400，面板按错误提示升级后台且保证未产生空服务。相对地，进阶「只创建本地入口」走旧的空服务 `POST`（省略 `path_mode` 即 legacy）+ 线路子资源接口，用于需要逐条精细字段的场景。

### 服务迁移（导出、预览、应用）

- **文件 v2：** 迁移文件是独立线格式（`format: "linkgate-transfer"`、`version: 2`、`mode: "template" | "personal"`、`services[]` 的 `id`/`name`/`port`/`path_mode`/`http`/`policy`/`routes[]`/`requirements[]`），不是 `Config` 的序列化。模板模式不含名称、端口、目标地址、密钥、自定义请求头与证书；本人模式可按需保留名称、端口与目标主机地址（不含路径）。旧版本或不认识的字段一律 400。
- **导出（`POST /transfer/export`）：** 必须带 `If-Match`；按 `{mode, services[]|all:true, keep:{names,ports,origins}}` 从已接受配置生成 `{file}`，不写配置。手工排序时保留服务顺序。
- **预览（`POST /transfer/preview`）：** 必须带 `If-Match`；纯内存计算，不写盘、不打开监听、不拨号、不发探针。对每个服务返回 `action`（`add`/`skip`）、问题项 `issues[]`、警告 `warnings[]` 与 `routes[]`；阻断项包括目标 URL 或路径缺失（`url_required`、`strip_prefix_required`、`probe_path_required`）、名称/端口冲突、无启用线路、目标与本机已暂停线路冲突、本机转发环，以及带自定义请求头、TLS 信任或跳过校验、Host 覆盖、自定义通道、探针方法/期望状态码不一致等复杂配置。模板绝不提供文件目标地址；本人文件需显式 `allow_origins: true` 才使用文件中的主机地址，原线路带非根路径时仍须补录完整 URL。所有服务就绪时签发 HMAC 预览凭据 `preview_token`。
- **应用（`POST /transfer/apply`）：** 必须带同一 `If-Match` 与 `preview_token`，并重送与预览完全一致的文件和选择；版本过期、凭据不符、预览后就绪状态或暂停状态变化分别返回 412/409，不自动重试、不改磁盘。应用时在写锁内重新校验，准备新监听并一次发布新增服务，成功返回新增服务名与新 `revision`；任何失败不留下新监听或部分配置。只新增服务，不覆盖已有服务，不能当作完整备份。面板会把无法自动迁移的复杂项标为阻断，用户可跳过该服务（不影响其他服务）或在本机手动重建。

## 10. 关键不变量

1. 不修改请求体、Authorization、模型字段、任何业务头。
2. 不在连接建立后（`GotConn` 已触发）重发。
3. 不因上游 5xx 切换线路（配置 `failure_statuses` 只影响健康与故障计数，也不触发换路）。
4. 面板与托盘都不统计 Token；只统计请求数、失败数、取消数、换线路次数、延迟与传输结果分类。
5. 内核不读系统代理设置（`Proxy: nil`），避免绕进 Clash 造成二次故障。
6. 不支持 HTTP trailers：请求与响应的 trailer 会被丢弃。LLM API 不依赖 trailer；
   如果将来要代理依赖 trailer 的协议，需要显式实现，不能假定透明。
7. 不把「无上游响应记录」写成「未送达」：`result_unknown` 与 `response_interrupted` 明确提示结果未知/处理结果需确认、不要直接重发；`client_canceled` 不归咎线路。
8. 运行状态与配置写入分层：临时暂停不写盘，配置禁用不能被运行时开关绕过；旧版本草稿或过期的 `If-Match` 不能静默覆盖新配置，纯预览不得触碰磁盘、监听端口或上游。

## 11. 按 User-Agent 优先选路（UA pinning）

服务级 `ua_rules` 是有序数组，每项包含 `match`、本组线路名 `line` 和可选 `comment`。默认按入站原始 User-Agent 做不区分大小写的子串匹配；`exact:` 为不区分大小写的全文匹配，`prefix:` 为不区分大小写的前缀匹配，`regex:` 使用 Go 正则语法（需忽略大小写时显式加 `(?i)`）。前缀标识本身不区分大小写，匹配内容不自动去除首尾空格。match 及前缀后的内容不能为空或含控制字符；无效正则、重复 match、引用非本组线路均拒绝。字面匹配按模式和忽略大小写后的内容去重；正则按模式和原表达式去重。

```yaml
groups:
  - name: service
    listen: 127.0.0.1:18765
    ua_rules:
      - match: Chrome/
        line: cf
        comment: 浏览器优先走 CF
    upstreams:
      - name: direct
        url: http://upstream.invalid
        priority: 10
      - name: cf
        url: https://relay.invalid
        priority: 20
```

**Pin ≠ 锁死。** 数组中第一条命中的规则决定目标，命中后不继续寻找其他规则。候选仍经过原有 enabled、运行时停用、请求体 `max_body_bytes` 与代际资格过滤；目标若在候选中，移到最前，其余保持原有“可用线路按优先级 → 不健康线路按优先级”的顺序。当前代中，不健康但启用的目标也先尝试，零字节建连失败才 fallback；被停用或排除的目标不会复活，直接按其余候选选路。`retry.mode` / `max_attempts` 仍生效。拿到连接后失败、上游 5xx 或流中断均不因 pinning 重发。

**冻结。** 编译后的规则属于 `groupRuntime` 的配置代际；请求入站时冻结 UA 命中的目标和 `freezeLines` / `lineSnapshot` 资格。缓冲期间发生一次或多次配置提交，旧请求仍使用旧规则与入站资格，不读新代规则，也不能复活入站时已停用/不健康的目标。当前代选路仍按原模式读取实时健康与运行时开关。

规则随组 CRUD 管理，不新增独立路由：`POST /__linkgate/v1/groups` 可连同 `upstreams` 一次创建；`PUT /__linkgate/v1/groups` 按不可变 name 更新 `ua_rules`，整个数组替换，省略不变，`[]` 清空，`null` 拒绝。例如：

```json
{"name":"service","ua_rules":[{"match":"Chrome/","line":"cf","comment":"浏览器优先走 CF"}]}
```

JSON 沿用 `buildSchema` / `decodeObjectStrict` 的严格嵌套键校验，未知、大小写/Unicode 折叠变体和重复键均报 400。更新经 `ConfigManager.Mutate` 全量校验、预检、原子发布并保留 `.bak`；被规则引用的线路不能直接删除，需先清除对应规则。`GET /__linkgate/v1/status` 与 `/stats` 每个服务都有 `ua_rules`（无规则时为 `[]`），`/config` 的结构化 groups 也包含规则；`active` 仍是无 UA 的默认优先线路，不代表每个客户端。UA 命中不记原始 UA 或匹配值到事件/日志，非法 match 错误不回显表达式；`ua_lines` 继续按既有 UA 分类与线路聚合，不新增 `pinned` 统计标记。此阶段不新增 UI 表单字段。

## 12. 离线测试入口

本地离线即可跑的验证入口（不需要外网、真实机器配置或浏览器；Node 脚本请在仓库根目录下运行，macOS 上若从临时目录调用 flow 脚本请用真实路径或先 `cd` 过去）：

- Go 全量测试：`make test`（即 `go test ./... -race -count=1`），覆盖配置、`path_mode` 路径模式与防自指、版本守卫、临时暂停、outcome 等后端用例。
- 桑基行为回归（Node 内置模块 + DOM shim 执行真实内嵌 `<script>`）：`node scripts/flow-regression.mjs`——覆盖概览「全局流向」大图、「各服务」小图与详情页「调用方 → 线路」桑基及表格视图、图例、锁定/双击/光点、UA 图钉与 `outcomes` 结果分类。
- 布局与二级设置回归：`node internal/ui/layout_settings_test.mjs`——复用 `flow-regression.mjs` 导出的 `bootPanel` 等测具（默认读 `internal/ui/assets/index.html`，可用环境变量 `LINKGATE_INDEX_FILE` 指定待测 HTML），验证默认列表/可选卡片概览、同一分栏详情及跨视图桑基跳转联动、二级设置分区导航/分区草稿/版本守卫与保存、手动测试启用/停用说明与面板后台连接文案、轮询下焦点保持。脚本只读不写文件、不发网络请求。
- 服务迁移回归（迁移测试入口）：`node internal/ui/transfer_ui_test.cjs`——离线验证按服务导出（模板/本人模式与保留项开关）、迁移预览与补录、二次确认与版本守卫（412/409 不自动重试、保选择）、阻断项跳过与导出下载保护。同样只使用 Node 内置模块与 DOM 测具执行内嵌脚本，不启动后端、不开浏览器。
- 首用与安全交互回归：`node internal/ui/panel_frontend_test.cjs`——覆盖主备一次创建、「只创建本地入口」、示例路径手动切换对照（不自动改写）、端口与防自指限制及既有安全契约。配套 `scripts/panel-safety-smoke.py` 需显式传 `--binary <新编译内核路径>` 才会在本机临时目录与回环端口运行，不属于纯 Node 无后端组。
- 概览往返与连接/渲染分离守卫：`node internal/ui/overview_connectivity_test.mjs`——复用同一 `bootPanel` 测具（支持 `LINKGATE_INDEX_FILE`），验证 DOM `insertBefore` 非子节点参照抛 `NotFoundError`、零服务空态经真实弹窗新建主备后详情↔概览反复往返、0 线路本地入口与卡片缺统计容错、Safari 无 `Array.prototype.at` 兼容、真实断网/401/HTTP 503 不隐藏且 2 秒重试恢复、渲染异常与真断线并发时正确区分、异常原文与后端 `error` 正文不进提示或控制台、重载成功与后续操作提示所有权、YAML 脏草稿保留及自动恢复。纯离线 Node。
- 语言与主题守卫：`node internal/ui/i18n_test.mjs`——验证顶栏语言下拉（跟随浏览器/简体中文/English，默认跟随浏览器并随 `languagechange` 切换，只在显式选择中文/English 时写 `linkgate.lang`）与主题按钮及设置下拉同步、`linkgate.theme` 等本地偏好、10 种强调色、用户数据（服务名/URL/备注/请求头/YAML）不被翻译、弹窗与表单/设置/YAML 草稿及 `If-Match` 基线跨语言保持、重新加载 config.yaml 确认区分文案、中英文下渲染/HTTP 通知脱敏与提示所有权、无逐轮询节点重写。纯离线 Node。
- 全局设置字段守卫：`node internal/ui/global_fields_test.mjs`——离线 DOM/fetch 测具验证新增全局可编辑字段的分区/类型、只读字段禁用且不进入 PUT、`health.probe.suppress_on_recent_success` 三态与 `null` 还原继承、仅提交本区变化可写字段、`spill_threshold <= max_request_bytes` 等本地校验、`http.disable_compression` 显式 false、共享 `ui.sort_mode` 选择与个人浏览器排序隔离、旧后台缺字段与缺初读版本 428、`health.timeout` 兼容只读提示及中英文文案。纯离线 Node。
- 服务表单字段契约：`node internal/ui/group_editor_test.mjs`——验证 `path_mode` 下拉与完整 11 个 `timeout_overrides` 字段（含三态与继承）、只发送变更字段与草稿打开时 `If-Match`、基线对象合并保留兄弟覆盖、输入校验内联错误，以及存量未校验 HTTPS 线路在 `path_mode`/segments 前缀身份变化时单次 TLS 风险重确认（legacy 仅改前缀或无此类线路不弹，失败后授权失效）。纯离线 Node。
- 设置保存守卫：`node internal/ui/settings_guard_test.mjs`——验证 `PUT /settings` 在途时侧栏/概览/移动导航/服务切换/取消/Esc/分区切换无法离开或弹放弃框且不重复提交，完成、失败（500）或 412 冲突后解除忙状态并保留草稿，缓存残留 inert/disabled 重进设置时清零。纯离线 Node。
- 线路表单字段契约：`node internal/ui/upstream_editor_test.mjs`——验证完整 probe 控件与基线对象合并、`keep_client_host`、`tls_server_name`、只读 `tls_ca_file`（脚本改值也不写入）、`failure_statuses` 三态、自定义 kind、显式 false/0 与省略继承、仅变更字段与初读 `If-Match`、非 GET/HEAD 探针方法确认、URL/Host/`keep_client_host`/`tls_server_name`/重新启用触发 TLS 风险重确认、组合确认链、412/428 保稿与敏感字段不外泄、中英文新词条。纯离线 Node。
- macOS DMG Finder 布局记录测试：`python3 -I deploy/macos/test-dmg-layout.py`——纯 Python 标准库 `unittest`（隔离模式 `-I`），校验 `deploy/macos/dmg/layout.json` 几何约束（左 `Linkgate.app`、右 `Applications`、不裁切不重叠）、`.DS_Store` 单叶 B-tree 与别名记录确定性与回读、错误位置拒绝；CoreFoundation 别名转书签原生校验仅在 macOS 运行，其他平台自动跳过。不挂载 DMG、不开 Finder、不访问网络。
