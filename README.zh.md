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
- **macOS（Apple Silicon 与 Intel）：** [打开 Releases](https://github.com/jasonwentf/linkgate/releases)，下载 `Linkgate-x.y.z.dmg`，把窗口左侧的 `Linkgate.app` 拖到右侧「应用程序」（Applications）图标里（拖拽只是复制，不会启动 App）。
- **Linux（deb / rpm / ipk）：** [打开 Releases](https://github.com/jasonwentf/linkgate/releases)，下载 `linkgate_x.y.z_amd64.deb` 或 `linkgate_x.y.z_amd64.rpm`（ARM 机器选 `arm64`）。安装命令见下文「Linux 系统包」。
- **Homebrew（macOS cask）：** 已上线，可执行 `brew install --cask jasonwentf/tap/linkgate` 安装（来自[项目 tap](https://github.com/jasonwentf/homebrew-tap)）。若 Homebrew 提示信任，见下文「Homebrew（macOS cask）」一节。

Windows 安装器和 macOS DMG 由接力工作流在发布页创建后稍晚补传；如果刚发布时还没刷出来，过几分钟刷新页面即可。Linkgate 仍处于 1.0 之前的活跃开发阶段，本文对应 0.4.x 系列。

**三步接通第一笔请求：**

1. **安装并打开面板。** Windows 运行向导安装，保持「登录后自动启动托盘和内核」和完成页「立即启动 Linkgate 并打开面板」勾选；macOS 拖入应用程序后从 Finder 双击打开 Linkgate，后台连接核实通过后会用默认浏览器打开面板；若后台已登记但未加载，会先询问一次，确认并严格核验既有登记后才启动并打开。若浏览器没弹出，在菜单栏 Linkgate 图标菜单点 **打开面板** 或 **重试连接**，或在浏览器输入 `http://127.0.0.1:8766/__linkgate/ui`。
2. **填主备地址，一次创建服务。** 点左栏或概览页的 **添加服务**（零服务空态主按钮为 **填写原服务地址**）。弹窗标题为「接入服务」，粘贴 **原服务地址**、按需填 **备用地址（可选）**；**服务名** 是主机名给出的可改建议（不是工具识别，创建后不可改）；**本地监听端口** 建议值只排除已有 Linkgate 服务与管理端口，不保证其他程序未占用，可改或点 **换建议端口**。在「示例请求路径（可切换对照）」点 `/v1/messages` 或 `/messages` 按钮（或手输）对照「按示例将发往」——**示例路径和主备内容都由你确认，面板不会自动改选或去重**。点 **创建并生成本机地址** 一次提交；需要逐条细设则展开 **更多设置** 点 **只创建本地入口**（只建本地端口，稍后手动加线路）。
3. **复制本机地址填回工具验证。** 创建后进入服务详情，点提示条上的 **复制客户端地址**（复制失败会给出完整地址手抄），替换工具原 Base URL（密钥留在工具内），发一条低成本测试请求。看提示条从「还没收到请求。把这个地址填回工具，再发一次测试请求。」变为「此入口已收到 N 次请求」，或按 `⌘J` / `Ctrl+J` 看抽屉事件；探针或手动「测试」变绿只代表线路可达，请求计数只证明有流量到达本入口，不识别是哪个工具发的。失败时弹窗不关闭、草稿保留。详见「首次接入：核对路径与结果」。

Linkgate **只在建立上游连接之前**换线；一旦连接建立，后续响应慢、返回 HTTP 错误或流传输中断，都不会把同一笔请求换到另一条线路重发。

## 各平台安装说明

### Windows 说明

- 按安装向导页面提示操作（点 **下一步**，最后点 **安装**）。「登录后自动启动托盘和内核」默认勾选。常规安装的程序文件在默认路径 `%LOCALAPPDATA%\Linkgate`；配置、令牌和日志在用户 `.linkgate` 目录（`C:\Users\<你的用户名>\.linkgate`）。托盘菜单为中文。
- 安装器未做代码签名，SmartScreen **可能**弹出「Windows 已保护你的电脑」（不保证必弹）。只有确认文件下载自官方 Releases 页面时，才点击 **更多信息** → **仍要运行**。公司或组织托管的电脑若因策略拦截未签名软件，请联系管理员处理，不要绕过组织策略。
- 开机自启通过 Windows「启动」文件夹里的快捷方式（`Linkgate Tray.lnk`）打开托盘，不再注册计划任务。管理端口空闲时，托盘无控制台窗口启动内核；手动停掉内核后托盘不会自行拉起，可在托盘菜单点 **重试连接**。托盘日志在 `%LOCALAPPDATA%\Linkgate\logs\tray.log`。

### macOS 说明

- 从「应用程序」（或 `~/Applications`）打开 Linkgate，不要直接运行挂载的 DMG 里的 App。应用为临时签名（ad-hoc）、未经 Apple 公证。首次启动若被 macOS 拦截，先确认下载自官方 Releases 页面，再到 **系统设置 → 隐私与安全性** 点 **仍要打开**。替换为新版本后可能需要再次放行。
- DMG 使用原版 Y 标志应用图标和更新后的拖入安装画面（标题、主备线路示意与拖入 Applications 指引）；窗口左边是 `Linkgate.app`、右边是「应用程序」图标，把图标从左往右拖只是把 App 复制进应用程序目录，不会自动启动。装好后在 `/Applications` 或 `~/Applications` 的 Finder 里双击打开（或已运行时在 Finder 再次打开/重新打开），托盘会先核实后台与管理连接（最长约 10 秒，重复触发会合并），再用 `/usr/bin/open` 交给默认浏览器打开面板（普通浏览器页面，不套 Chromium app 窗口，地址不带令牌参数）。原有 **打开面板**、**重试连接** 等托盘入口保留，macOS 托盘另增语言子菜单。
- 自动打开浏览器只针对可核实的 Finder 主动打开/重开（排除登录项、登录服务项、窗口状态恢复与 `open -g` 等非 Finder 后台事件），不保证每种登录项或启动方式都会打开浏览器：登录自启或后台启动不会主动弹面板。核实不到可信后台连接、后台正在更新/恢复或系统打不开默认浏览器时，只弹一次说明弹窗；可按提示到菜单栏 Linkgate 图标查看原因、点 **重试连接** 或等更新结束后再双击。
- 若后台已登记但未加载，仅在可信 Finder 主动打开/重开且后台断连时询问一次（「启动 Linkgate 后台并打开面板？」，默认取消）；确认后在安装锁内严格核验同一份既有登记：安装标记未卸载、既有 plist 结构与归属、程序/配置/标记/plist 与确认前快照一致、管理接口未禁用、未在更新、job 未加载且未被禁用、无运行中进程或管理/服务端口冲突，确认期间变化即中止。只用既有 plist 的 `launchctl bootstrap`，不 bootout、不重装、不启用、不改写也不重试；登记缺失仍用菜单栏 **恢复后台服务**，明确卸载、管理接口停用或冲突时拒绝且不停止任何程序。
- macOS 托盘菜单含「语言 / Language」子菜单：跟随系统（默认，按系统首选语言）、简体中文、English；只切换托盘菜单、提示与原生对话框文案，保存在本机 macOS 偏好（`dev.linkgate.tray.preferences`，键 `TrayLanguage`），不写 `config.yaml`，也不改变浏览器面板语言；Windows 托盘仍为中文。
- 从「应用程序」全新安装时，应用会注册当前用户的 LaunchAgent（`dev.linkgate.kernel`，在 macOS 登录/后台项目设置里显示为后台项）并启动内核。DMG 只为内核注册后台 LaunchAgent，不另外给菜单栏图标注册登录项。命令行脚本 `scripts/install-macos.sh` 会分别注册内核和托盘的 LaunchAgent，同一套安装不要混用脚本托盘启动与 App 自管启动。详见 [macOS 后台服务](docs/macos-background-service.md)。
- 在当前会话内，已停止的内核不会自动重新启动，轮询、「重试连接」和 **恢复后台服务** 不会自动启动已登记但未加载的后台（保留登录登记时，下次登录仍由 launchd 按登记启动），托盘也不会自动接管手工启动的内核。改管理端口后，先核对旧面板地址，或用 `-admin 127.0.0.1:<旧端口>`（IPv6 用 `[::1]`）启动托盘；不会自动扫描端口或保存凭据。**恢复后台服务** 只重建本安装缺失的 LaunchAgent 注册；管理端口被占用或无法确认空闲时不会自动启动。自动恢复连续失败 3 次后停止，需手动检查配置或重装；明确执行过 `-uninstall` 的服务不会恢复。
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
2. **两种入口：主备一次建好，或只建本地端口。** 默认点左栏或概览页的 **添加服务**（零服务空态点 **填写原服务地址**）打开标题为「接入服务」的主备弹窗，一次提交服务与线路（写 `path_mode: "segments"`），**不必先建空服务**。需要逐条配 `kind`、`max_body_bytes` 等字段时，点弹窗「更多设置」里或空态里的 **只创建本地入口**：它先只建本地端口（默认 `legacy` 路径规则），稍后再进服务页点 **+ 添加线路**。弹窗有改动时关闭或切到「只创建本地入口」会先确认丢弃；有未保存 YAML 草稿或设置草稿时先要求处理。
3. **路径对照与拼接规则。** 弹窗同时列出「工具原来填的地址」「创建后填回工具的地址」与「按示例将发往」（填备用后另列「按示例备用线路将发往」），都在本地计算，不发网络请求。
   - **示例路径对照：** 「示例请求路径（可切换对照）」初始为 `/v1/messages`，可点旁边的 `/v1/messages` 或 `/messages` 按钮手动切换，也可直接输入。主/备地址和示例路径都不会由面板替你自动选择或自动改写；示例路径须是明确的编码路径（不支持 `#` 片段、`.`/`..` 段、反斜杠或未编码空格），否则预览行直接提示原因。查询串按客户端实际请求透传。
   - 主/备地址限 `http://`/`https://`，不能含用户名密码、查询串 `?` 或片段 `#`，也不能指向该服务自己的本地监听地址（防自指）。若地址末尾已是 `/v1` 而所选示例也以 `/v1` 开头且未填前缀，面板用一句提示路径可能重复（会点名主线或备用线路），不自动删改；要不要在 **更多设置 → 去掉路径前缀** 填 `/v1` 由你核对后决定。
   - 快速弹窗固定用 `segments`（`strip_prefix` 只按完整段裁剪、保留 `%2F` 等编码，不做路径清洗也不去重 `/v1`）；「只创建本地入口」走默认 `legacy`（对已解码路径做普通前缀匹配，`%2F` 变 `/`，`/v1` 也会裁到 `/v10/models`）。编辑已有服务保留其原 `path_mode`。完整字段、校验与探针路径规则见 [docs/architecture.md](docs/architecture.md) 的配置一节。
4. **复制后验证与失败处理。** 成功后进入服务详情分栏，提示条点 **复制客户端地址**（成功后按钮短暂变为「已复制客户端地址」约 1.8 秒；服务头复制图标与概览的 **复制本地地址** 成功在底部浮层显示「已复制本地地址」2 秒后消失，不占用连接/保存提示；复制失败用顶部错误提示给出完整地址供手抄；**知道了** 可收起）替换工具 Base URL，发一笔低成本请求。提示条在服务请求数为 0 时显示「还没收到请求。把这个地址填回工具，再发一次测试请求。」，大于 0 时显示「此入口已收到 N 次请求」（本次运行到达本入口的流量，不代表识别了哪个工具）；也可在抽屉（`⌘J` / `Ctrl+J`）核对事件。
   - 失败时弹窗不关闭、输入保留：本地校验在对应字段下给短提示；端口绑定或名称冲突（409）可改名或点 **换建议端口**（建议端口只排除 Linkgate 已有服务与管理端口，不保证其他程序未占用）；412/428 弹冲突框（「查看差异」只显示服务/线路名称概要或顺序，不回读磁盘明文配置，可选「保留草稿」，不自动重发）。探测 `401`/`404` 说明已连到 HTTP 服务，查认证与路径即可。

在配置中启用的线路即使被标记不健康，仍保留按优先级兜底尝试的资格。

概览与详情布局：左栏入口和面包屑均写 **概览**（窄窗只保留顶部单行服务导航）。概览默认 **服务列表**（点行展开线路摘要、点「详情」进服务），可用概览顶部 **列表 / 卡片** 开关或 设置 → 布局与外观 → **概览风格** 切到摘要卡片；两种风格下方共用同一流向桑基区（**全局流向**：调用方→服务→线路，与 **各服务**：每服务小图 二选一，默认全局流向，零服务时不显示）。进入服务后采用同一详情区与「← 返回概览」：线路卡片、UA 规则、「调用方 → 线路」详情桑基（可切表格）与下方本服务事件。宽窗服务列表留在左栏；收起左栏后详情内才出现服务切换列表；窄窗只用顶部服务导航。

概览排序（**配置顺序** / **最近调用** / **请求量**）只存在本浏览器并只重排当前视图。点 **调整共享顺序** 并在弹窗确认 **开始调整**（按钮在调整中显示 **退出调整**），切到配置顺序并在当前窗口预览；随后拖动左栏服务或用概览上下移只生成本窗口暂存顺序（顶部提示条显示「有未保存的服务顺序调整（仅本窗口预览）」，附 **共享排序方式** 下拉（手动顺序 / 最近调用 / 添加顺序）与 **保存服务顺序**、**放弃调整**）。点 **保存服务顺序** 并再次确认后才以调整开始时的版本写入所选共享排序方式和/或服务顺序（412/428 弹冲突框）；**放弃调整** 或 **退出调整** 丢弃暂存顺序与排序方式改动。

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
- 线路卡片的 **临时暂停** / **恢复使用** 只改运行时状态，不写 `config.yaml`。保存配置或重载后，只要服务与线路同名、目标身份指纹不变且新旧配置均为启用，临时暂停会继承保留；改名、换目标/身份指纹变化（含 `path_mode` 切入或切出 `segments`）、配置改为禁用或内核重启后不保留。线路卡片 **测试**（`POST /probe`）只在启用身份下计入健康检查、可能影响后续选路（按钮说明「启用线路：测试结果计入健康检查，可能影响后续选路」）；临时暂停或配置禁用的停用线路测试仅供诊断、不更新线路健康，结果附「停用期间仅供诊断」。编辑表单里的 **启用线路** 开关才写入 `config.yaml`；配置中已禁用的线路点按钮会打开启用设置让你保存（直接运行时恢复返回 `409`，不会生效）。设置 → **配置与迁移** → **重新加载 config.yaml**（顶栏不再放置该入口）点击后先弹确认框（标题「重新加载 config.yaml？」、确认按钮同名，正文写明「用当前 config.yaml 更新运行中的服务。」），确认才把磁盘 `config.yaml` 应用到运行中的后台（单次 `POST .../reload`）：确认框与按钮提示注明它不是导入迁移文件、不是刷新面板数据，改配置文本用 **编辑 YAML**，按服务导入用「配置与迁移」。有未保存 YAML 草稿时草稿文本保留并提示基于旧版本需核对差异；成功提示「已重新加载 config.yaml」并保留草稿提示。

### 表单、YAML 编辑器、抽屉、设置与 TLS

- 服务、线路与 UA 规则都在表单里增删改，可用上下移动或拖拽调整顺序（服务顺序调整需点 **保存服务顺序** 才写入磁盘）。整份 YAML 编辑器由顶栏的 **编辑 YAML** 按钮打开（不在设置页底部）。有未保存的 YAML 草稿时会阻止结构化编辑和排序，需先保存或放弃草稿。
- 结构化表单已补齐字段：服务表单提供 **路径模式** 下拉（默认（原有前缀）/ 原有前缀（legacy）/ 分段裁剪（segments））和完整 `timeout_overrides`（9 个超时/重连/Keep-Alive/慢告警项、每主机最大空闲连接数、**禁用响应压缩** 三态），改一项时复制基线对象并保留其它覆盖；只发送改动字段；修改路径模式或 segments 下的前缀且影响已有未校验 HTTPS 线路时，保存前重新弹证书风险确认。线路表单新增 **保留客户端 Host**（`keep_client_host`，优先于 Host 覆盖）、**证书服务器名**（`tls_server_name`，清空恢复默认）、只读 **私有 CA 文件**（`tls_ca_file`，仅本地 YAML 可设）、探针类型/超时/路径/方法/期望状态码/繁忙跳过（合并基线 `probe` 对象，保留其它键）；线路级探针方法填非 GET/HEAD 时保存前确认（说明可能副作用，保存不立即探测）。跳过证书验证的授权绑定目标身份（URL、Host/keep_client_host、tls_server_name、启用状态），目标改变或重新启用需再次确认；健康路径仍是旧回退，YAML 中 `probe.path` 优先。
- 每次保存先校验全部字段并试绑定新增监听端口，通过后才写 `.bak` 备份、以 `0600` 权限原子替换 `config.yaml` 并切换运行态；失败则原配置和在途请求不动。表单保存会重新序列化 YAML，原文件注释留在 `.bak` 备份中。
- 零服务首屏的三个入口用途不同：**填写原服务地址**（主按钮）打开主备快速接入弹窗一次创建主备线路；**只创建本地入口** 先建本地监听端口、不带线路，稍后在该服务页手动添加；**从迁移文件导入** 只导入先前导出的迁移 JSON，先预览补录再按服务新增，不覆盖本机同名服务。首屏上方的两句引导文案在中文和英文界面都会说明这一区别。它们都与 设置 → 配置与迁移 → **重新加载 config.yaml**（重载磁盘 `config.yaml` 到运行后台）不同。
- 底部抽屉（`⌘J` / `Ctrl+J` 或 **展开全局面板**）有「全局事件」与「运行状况」两个标签，分别使用独立的内存环形缓冲（生命周期默认 `2000` 条，请求日志上限 `500` 条），密集请求报错不会把关键换线事件冲掉。支持按服务或事件类型筛选，回看时可关掉「跟随最新」。
- 「设置」分 6 个二级分区（左侧导航，窄窗横向）：**布局与外观**、**连接与换线**、**健康检查**、**日志与资源**、**配置与迁移**、**关于更新**。左侧导航、分区标题与底部操作固定，仅右侧字段区滚动（打开或切区回到顶部）。长期静态说明收起为字段旁 ⓘ 按钮（悬停/聚焦/点击固定，Esc、点空白或滚动收起），只保留安全警告、旧字段说明与手动测试提示内联。「布局与外观」即时生效、底部只有 **返回**：主题（**跟随系统** / **浅色** / **深色**）、界面语言（**跟随浏览器** / **简体中文** / **English**）、概览风格（**服务列表（默认）** / **摘要卡片**）、强调色 10 色（**蓝** 默认、**靛蓝**、**紫**、**梅紫**、**玫瑰**、**珊瑚**、**琥珀**、**橄榄**、**绿**、**青蓝**，只改按钮/链接/选中态等强调，不改状态红绿橙）都只存本浏览器 `localStorage`，本区没有保存按钮。其他分区修改先存草稿、切区不丢（导航项亮脏点），点 **保存本区设置** 只提交本区改动字段，并带上草稿开始时的版本；缺少初读版本时面板拒绝发送，412/428 时全部草稿保留并弹冲突框，不自动重试。**还原本区** 清本区草稿，**取消并返回**（或 Esc）在确认后放弃全部未保存草稿。其他偏好（查看排序、抽屉、流向图视图等）也只存 `localStorage`。非即时生效字段标注「下一轮检查」或「需重启」（即时生效字段不挂「立即」标签，已保存待重启项标「待重启」），`data_dir`、`admin.listen`/`admin.token_file`、日志文件/格式/滚动参数标需重启。设置页还新增可编辑热字段：`buffer.max_request_bytes`、`buffer.spill_threshold`、`buffer.global_max_concurrent`、`buffer.read_idle_timeout`、`http.max_idle_conns_per_host`、`http.disable_compression`；新字段以及用 `null` 清空 `health.probe.suppress_on_recent_success`（还原继承）时要求带初读版本（缺失 428），修改最大请求体或落盘阈值会成对提交并校验阈值不得大于上限；`health.probe.suppress_on_recent_success` 可随时选回 **跟随全局设置**。只读字段 `version`（配置结构版本）、`admin.disabled`（管理接口停用，仅本地 YAML/启动配置可设）、`buffer.temp_dir`（临时落盘目录，仅本地 YAML）禁用显示且不被 `PUT /settings` 接受。「配置与迁移」集中需重启启动项、整份 YAML、**重新加载 config.yaml** 与按服务迁移入口。状态栏连接文字「面板已连接后台」/「面板连不上后台」只表示面板与后台的连接，不代表上游线路可用；「处理中 n/上限」为正在缓冲或转发的请求（不含排队请求），抽屉「运行状况」标签页对应「处理中的请求」。
- 顶栏右侧改为「语言与主题」控件组：语言下拉（**跟随浏览器** / **简体中文** / **English**，旁边是月亮/太阳主题按钮）与 设置 → 布局与外观 的「界面语言」「主题」下拉同步。语言默认 **跟随浏览器**：按浏览器语言决定（`zh` 开头用中文、否则用英文）并随 `languagechange` 更新；选简体中文/English 时写入 `linkgate.lang`（`zh`/`en`），选跟随浏览器时移除该键。主题快捷按钮在当前浅色/深色之间切换并写入 `linkgate.theme`（原「跟随系统」档位只在下拉中恢复）。两者都只改本浏览器显示，不写 `config.yaml`、不提交后台设置；切换语言不翻译用户填写的服务名、URL、备注、UA 规则备注、请求头值或 YAML 原文，也不清空未保存的表单、设置或 YAML 草稿。macOS 托盘菜单另有独立的原生语言子菜单（跟随系统/简体中文/English，仅本机托盘），不影响浏览器面板，Windows 托盘不变。
- 连接状态与错误分三类显示，不把本地渲染问题误报成断网。早先零服务空态新建服务后切概览会因视图恢复顺序抛 DOM 异常并被误报「无法连接内核」，这一假断连已修复。现在真实网络断线显示状态栏「面板连不上后台」和「无法连接内核：…（每 2 秒重试）」，每 2 秒自动重试，恢复后自动清掉断线提示；401 显示「令牌无效」及从地址栏直连当前管理端口的指引；其他 HTTP 状态错误显示「内核错误」与「内核返回 HTTP <状态码>（每 2 秒重试）」，状态轮询不回显后端任意 error 正文。页面自身渲染异常则提示固定文案「面板界面渲染异常（后台已连接，每 2 秒自动重试恢复）」，不改断连状态，也不在提示或控制台回显异常原文（避免泄露地址或配置），下一轮渲染成功自动清除。断线恢复与渲染恢复只清各自的提示，不会抹掉同期的「已重新加载 config.yaml」等操作结果通知。
- 服务迁移入口在 设置 → **配置与迁移** 的 **导出服务配置** / **导入服务配置**、服务详情的 **导出此服务**，以及空态页的 **从迁移文件导入**。**模板模式** 不带名称、端口、目标地址、密钥、自定义请求头与证书；**本人迁移模式** 可按需保留名称、端口与目标主机（不含路径）。导入只新增服务，不覆盖已有服务，也不等于整份备份。预览会要求补录目标 URL 与线路路径等文件缺少的内容；仅本人迁移文件经你明确勾选 **使用文件中的目标地址** 才采用文件主机地址，原线路带非根路径时仍须补录含路径的完整 URL，模板文件不提供该选项。同名或端口冲突、缺少路径、目标已暂停、转发环，以及自定义请求头、TLS、探针方法或探针状态码不一致等无法安全迁移的项可以跳过（不影响其他服务），复杂项请在本机手动重建。下载前面板会提示不能自动导入的项（含自定义探测策略，不会擅自带入）；全部阻断时不下载，部分阻断需重选或显式确认继续。确认预览前不会写入，应用只新增服务；导出只把文件交给浏览器，面板不能声称下载已完成。
- HTTPS 默认严格校验证书；私有 CA 用 `tls_ca_file` 配置（线路表单只读显示当前路径，仅本地 YAML 可设，没有 PEM/文件上传），按 IP 或别名连接时用 `tls_server_name` 指定预期名称（表单可改，清空恢复默认）。单线路跳过证书验证是显式开关并有二次确认提示，因为它关闭了服务器身份校验，仅限临时排障；该授权按目标身份绑定，改 URL、Host/`keep_client_host`、`tls_server_name` 或重新启用已停用线路需再次确认。整份 YAML 预览不会读取本地 CA 文件、不改写磁盘，也不返回凭据或原始配置；新增或变更的未校验 HTTPS 线路（含服务 `path_mode`/segments 前缀变化影响的线路）在预览/保存时重新评估并要求确认。

## 版本与来源、更新、重装与卸载

### 查看版本与安装来源

- **面板：** 底部状态栏显示当前内核版本（未连上显示 `—`）。底部抽屉的「运行状况」标签显示内核版本、启动时间、运行时长、当前配置文件路径、待重启项与处理中的请求；「设置」里的「关于更新」显示当前版本、`install_method` 与检查结果。
- **托盘：** 菜单首行 `Linkgate · x.y.z` 在连上时显示**内核**版本（未连上显示托盘自身版本），悬停提示显示线路与配置摘要。因此能直接看出新换的 App 是否还连着旧内核。
- **安装渠道与命令行：** 内核根据可执行文件位置和包标记识别 `install_method`（`inno`、`dmg`、`brew`、`deb`、`rpm`、`tarball`、`portable` 或 `unknown`）。macOS/命令行可运行 `linkgate -version` 或 `linkgate-tray -version`；Windows 托盘版本号在 PE 版本资源中，不靠 CLI `-version` 参数输出。

### 更新与卸载

Linkgate 不会在后台静默下载或自动安装更新，只有你手动点击托盘或面板「设置 → 关于更新」里的 **检查更新** 时才会访问 GitHub Releases。更新方式取决于安装渠道：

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

面板默认在 `http://127.0.0.1:8766/__linkgate/ui` 打开；首次运行会在 `~/.linkgate/admin.token`（或 `<data_dir>/admin.token`）生成 `0600` 权限的令牌。测试用 `make test`（`go test ./... -race -count=1`）。面板有纯离线 Node 测试入口（无需浏览器、后端服务或网络）：`node scripts/flow-regression.mjs`（全局/各服务/详情桑基与交互）、`node internal/ui/layout_settings_test.mjs`（概览列表/卡片、详情分栏与二级设置草稿）、`node internal/ui/panel_frontend_test.cjs`（首用、路径对照与配置安全）、`node internal/ui/transfer_ui_test.cjs`（服务迁移导出/导入预览与版本守卫）、`node internal/ui/overview_connectivity_test.mjs`（概览空态往返、真实断线与页面渲染异常区分、提示所有权与草稿恢复）、`node internal/ui/i18n_test.mjs`（语言下拉/主题切换、10 色强调、用户数据不翻译、草稿/版本守卫与重新加载确认文案）、`node internal/ui/global_fields_test.mjs`（新增全局设置字段、只读禁用、nullableBool 三态与共享排序）、`node internal/ui/group_editor_test.mjs`（服务表单 path_mode/完整 timeout_overrides 与 TLS 重确认）、`node internal/ui/settings_guard_test.mjs`（设置保存守卫与失败复位）、`node internal/ui/upstream_editor_test.mjs`（线路表单探针/keep_client_host/tls_server_name/只读 tls_ca_file/三态与风险确认）。macOS DMG 的 Finder 布局记录另有纯 Python 标准库离线测试 `python3 -I deploy/macos/test-dmg-layout.py`（不挂载镜像；CoreFoundation alias 校验仅在 macOS 执行）。`make dist` 交叉编译各平台内核及 macOS/Windows 托盘到 `bin/dist/`。

内核 `linkgate` 为纯 Go 无 `cgo`（支持 macOS arm64/amd64、Linux amd64/arm64、Windows amd64）。可选托盘 `linkgate-tray` 在 macOS 菜单栏和 Windows 系统托盘展示各服务当前线路，提供打开面板、重载配置、打开配置文件等入口；退出托盘不会停止内核。

## 管理 API 参考

默认只监听 `127.0.0.1:8766`。除 `/health` 外所有 `/__linkgate/v1/*` 接口都要求 `X-Linkgate-Token`（或回环面板 Cookie）。非 GET 请求若带 `Origin` 头，`Origin` 必须匹配请求 `Host`。

### 配置版本保护：强 ETag 与 `If-Match`

`GET /__linkgate/v1/config` 在响应头返回 `ETag`（当前强版本标签，形如 `"<实例标识>-<代际号>"`，也是 JSON 里的 `revision`）。`GET /__linkgate/v1/settings` 也返回 `ETag`（等于 `revision`）与 `Cache-Control: no-store`，JSON 含 `revision`、`settings`、`active_settings`、`fields` 与 `pending_restart`；`fields` 对只读项（`version`、`admin.disabled`、`buffer.temp_dir`）带 `read_only: true`，`PUT /settings` 拒绝这些路径。成功的 `PUT /settings` 在响应里返回新的 `revision` 作为本次提交回执。配置写接口据此核对 `If-Match`，防止过期编辑器或脚本覆盖新配置：

- **必须带 `If-Match`：** `PUT` 或 `POST /__linkgate/v1/config`、`POST /__linkgate/v1/config/preview`、`PUT /__linkgate/v1/ui/order`。
  - 缺失 `If-Match` 返回 **HTTP 428 Precondition Required**。
  - 版本不一致、通配符 `*`、弱标签（`W/...`）、多个标签或格式非法均返回 **HTTP 412 Precondition Failed**。
  - 调用 `PUT /config` 和 `POST /config/preview` 时，正文可直接是 YAML 原文（`Content-Type: application/yaml` 或 `text/plain`），或单键 JSON `{"yaml":"..."}`（`Content-Type: application/json`）。
- **可选携带 `If-Match` 的增量接口：** `POST`/`PUT`/`DELETE /groups`、`POST`/`PUT`/`DELETE /groups/<name>/upstreams`、`PUT /groups/<name>/upstreams/order`、`PUT /settings`、`POST /toggle`。传了 `If-Match` 但过期或非法时返回 **412**；不传则按当前代际执行以兼容旧客户端（`PUT /settings` 中新增可写字段 `buffer.max_request_bytes`、`buffer.spill_threshold`、`buffer.global_max_concurrent`、`buffer.read_idle_timeout`、`http.max_idle_conns_per_host`、`http.disable_compression`，以及用 `null` 清空 `health.probe.suppress_on_recent_success` 的请求必须带 `If-Match`，缺失返回 428；其余旧字段仍可省略）。面板提交的是表单或草稿开始时捕获的基线版本，不会临时改用更新一轮轮询到的版本。
- **收到 412 的处理：** 脚本或外部客户端不要原样重发旧正文，应重新 `GET /config` 核对差异后用新 `ETag` 提交。官方面板按场景保护用户输入且绝不自动换基线重放：**整份 YAML** 预览或保存遇 412/428 时关闭弹窗但保留本地草稿文本，冲突框只有「查看差异」（仅对比本地初读基线与草稿并隐藏请求头值/凭据/查询串，不回读磁盘 YAML）和「保留草稿」，需用户在「编辑 YAML」里点「重新读取」（有丢弃确认）或人工合并；**排序**（服务顺序与线路上下移）遇 412/428 时冲突框提供「查看差异」（只显示服务名/线路名与顺序的状态概要）与「放弃本次旧顺序并读取最新」，后者丢弃旧顺序并拉最新状态让你重排，绝不把旧顺序套新版本号重发；**UA 规则**（请求字段 `ua_rules`）无版本号拒存，遇 412/428 在 UA 弹窗内联显示后端错误并保留行编辑，不弹冲突框也不自动重试；**设置分区** 只提交本区改动字段并带草稿开始时的版本，缺初读版本时拒绝发送并弹 428 冲突框，版本过期时全部草稿保留、弹 412 冲突框且不自动重试。
- `POST /reload` 从磁盘读取并应用配置，不写盘、不生成 `.bak`，也不检查 `If-Match`。

### 接口一览

| 方法 | 路径 | 功能说明 |
| :--- | :--- | :--- |
| `GET` | `/__linkgate/ui` | Web 管理面板（`/` 也可打开） |
| `GET` | `/__linkgate/v1/health` | 存活检查（免令牌） |
| `GET` | `/__linkgate/v1/status` | 内核版本、配置路径、服务/线路实时状态、待重启项 |
| `GET` | `/__linkgate/v1/stats` | 统计计数、调用方矩阵、事件环用量与存储摘要 |
| `GET` | `/__linkgate/v1/events` | 增量事件流（查询参数 `group`/`stream`/`kind`/`after`/`limit`） |
| `GET`/`PUT` | `/__linkgate/v1/settings` | 读取设置、`active_settings`、字段（含 `read_only`）、`pending_restart` 与 `revision`（响应带 `ETag`）/ 补丁更新全局设置；嵌套对象递归合并、仅提交变更；`health.probe.suppress_on_recent_success` 允许 `null` 清空覆盖（继承全局），其他 null 拒绝；新增可写字段与 null 还原需 `If-Match`，旧字段可选；响应返回新的 `revision` |
| `PUT` | `/__linkgate/v1/ui/order` | 保存 `sort_mode`（`manual`/`recent`/`added`；`""` 重置 `added`）和/或 `service_order`（必须带 `If-Match`）；面板在「调整共享顺序」提示条提供共享排序方式下拉与确认保存 |
| `GET`/`PUT`（也支持 `POST`） | `/__linkgate/v1/config` | 读取 YAML、服务列表与 `ETag` / 写入整份 YAML（写入必须带 `If-Match`） |
| `POST` | `/__linkgate/v1/config/preview` | 纯内存预演差异（`revision`、`affected_services`、`new_tls_skip_verify`、`pending_restart`），不写盘、不访问文件系统/网络、不返回凭据、文件内容或原始配置（必须带 `If-Match`）；已有未校验 HTTPS 线路的目标身份变化（URL、Host/keep-client-Host、TLS server name、重新启用）及服务 path-mode/segments 前缀变化会在确认前重新评估 |
| `POST` | `/__linkgate/v1/reload` | 从磁盘重读并应用配置，不生成 `.bak`（约等于 `SIGHUP`） |
| `POST`/`PUT`/`DELETE` | `/__linkgate/v1/groups` | 新建服务（可带 `upstreams`，返回 201）、更新服务字段、删除服务（`{"name":"..."}`）；名称放 JSON 正文；`PUT` 省略的顶层字段保留；可传 `path_mode`（`"legacy"`、`""` 或 `"segments"`；`null`/非法值返回 400，`PUT` 省略保留原值，`""` 回 legacy）；`timeout_overrides` 写入时整对象替换（11 个 HTTP 字段；0/0s 与省略的 `disable_compression` 继承，显式 `false` 覆盖；从基线对象复制后只改目标项以保留兄弟键）；`ua_rules` 整表替换（`[]` 清空，`null` 400）；`add_headers` 仅在编辑时替换；`upstreams` 仅 POST 可带，PUT 拒绝修改 |
| `POST`/`PUT`/`DELETE` | `/__linkgate/v1/groups/<name>/upstreams` | 在服务 `<name>` 下新建（返回 201）、更新或删除线路（线路名放 JSON 正文；`DELETE` 只接受 `name`）；更新时省略的顶层字段保留；`keep_client_host` 优先于 `host`；`tls_server_name` 空串清除；`tls_ca_file` 仅本地 YAML 可设（表单只读显示）；`probe` 整对象替换，编辑单项时须合并基线 probe 保留兄弟键；`failure_statuses` 省略保留、`null` 继承、`[]` 显式关闭、列表替换；`priority: 0` 与 `enabled: false` 均为显式值；`headers` 仅在编辑时替换；错误不回显自定义请求头值 |
| `PUT` | `/__linkgate/v1/groups/<name>/upstreams/order` | 按 `{"order":["a","b",...]}` 重排线路（优先级重写为 10、20、30…；`If-Match` 可选） |
| `POST` | `/__linkgate/v1/probe` | 立即探测单条线路（查询参数 `group`、`upstream`） |
| `GET` | `/__linkgate/v1/probes` | 查询单条线路探针历史（查询参数 `group`、`upstream`） |
| `POST` | `/__linkgate/v1/toggle` | 运行时临时暂停/恢复（查询参数 `group`、`upstream`、`enabled`：`enabled=false` 暂停，省略则恢复）；不写配置；配置已禁用时返回 409 |
| `POST` | `/__linkgate/v1/update/check` | 向 GitHub Releases 检查新版 |
| `GET` | `/__linkgate/v1/update/status` | 查询更新检查状态与 `install_method` |
| `POST`/`DELETE` | `/__linkgate/v1/update/download` | 下载或取消发布包资产下载（强制回环来源与回环 `Host`，且必须带 `X-Linkgate-Token` 请求头） |
| `POST` | `/__linkgate/v1/transfer/export` | 按所选服务导出模板或本人迁移文件（必须带 `If-Match`）；不写配置 |
| `POST` | `/__linkgate/v1/transfer/preview` | 纯内存预览迁移文件与选择（必须带 `If-Match`）；返回问题项、目标地址与就绪时的预览凭据；不打开监听 |
| `POST` | `/__linkgate/v1/transfer/apply` | 用同一份预览内容和凭据、同一 `If-Match` 应用；只新增服务，不覆盖已有服务 |

## 未来路线图

- **通用 TCP 转发（SSH、数据库端口）：** 配置预留了 `protocol: tcp`，`tcp_connect` 也只做 TCP 握手探测，两者目前都**不提供 TCP 端口转发**。
- **鸿蒙（HarmonyOS）支持：** 仍在验证阶段，不作为已承诺的发布目标。

## 许可证

本项目基于 [MIT License](LICENSE) 开源。
