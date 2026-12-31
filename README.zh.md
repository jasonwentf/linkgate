# Linkgate

[![English](https://img.shields.io/badge/Docs-English-blue.svg)](README.md)
![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)
![Go](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)
![macOS](https://img.shields.io/badge/macOS-000000?logo=apple&logoColor=white)
![Windows](https://custom-icon-badges.demolab.com/badge/Windows-0078D6?logo=windows11&logoColor=white)
![Linux](https://img.shields.io/badge/Linux-FCC624?logo=linux&logoColor=black)

Linkgate 是一个运行在本地的透明 HTTP 反向代理。把工具地址改成一个固定的本机地址，首选线路连不上时由 Linkgate 尝试备用线路。下载现成安装包即可使用，**不需要安装 Go**。

## 下载与三步上手

请只从官方 [GitHub Releases](https://github.com/jasonwentf/linkgate/releases) 页面下载。发布说明顶部会给出两个最常用下载入口，也可在下方资产列表里挑选：

- **Windows 10/11（x64）：** [打开 Releases](https://github.com/jasonwentf/linkgate/releases)，下载 `Linkgate-Setup-x.y.z-win64.exe`（向导安装器）。`linkgate_x.y.z_windows_amd64.zip` 只是不注册启动项的便携压缩包。
- **macOS（Apple Silicon 与 Intel）：** [打开 Releases](https://github.com/jasonwentf/linkgate/releases)，下载 `Linkgate-x.y.z.dmg`，把里面的 `Linkgate.app` 拖进「应用程序」（Applications）。
- **Linux（deb / rpm / ipk）：** [打开 Releases](https://github.com/jasonwentf/linkgate/releases)，下载 `linkgate_x.y.z_amd64.deb` 或 `linkgate_x.y.z_amd64.rpm`（ARM 机器选 `arm64`）。安装命令见下文「Linux 系统包」。
- **Homebrew（macOS cask）：** 已上线，可执行 `brew install --cask jasonwentf/tap/linkgate` 安装（来自[项目 tap](https://github.com/jasonwentf/homebrew-tap)）。若 Homebrew 提示信任，见下文「Homebrew（macOS cask）」一节。

Windows 安装器和 macOS DMG 由接力工作流在发布页创建后稍晚补传；如果刚发布时还没刷出来，过几分钟刷新页面即可。Linkgate 仍处于 1.0 之前的活跃开发阶段，本文对应 0.4.x 系列。

**三步接通第一笔请求：**

1. **安装并打开面板。** Windows 运行向导安装，保持「登录后自动启动托盘和内核」和完成页「立即启动 Linkgate 并打开面板」勾选；macOS 从「应用程序」打开 Linkgate。若浏览器没自动弹出，在托盘图标菜单点 **打开面板**，或在浏览器输入 `http://127.0.0.1:8766/__linkgate/ui`。
2. **填主备地址，一次创建服务。** 点左栏的 **添加服务**（空仪表盘上也行）。弹窗里粘贴 **原服务地址**，按需填 **备用地址（可选）**（主线路连接未建立失败时尝试）。**服务名** 只是按地址主机名给出的可改建议（创建后不可改，不自动识别客户端工具）。**本地监听端口** 的建议值只排除已有 Linkgate 服务与管理端口，**不保证其他程序未占用**；可手改或点 **换建议端口**，仅监听本机 `127.0.0.1`。核对预览里的「现在改填本机地址」「实际请求将发往」（示例路径默认 `/v1/messages` 可改；若提示路径可能重复 `/v1`，不会自动去重，需要时展开 **更多设置** 填「去掉路径前缀」再核对）。点 **创建服务** 一次性原子提交服务与线路，不先建空服务。想逐条精细配置可展开 **更多设置** 点 **只创建本地入口**（先建本地端口、走 `legacy` 路径规则，稍后进服务页逐条添加线路）。
3. **复制本机地址填回工具，发一笔请求验证。** 创建成功后进入服务页，在「本机地址已生成」提示条点 **复制客户端地址**（剪贴板失败时会直接显示完整地址供手动复制；点「知道了」收起提示条），把工具原来的服务 Base URL 换成它，API Key 等认证留在工具自身设置里，然后发一条低成本测试消息。提示条里的请求反馈会从「还没收到工具请求」变成「此入口收到请求：本次运行已收到 N 次请求」，也可按 `⌘J` / `Ctrl+J` 拉开底部抽屉看新请求事件。注意：线路检查或手动「测试」通过只代表线路可达，不等于工具已接入；收到请求数只说明本机入口有流量，不能据此判断是哪一个具体工具。若提交失败，弹窗不会关闭、草稿原样保留。详细核对与排查见下文「首次接入：核对路径与结果」。

Linkgate **只在建立上游连接之前**换线；一旦连接建立，后续响应慢、返回 HTTP 错误或流传输中断，都不会把同一笔请求换到另一条线路重发。

## 各平台安装说明

### Windows 说明

- 按安装向导页面提示操作（点 **下一步**，最后点 **安装**）。「登录后自动启动托盘和内核」默认勾选。程序文件在 `%LOCALAPPDATA%\Linkgate`；配置、令牌和日志在用户 `.linkgate` 目录（`C:\Users\<你的用户名>\.linkgate`）。托盘菜单为中文。
- 安装器未做代码签名，SmartScreen **可能**弹出「Windows 已保护你的电脑」（不保证必弹）。只有确认文件下载自官方 Releases 页面时，才点击 **更多信息** → **仍要运行**。公司或组织托管的电脑若因策略拦截未签名软件，请联系管理员处理，不要绕过组织策略。
- 开机自启通过 Windows「启动」文件夹里的快捷方式（`Linkgate Tray.lnk`）打开托盘，不再注册计划任务。管理端口空闲时，托盘无控制台窗口启动内核；手动停掉内核后托盘不会自行拉起，可在托盘菜单点 **重试连接**。托盘日志在 `%LOCALAPPDATA%\Linkgate\logs\tray.log`。

### macOS 说明

- 从「应用程序」（或 `~/Applications`）打开 Linkgate，不要直接运行挂载的 DMG 里的 App。应用为临时签名（ad-hoc）、未经 Apple 公证。首次启动若被 macOS 拦截，先确认下载自官方 Releases 页面，再到 **系统设置 → 隐私与安全性** 点 **仍要打开**。替换为新版本后可能需要再次放行。
- 从「应用程序」全新安装时，应用会注册当前用户的 LaunchAgent（`dev.linkgate.kernel`，在 macOS 登录/后台项目设置里显示为后台项）并启动内核。DMG 只为内核注册后台 LaunchAgent，不另外给菜单栏图标注册登录项。命令行脚本 `scripts/install-macos.sh` 会分别注册内核和托盘的 LaunchAgent，同一套安装不要混用脚本托盘启动与 App 自管启动。详见 [macOS 后台服务](docs/macos-background-service.md)。
- Releases 也提供 `.tar.gz` 压缩包与 `scripts/install-macos.sh`、`scripts/uninstall-macos.sh` 脚本供命令行安装。

### Homebrew（macOS cask）

Homebrew cask 已在项目 tap 上线，安装命令：

```bash
brew install --cask jasonwentf/tap/linkgate
```

如果 Homebrew 提示需要信任，运行 `brew trust --cask jasonwentf/tap/linkgate`（只信任这一项 cask）后重试。从「应用程序」打开 Linkgate。升级用 `brew upgrade --cask jasonwentf/tap/linkgate`，卸载用 `brew uninstall --cask jasonwentf/tap/linkgate`（保留 `~/.linkgate`，加 `--zap` 也一样）。

### Linux 系统包

Linux 系统包只含内核（管理面板由内核提供），用包管理器安装下载好的包：

```bash
# 把 x.y.z 换成 Releases 页面上的版本号；ARM 机器把 amd64 换成 arm64
VER="x.y.z"

# Debian / Ubuntu / Mint
curl -fLO "https://github.com/jasonwentf/linkgate/releases/download/v${VER}/linkgate_${VER}_amd64.deb"
sudo apt install "./linkgate_${VER}_amd64.deb"

# Fedora / RHEL 系
curl -fLO "https://github.com/jasonwentf/linkgate/releases/download/v${VER}/linkgate_${VER}_amd64.rpm"
sudo dnf install "./linkgate_${VER}_amd64.rpm"
```

首次安装生成 `/etc/linkgate/config.yaml`（权限 `0640`，属主 `root:linkgate`）并自动启用、启动 `linkgate.service`，用 `systemctl status linkgate` 查看状态。因为 systemd 单元把 `HOME` 设为 `/var/lib/linkgate`，默认管理令牌在 `/var/lib/linkgate/admin.token`（除非另行配置），运行状态也在 `/var/lib/linkgate` 下。在服务器本机浏览器打开 `http://127.0.0.1:8766/__linkgate/ui` 配置。也可从源码手工拷入 `/usr/bin/` 并安装 `deploy/linkgate.service`；单元启动前先校验配置，以 `ProtectSystem=strict` 运行，仅放行 `/etc/linkgate` 与 `/var/lib/linkgate` 写入。

### 校验下载来源与哈希

只建议使用项目构建工作流产出的官方 [Releases](https://github.com/jasonwentf/linkgate/releases) 资产。哈希校验值分两处发布：

- `checksums.txt`（GoReleaser 生成）覆盖主流程的压缩包与系统包（`.tar.gz`、`.zip`、`.deb`、`.rpm`、`.ipk`）。
- Windows 向导安装器和 macOS DMG 由后续接力工作流**单独上传**，各自带有独立的 SHA-256 侧车文件：`Linkgate-Setup-x.y.z-win64.exe.sha256` 和 `Linkgate-x.y.z.dmg.sha256`。请拿 EXE 或 DMG 去比对对应的 `.sha256` 文件，不要默认它们的哈希条目都在 `checksums.txt` 里。Windows 在配置了更新签名时还会附带 `update-manifest-windows-inno.json`。

## 首次接入：核对路径与结果

全新桌面安装启动后 `groups` 列表为空。**服务**（YAML 中的 `groups`）是一个本地监听地址加背后的转发目标；**线路**（`upstreams`）是通往该后端的网络路径，按 `priority` 从小到大优先选用。

![Linkgate 全局仪表盘](docs/images/dashboard.png)

*图为早期版本（v0.2.1）的仪表盘截图；面板地址未变，现版布局与空态界面已有更新。*

1. **打开面板。** 在浏览器地址栏直接输入 `http://127.0.0.1:8766/__linkgate/ui`，或在托盘菜单点 **打开面板**。在本机回环地址直接打开面板网址会自动写入浏览器会话 Cookie，通常不需要手贴令牌。若提示「令牌无效」，重新输入不带多余参数或锚点的 `http://127.0.0.1:8766/__linkgate/ui` 打开。
2. **选择主备快速创建或进阶入口。** 默认入口是左栏或空面板的 **添加服务** 主按钮，在一次 `POST /__linkgate/v1/groups` 中原子创建服务与主/备线路（`path_mode: "segments"`，带当前版本 `If-Match`），随即监听本机回环端口并做后台健康检查，但不向目标发送业务请求。**首次使用不必先建空服务**。若需逐条设精细字段，用弹窗内 **更多设置** 里的 **只创建本地入口**，或空页面的 **只创建本地入口** 次级按钮：只先建好本地端口（不带 `path_mode`，走默认 `legacy` 规则），再进服务页点 **+ 添加线路** 逐条添加。若快速弹窗已有未保存输入，关闭弹窗或点「只创建本地入口」都会弹放弃修改确认，切走后不保留原弹窗草稿。有未保存 YAML 草稿或全局设置未保存时也会先要求处理。
3. **核对地址与路径预览。**
   - 主备弹窗内实时显示「工具原来填的地址」「现在改填本机地址」「实际请求将发往」和填了备用地址时的「备用线路发往」。可改「工具发送的示例路径」（默认 `/v1/messages`），系统只在本地按 `segments` 规则模拟拼接，**不发任何请求**；查询参数只透传客户端实际请求带来的部分。地址须为合法百分号编码，主备地址均不能含用户名密码、查询串 `?` 或片段 `#`。
   - 上游地址末尾是 `/v1` 而示例路径也以 `/v1` 开头、且「去掉路径前缀」为空时，会出现路径可能重复的提醒（「路径可能重复」开头文案）；只提醒不拦截，不自动去重。确实需要裁掉客户端的 `/v1` 时，在 **更多设置 → 去掉路径前缀** 填 `/v1` 并重新看预览。`strip_prefix` 只裁完整段（`/v1` 不裁 `/v10` 或段内 `%2F`）。
   - **通用 legacy / segments 区别：** `path_mode` 省略、`""` 或 `legacy` 时沿用旧规则：对解码后的路径做纯文本前缀剥离（`/v1` 会把 `/v10/models` 剥成 `/0/models`），目标 URL 路径与剩余路径直接拼接，只透传客户端查询串，`%2F` 会被解码成 `/`。`segments`（快速弹窗所用）按字面 `/` 分段后比较解码值再剥完整段，保留 `%2F` 等编码与查询编码，不清洗 `..`、`//`，也不自动去重线路 URL 与客户端重叠的 `/v1`（基础路径与客户端路径仍会直接拼接）。segments 下主备 URL 还不允许 userinfo、查询串（含空 `?`）或锚点（含空 `#`），`strip_prefix` 须为 `/` 开头的规范百分号编码路径；在 legacy 与 segments 间切换会重置继承的计数、健康、暂停与探针历史（在途缓冲请求仍用入站代策略）。HTTP 探测路径拼在线路 URL 基础路径后，不套 `strip_prefix`（segments 下探针路径须为不含查询的合法编码路径并保留 `%2F`；legacy 会把 `%2F` 二次转义）。
   - 路径模式 `path_mode` 本身在 YAML 或服务接口（`POST`/`PUT /groups`）中设置（字符串 `"legacy"`、`""` 或 `"segments"`；`null` 或非法值 400，`PUT` 省略保留、`""` 回默认 legacy）；主备弹窗自动写 `segments`，「只创建本地入口」省略即 legacy，编辑已有服务保留原 `path_mode`。完整字段规则见 [docs/architecture.md](docs/architecture.md) 的配置一节。
4. **复制后验证与提交失败处理。** 创建成功后，服务页顶部出现「本机地址已生成：`http://127.0.0.1:<端口>`」提示条（仅本次页面会话内显示，刷新后隐藏，但服务头常驻的复制按钮仍在，悬停提示「复制本地地址」）。点提示条的 **复制客户端地址**（按钮短暂变为「已复制客户端地址」）复制后，把工具的 Base URL 改为该地址并发一笔低成本请求。提示条区分三种状态：
   - 线路检查：显示「线路检查：等待首次检查」或「线路检查已有结果（检查 ≠ 工具请求）」，只反映后台探针或手动 **测试** 的结果；
   - 请求接收：显示「还没收到工具请求：请在工具里发送一条测试消息」（此时 `service.total` 为 0）或「此入口收到请求：本次运行已收到 N 次请求」（`service.total` 大于 0，仅说明本入口在本次内核运行中收到了请求，不能识别具体工具）；
   - 点 **知道了** 手动收起提示条。底部抽屉（`⌘J` / `Ctrl+J`）里的请求事件与线路计数也可交叉核对。

   提交失败时**弹窗不关闭、所有输入原样保留**：本地校验（地址格式/凭据/查询/片段、服务名重复、端口须为 1–65535 整数且建议 ≥1024、未命中已知 Linkgate 服务或管理端口、`strip_prefix` 编码）未过会标红对应字段并聚焦首个错误（注意建议端口只排除已有 Linkgate 服务与管理端口，其他程序仍可能占用，实际绑定冲突由提交结果报出）；后台 409 端口或名称冲突附内联提示，端口冲突可点 **换建议端口**（只换端口、避开当前冲突值，其他草稿不动，但也不保证新建议端口无其他程序占用）。412/428 打开冲突框（一次创建服务属非 YAML 分支，「查看差异」只显示服务名与顺序等状态概要，不回读磁盘 YAML），可「保留草稿」。后台不支持批量建组所需字段（400）提示升级后台（**未创建空服务**，也不会拆成两次请求重试）。探测返回 `401` 或 `404` 说明网络已连到 HTTP 服务，不代表线路断了，检查认证与路径后再试。

在配置中启用的线路即使被标记不健康，仍保留按优先级兜底尝试的资格。

## 什么时候换线，什么时候绝不换线

Linkgate 原样转发请求体、`Authorization` 认证头和模型参数，不解析正文统计 Token。默认 `disable_compression: true` 关闭 Go 的自动 gzip 解压以保持透明，内核也不读取系统代理环境变量。

- **只在尚未拿到上游连接（`GotConn` 未触发）时才换线。** 请求体入站先完整缓冲（小于 `8 MiB` 放内存，超出写临时文件，默认单请求上限 `128 MiB`），以便下一条线路原样接收完整请求，总尝试次数受 `retry.max_attempts`（默认 `3`；`retry.mode: none` 关闭换线）限制。一旦连接建立，响应头慢、上游返回 HTTP 错误或流中断，都绝不换到另一条线路重发。
- **已连上后的慢响应、HTTP 错误与流截断。** 普通上游 `5xx` 原样返回给客户端并计为上游 HTTP 错误，不计入线路健康故障。`failure_statuses` 中的状态码（`kind: cf` 未显式设置时默认继承 `[524]`；设为 `[]` 关闭）在健康统计里计为线路故障，但同样不会重发已经建立连接的请求。在**尚未向客户端送出响应头**时发生建连或响应头超时失败，返回结构化 `502` JSON 错误（`error.type` 为 `linkgate_upstream_result_unknown`、`linkgate_upstream_unreachable` 或本地拒绝类型）。若**已经向客户端发出部分响应头**之后流空闲超时或上游异常断开，Linkgate 直接中止连接（触发 `http.ErrAbortHandler`），让客户端看到传输被截断，而**不会**在已输出内容后追加 `502`。客户端主动断开记为客户端取消，不算上游故障。
- **超时分层：内置缺省 600s，示例写 900s。** 建连默认 `2s`、TLS 握手 `5s`、上传空闲 `60s`（按写出进度计时）、连接池闲置重拨 `reconnect_after_idle` `60s`。当 `response_header_timeout`（响应头超时）或 `stream_idle_timeout`（流空闲超时）在 YAML 中省略或写 `0` 时，内核内置默认值是 **600 秒**；而 `-init` 生成的初始配置、`configs/linkgate.example.yaml` 和下方示例会显式写入 **900 秒**。以你自己的配置文件或面板「设置」里的值为准。`response_header_warn_after`（默认 `120s`）只记慢响应头预警日志，不会在等待途中换线。

## 通道、探针、规则与面板

### 通道类型 `kind` 不只是标签

`kind` 带有通道默认策略。Cloudflare Tunnel（`kind: cf`）在未配置线路级 `probe.timeout` 且未设置非历史默认的全局超时时，HTTP 探针默认超时为 **8 秒**（其余通道默认 **3 秒**），未显式写 `failure_statuses` 时默认把 `524` 计为线路故障。`max_body_bytes`（默认 `0` 不限制）会让超过该字节数的请求跳过此线路，适合让大请求绕开 Cloudflare Tunnel 约 100 秒的边缘超时限制。其余 `kind`（`ts`、`zt`、`frp`、`direct` 或自定义标签）不额外套用特殊转发超时。

### 探针、UA 规则与临时暂停

- 主动探针支持 `http`（默认路径 `/health`）与 `tcp_connect`（仅做 TCP 握手检测，**不是 TCP 转发**）。HTTP 探测路径拼在线路 URL 的基础路径后，**不套用服务的 `strip_prefix`**：legacy 下探测路径里的 `%2F` 会被二次转义成 `%252F`；`segments` 下探测路径须为不含查询串的合法百分号编码路径，其中的 `%2F` 等编码会原样到达上游。连续失败达到 `fail_threshold`（默认 `2`）后线路被标记降级并移出优先队列，但启用的不健康线路仍保留兜底资格。探针冷却与节流只控制探测频率，不给业务流量降速。
- 服务上的 `ua_rules` 按客户端 `User-Agent` 优先引导到指定线路。默认子串匹配，支持 `exact:`、`prefix:`、`regex:`（子串、`exact:`、`prefix:` 不区分大小写；`regex:` 使用 Go 正则，默认区分大小写，需要忽略时加 `(?i)`）。规则是「优先」而非锁死：目标线路启用且请求体符合大小限制时先试它，建连前失败仍退回其他线路。规则在请求入站时冻结快照，重载不影响在途请求。系统不保存原始 `User-Agent` 字符串，只记录归并后的类别（Claude Code、Codex、OpenCode、ZCode、curl、Python 等）。
- 线路卡片的 **临时暂停** / **恢复使用** 只改运行时状态，不写 `config.yaml`。保存配置或重载后，只要服务与线路同名、目标身份指纹不变且新旧配置均为启用，临时暂停会继承保留；改名、换目标/身份指纹变化（含 `path_mode` 切入或切出 `segments`）、配置改为禁用或内核重启后不保留。编辑表单里的 **启用线路** 开关才写入 `config.yaml`；配置中已禁用的线路点按钮会打开启用设置让你保存（直接运行时恢复返回 `409`，不会生效）。顶栏 **从磁盘应用配置** 是从 `config.yaml` 重新读取应用（等同 `POST .../reload`），不是刷新网页。

### 表单、YAML 编辑器、抽屉、设置与 TLS

- 服务、线路与 UA 规则都在表单里增删改，可用上下移动或拖拽调整顺序（服务顺序调整需点 **保存服务顺序** 才写入磁盘）。整份 YAML 编辑器由顶栏的 **编辑 YAML** 按钮打开（不在设置页底部）。有未保存的 YAML 草稿时会阻止结构化编辑和排序，需先保存或放弃草稿。
- 每次保存先校验全部字段并试绑定新增监听端口，通过后才写 `.bak` 备份、以 `0600` 权限原子替换 `config.yaml` 并切换运行态；失败则原配置和在途请求不动。表单保存会重新序列化 YAML，原文件注释留在 `.bak` 备份中。
- 底部抽屉（`⌘J` / `Ctrl+J` 或 **展开全局面板**）有「全局事件」与「运行状况」两个标签，分别使用独立的内存环形缓冲（生命周期默认 `2000` 条，请求日志上限 `500` 条），密集请求报错不会把关键换线事件冲掉。支持按服务或事件类型筛选，回看时可关掉「跟随最新」。
- 「设置」对全局参数分组，并逐项标注立即对新请求生效、下一探测周期生效或需重启生效。修改 `admin.listen`、日志文件/格式/轮转参数、`data_dir` 或 `admin.token_file` 需要重启内核，界面会标为待重启。主题（**跟随系统** / **浅色** / **暗色**，默认跟随系统 `prefers-color-scheme`）、排序、抽屉和分流图显示偏好只存在当前浏览器的 `localStorage` 里，不写入内核配置。
- HTTPS 默认严格校验证书；私有 CA 用 `tls_ca_file` 配置，按 IP 或别名连接时用 `tls_server_name` 指定预期名称。单线路跳过证书验证是显式开关并有二次确认提示，因为它关闭了服务器身份校验，仅限临时排障。

## 版本与来源、更新、重装与卸载

### 查看版本与安装来源

- **面板：** 底部状态栏显示当前内核版本（未连上显示 `—`）。底部抽屉的「运行状况」标签显示内核版本、启动时间、运行时长、当前配置文件路径、待重启项与在途请求；「设置」里的「软件更新」显示当前版本、`install_method` 与检查结果。
- **托盘：** 菜单首行 `Linkgate · x.y.z` 在连上时显示**内核**版本（未连上显示托盘自身版本），悬停提示显示线路与配置摘要。因此能直接看出新换的 App 是否还连着旧内核。
- **安装渠道与命令行：** 内核根据可执行文件位置和包标记识别 `install_method`（`inno`、`dmg`、`brew`、`deb`、`rpm`、`tarball`、`portable` 或 `unknown`）。macOS/命令行可运行 `linkgate -version` 或 `linkgate-tray -version`；Windows 托盘版本号在 PE 版本资源中，不靠 CLI `-version` 参数输出。

### 更新与卸载

Linkgate 不会在后台静默下载或自动安装更新，只有你手动点击托盘或面板「设置 → 软件更新」里的 **检查更新** 时才会访问 GitHub Releases。更新方式取决于安装渠道：

| 安装方式 | 更新方法 | 卸载方法 |
| :--- | :--- | :--- |
| Windows 向导安装（`inno`） | 用 **检查更新** 查新版。一键下载安装受 Windows 离线恢复验收门控，部分正式构建未放行会提示去 Releases 手动安装。下载新版 `Linkgate-Setup-x.y.z-win64.exe` 覆盖安装即可，`~/.linkgate` 中的配置和令牌保留。 | 在 Windows 系统设置的应用列表卸载，或用开始菜单快捷方式「卸载 Linkgate」。卸载器停止进程、移除启动文件夹快捷方式和归属匹配的旧启动项并删除程序文件，**保留** `~/.linkgate`（配置、令牌、日志）。 |
| Windows 便携 ZIP（`portable`） | 下载新 ZIP，先退出托盘，再手动替换解压出的二进制；便携包不注册自启。 | 退出托盘和内核后自行删除解压目录，`~/.linkgate` 保留。 |
| macOS DMG（`dmg`） | 下载新 DMG，把 `Linkgate.app` 拖入「应用程序」覆盖旧包，在菜单栏点 **退出托盘** 关闭旧图标，再从「应用程序」重新打开。连上健康内核不代表新版二进制已在跑，请核对菜单或面板里的版本号。若升级后配置与状态在但缺 LaunchAgent 注册项，点菜单栏 **恢复后台服务**。只重开应用不会补回缺失注册，且不会撤销明确执行过的 `-uninstall`。 | 在 `Linkgate.app` 还位于 `/Applications`（或 `~/Applications`）时，先在终端执行 `"/Applications/Linkgate.app/Contents/MacOS/linkgate" -uninstall` 移除本安装 LaunchAgent，再手动把 `Linkgate.app` 拖入废纸篓。`~/.linkgate` 保留。 |
| Homebrew cask（`brew`） | 运行 `brew upgrade --cask jasonwentf/tap/linkgate`。从「应用程序」打开；若缺 LaunchAgent 注册项，点菜单栏 **恢复后台服务**。 | `brew uninstall --cask jasonwentf/tap/linkgate` 保留 `~/.linkgate`（含 `--zap`）。 |
| macOS 脚本 / tar 包（`tarball`） | 符合条件的本机手工安装可用托盘更新事务（本地保存快照、安装、核验版本/配置/原令牌健康，失败时尝试从快照回滚；回滚是尝试恢复而非绝对保证）。也可下载新 `.tar.gz` 或重跑 `scripts/install-macos.sh`。不要对 Brew 或 DMG 安装套用本机手工更新。 | 脚本安装用 `./scripts/uninstall-macos.sh`。App 与脚本管理的同名服务互相拒绝越权停止或覆盖。 |
| Linux `.deb` / `.rpm`（`deb` / `rpm`） | `sudo apt install ./linkgate_<版本>_<架构>.deb` 或 `sudo dnf install ./linkgate_<版本>_<架构>.rpm`。包脚本只重启原本在运行的服务；已停止的服务保持停止，开机自启开关不变。 | `sudo apt remove linkgate` 或 `sudo dnf remove linkgate`。包脚本保留 `/etc/linkgate/config.yaml` 和 `/var/lib/linkgate`（状态与令牌）。 |

### 重装、旧版本升级兼容与启动项细节

- **macOS 明确卸载后的重新安装：** 执行 `-uninstall` 会记录卸载意图；之后重开 App、Brew 升级或点 **恢复后台服务** 都不会撤销它。确认要重新安装时，在 macOS 图形登录会话的终端里运行 `"/Applications/Linkgate.app/Contents/MacOS/linkgate" -install`（装在个人 `~/Applications` 时用 `~/Applications/Linkgate.app/Contents/MacOS/linkgate -install`；自定义配置加 `-config '/配置文件绝对路径'`）。已有配置保留，只有核验通过才把安装标记改回已安装状态。不要手工删标记文件或 plist。Linux 系统包从 **0.3.0 或更早版本**升级时，旧包卸载脚本会停止并禁用一次 Linkgate（RPM 系统上可能发生在新包启动步骤之后）；此类升级完成后如需运行，请手动执行一次 `sudo systemctl enable --now linkgate`。
- **Windows 旧任务与 `-install`：** 命令行安装仍可用 `linkgate.exe -install`；只有旧 `Linkgate` 计划任务的用户和配置与本机当前安装匹配时才会清理该旧任务。卸载器与脚本遇到归属或配置路径不匹配的进程、任务或 plist 会拒绝停止或删除。
- **Mac 菜单栏退出与登录项：** **退出托盘** 只关闭菜单栏图标，内核继续在 `dev.linkgate.kernel` 下转发；**退出并停止内核**（App 内置包提供）还会停掉当前内核、中断在途请求，但不注销 launchd 注册，下次登录仍会按注册启动。两者都不会注销 LaunchAgent（只有 `-uninstall` 才会）。DMG 注册的是内核的后台 LaunchAgent 而非图标登录项；如果你另外自建了「登录时打开 Linkgate.app」的登录项，请只保留一套自启机制，避免重复注册。

## 隐私与本地数据

- **不写盘或重启即清的内容：** 不解析模型正文统计 Token，不保存原始 `User-Agent` 字符串（只记归并后的类别）。请求事件环、生命周期事件环与统计计数只在内存中，内核重启即清零。
- **写盘的内容：** `config.yaml` 与 `.bak` 备份（`0600`）、管理令牌（默认 `~/.linkgate/admin.token` 或 `<data_dir>/admin.token`，权限 `0600`，首次运行创建；Linux 系统包默认在 `/var/lib/linkgate/admin.token`），以及配置了 `log.file` 时的轮转日志（示例配置为 `~/.linkgate/kernel.log`；未配置文件日志时写 stdout，可能被 launchd 或 systemd 收集）。请求体超过 `buffer.spill_threshold`（默认 `8 MiB`）时临时写入磁盘缓冲文件，请求结束即删除。
- **元数据范围：** 日志记录时间、服务与线路名、HTTP 状态或失败分类、耗时与固定错误摘要。请求路径与查询串仍会转发给目标后端，但不写入请求事件、`/status` 或 `/stats`；请求错误只记固定诊断类别，错误文本中的 URL 压缩为 `scheme://host`。线路 `url` 本身会保存在 `config.yaml` 中，请勿把密钥写进线路 URL。
- **本机暴露边界：** 管理接口默认只监听 `127.0.0.1:8766`，供本机使用。除 `/health` 外 `/__linkgate/v1/*` 都要求 `X-Linkgate-Token` 或回环面板 Cookie；非 GET 请求若带 `Origin` 头须与 `Host` 同源。能读取令牌文件的本机进程或用户同样能调用管理接口。把服务 `listen` 改成 `0.0.0.0` 会让局域网其他机器访问该代理端口，无共享需求请保持 `127.0.0.1`。
- **主动外联范围：** 转发与探针只访问你配置的上游 URL（及系统 DNS 解析、CA 证书校验）；只有你点击 **检查更新** 或调用更新检查接口时才请求 GitHub Releases。

## 配置示例

默认路径 `~/.linkgate/config.yaml`（可用 `-config` 或 `LINKGATE_CONFIG` 改；Linux 系统包由 systemd 指定 `/etc/linkgate/config.yaml`）。下方显式写的 `900s` 与 `-init` 和 `configs/linkgate.example.yaml` 一致；省略不写则走内置 `600s`。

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
    # path_mode: legacy  # 省略时默认 legacy（旧文本拼接）或 segments（分段模式）
    comment: 主力模型网关
    ua_rules:
      - match: claude-code
        line: tailscale
        comment: Claude Code 优先走 Tailscale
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

以上常用字段的注释见 `configs/linkgate.example.yaml`；`path_mode` 规则见上文「首次接入：核对路径与结果」。

## 从源码构建

源码编译需要 **Go 1.27.1+**；下载上面的安装包完全不需要 Go。

```bash
make build                 # 编译当前平台内核到 bin/linkgate
./bin/linkgate -init       # 生成初始配置 ~/.linkgate/config.yaml（已存在不覆盖）
./bin/linkgate -check      # 校验配置
./bin/linkgate -doctor     # 不启动监听，探测所有配置线路
./bin/linkgate             # 启动内核
```

面板默认在 `http://127.0.0.1:8766/__linkgate/ui` 打开；首次运行会在 `~/.linkgate/admin.token`（或 `<data_dir>/admin.token`）生成 `0600` 权限的令牌。测试用 `go test ./... -race`；`make dist` 交叉编译各平台内核及 macOS/Windows 托盘到 `bin/dist/`。

内核 `linkgate` 为纯 Go 无 `cgo`（支持 macOS arm64/amd64、Linux amd64/arm64、Windows amd64）。可选托盘 `linkgate-tray` 在 macOS 菜单栏和 Windows 系统托盘展示各服务当前线路，提供打开面板、重载配置、打开配置文件等入口；退出托盘不会停止内核。

## 管理 API 参考

默认只监听 `127.0.0.1:8766`。除 `/health` 外所有 `/__linkgate/v1/*` 接口都要求 `X-Linkgate-Token`（或回环面板 Cookie）。非 GET 请求若带 `Origin` 头，`Origin` 必须匹配请求 `Host`。

### 配置版本保护：强 ETag 与 `If-Match`

`GET /__linkgate/v1/config` 在响应头返回 `ETag`（当前强版本标签，形如 `"<实例标识>-<代际号>"`，也是 JSON 里的 `revision`）。配置写接口据此核对 `If-Match`，防止过期编辑器或脚本覆盖新配置：

- **必须带 `If-Match`：** `PUT` 或 `POST /__linkgate/v1/config`、`POST /__linkgate/v1/config/preview`、`PUT /__linkgate/v1/ui/order`。
  - 缺失 `If-Match` 返回 **HTTP 428 Precondition Required**。
  - 版本不一致、通配符 `*`、弱标签（`W/...`）、多个标签或格式非法均返回 **HTTP 412 Precondition Failed**。
  - 调用 `PUT /config` 和 `POST /config/preview` 时，正文可直接是 YAML 原文（`Content-Type: application/yaml` 或 `text/plain`），或单键 JSON `{"yaml":"..."}`（`Content-Type: application/json`）。
- **可选携带 `If-Match` 的增量接口：** `POST`/`PUT`/`DELETE /groups`、`POST`/`PUT`/`DELETE /groups/<name>/upstreams`、`PUT /groups/<name>/upstreams/order`、`PUT /settings`、`POST /toggle`。传了 `If-Match` 但过期或非法时返回 **412**；不传则按当前代际执行以兼容旧客户端。官方面板每次都带它最近读取的 `revision`。
- **收到 412 的处理：** 脚本或外部客户端不要原样重发旧正文，应重新 `GET /config` 核对差异后用新 `ETag` 提交。官方面板按场景保护用户输入且绝不自动换基线重放：**整份 YAML** 预览或保存遇 412/428 时关闭弹窗但保留本地草稿文本，冲突框只有「查看差异」（仅对比本地初读基线与草稿并隐藏请求头值/凭据/查询串，不回读磁盘 YAML）和「保留草稿」，需用户在「编辑 YAML」里点「重新读取」（有丢弃确认）或人工合并；**排序**（服务顺序与线路上下移）遇 412/428 时冲突框提供「查看差异」（只显示服务名/线路名与顺序的状态概要）与「放弃本次旧顺序并读取最新」，后者丢弃旧顺序并拉最新状态让你重排，绝不把旧顺序套新版本号重发；**UA 规则**（请求字段 `ua_rules`）无版本号拒存，遇 412/428 在 UA 弹窗内联显示后端错误并保留行编辑，不弹冲突框也不自动重试。
- `POST /reload` 从磁盘读取并应用配置，不写盘、不生成 `.bak`，也不检查 `If-Match`。

### 接口一览

| 方法 | 路径 | 功能说明 |
| :--- | :--- | :--- |
| `GET` | `/__linkgate/ui` | Web 管理面板（`/` 也可打开） |
| `GET` | `/__linkgate/v1/health` | 存活检查（免令牌） |
| `GET` | `/__linkgate/v1/status` | 内核版本、配置路径、服务/线路实时状态、待重启项 |
| `GET` | `/__linkgate/v1/stats` | 统计计数、调用方矩阵、事件环用量与存储摘要 |
| `GET` | `/__linkgate/v1/events` | 增量事件流（查询参数 `group`/`stream`/`kind`/`after`/`limit`） |
| `GET`/`PUT` | `/__linkgate/v1/settings` | 读取设置 / 补丁更新全局设置（`PUT` 的 `If-Match` 可选） |
| `PUT` | `/__linkgate/v1/ui/order` | 保存 `sort_mode`（`manual`/`recent`/`added`）和/或 `service_order`（必须带 `If-Match`） |
| `GET`/`PUT`（也支持 `POST`） | `/__linkgate/v1/config` | 读取 YAML、服务列表与 `ETag` / 写入整份 YAML（写入必须带 `If-Match`） |
| `POST` | `/__linkgate/v1/config/preview` | 纯内存预演差异（`affected_services`、`new_tls_skip_verify`、`pending_restart`），不写盘（必须带 `If-Match`） |
| `POST` | `/__linkgate/v1/reload` | 从磁盘重读并应用配置，不生成 `.bak`（约等于 `SIGHUP`） |
| `POST`/`PUT`/`DELETE` | `/__linkgate/v1/groups` | 新建服务（可带 `upstreams`，返回 201）、更新服务字段、删除服务（`{"name":"..."}`）；名称放 JSON 正文；可传 `path_mode`（`"legacy"`、`""` 或 `"segments"`；`null`/非法值返回 400，`PUT` 省略保留原值）；`PUT` 拒绝修改 `upstreams` |
| `POST`/`PUT`/`DELETE` | `/__linkgate/v1/groups/<name>/upstreams` | 在服务 `<name>` 下新建（返回 201）、更新或删除线路（线路名放 JSON 正文；`DELETE` 只接受 `name`） |
| `PUT` | `/__linkgate/v1/groups/<name>/upstreams/order` | 按 `{"order":["a","b",...]}` 重排线路（优先级重写为 10、20、30…；`If-Match` 可选） |
| `POST` | `/__linkgate/v1/probe` | 立即探测单条线路（查询参数 `group`、`upstream`） |
| `GET` | `/__linkgate/v1/probes` | 查询单条线路探针历史（查询参数 `group`、`upstream`） |
| `POST` | `/__linkgate/v1/toggle` | 运行时临时暂停/恢复（查询参数 `group`、`upstream`、`enabled`：`enabled=false` 暂停，省略则恢复）；不写配置；配置已禁用时返回 409 |
| `POST` | `/__linkgate/v1/update/check` | 向 GitHub Releases 检查新版 |
| `GET` | `/__linkgate/v1/update/status` | 查询更新检查状态与 `install_method` |
| `POST`/`DELETE` | `/__linkgate/v1/update/download` | 下载或取消发布包资产下载（强制回环来源与回环 `Host`，且必须带 `X-Linkgate-Token` 请求头） |

## 未来路线图

- **通用 TCP 转发（SSH、数据库端口）：** 配置预留了 `protocol: tcp`，`tcp_connect` 也只做 TCP 握手探测，两者目前都**不提供 TCP 端口转发**。
- **鸿蒙（HarmonyOS）支持：** 仍在验证阶段，不作为已承诺的发布目标。

## 许可证

本项目基于 [MIT License](LICENSE) 开源。
