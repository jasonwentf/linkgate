# macOS 后台服务

从「应用程序」打开 Linkgate.app。全新安装可以自动注册当前用户的 LaunchAgent；如果升级后保留了配置但缺了注册项，用菜单栏的「恢复后台服务」。轮询和「重试连接」不会代替这一步。

如果你运行过 `-uninstall`，重新打开 App、Homebrew 升级、点击「恢复后台服务」都不会撤销卸载。要重新安装，请在自己的 macOS 登录会话中打开终端，运行：

```sh
/Applications/Linkgate.app/Contents/MacOS/linkgate -install
```

如果 App 装在个人的「应用程序」目录，改用 `~/Applications/Linkgate.app/Contents/MacOS/linkgate`；使用自定义配置时，加上 `-config '/配置文件的完整路径'`。已有配置会保留。重装仍会核验同名服务的程序与配置；只有安装成功才把卸载标记改回 `installed`。不要手工删除标记或同名 plist。

## 恢复菜单与结果

「恢复后台服务」默认隐藏，仅在管理接口断连、配置可读取且未禁用管理接口、plist 缺失、安装标记允许恢复并且运行 job 没有归属冲突时显示。同名 job 的程序路径、参数及配置都必须属于本安装；无法核验 launchd 时不提供恢复。点击时会再次核验，安装器也会在安装锁内重读标记与归属，不会因菜单先前可见而绕过卸载保护。

恢复过程与成功、失败结果显示在独立的只读状态行；连接轮询不会覆盖它，下次恢复操作才替换结果。自动恢复错误绑定到配置、安装标记、plist 及实时 job 归属的快照；外部重装、修复或移走外来 job 后，旧错误及重试等待失效，但不会清除已卸载标记，也不会自动重建缺失注册。仅 PID 变化不会重置重试预算。

## launchd 域边界

Linkgate 的 App 服务固定注册到 `gui/<当前 UID>`。`launchctl list` 使用调用进程所在的 bootstrap 域，因此每次查询前都要求实际 UID 与有效 UID 相同且非 root、`launchctl manageruid` 等于自身 UID、`launchctl managername` 为 `Aqua`。查询失败、输出不合法或域不匹配都会明确报错并拒绝操作；不能当作服务缺失或所有权冲突。

- `user/<uid>` 与 `gui/<uid>` 的服务集合不共用；在 user 域看到缺失，不代表 gui 域也缺失。
- `launchctl asuser` 选择 bootstrap 上下文，不会切换进程 UID，也不会替调用者修正 `HOME`。不要用它替代身份核验。
- SSH 会话不保证处于图形登录域，即使目标用户已经登录桌面。SSH、root 或跨用户环境里被拒绝时，应回到目标用户的 macOS 图形会话操作，不要手动删除 plist 或卸载标记。
