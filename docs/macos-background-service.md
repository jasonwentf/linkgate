# macOS 后台服务

从「应用程序」打开 Linkgate.app。全新安装可以自动注册当前用户的 LaunchAgent；如果升级后保留了配置但缺了注册项，用菜单栏的「恢复后台服务」。轮询和「重试连接」不会代替这一步。

如果你运行过 `-uninstall`，重新打开 App、Homebrew 升级、点击「恢复后台服务」都不会撤销卸载。要重新安装，请在自己的 macOS 登录会话中打开终端，运行：

```sh
/Applications/Linkgate.app/Contents/MacOS/linkgate -install
```

如果 App 装在个人的「应用程序」目录，改用 `~/Applications/Linkgate.app/Contents/MacOS/linkgate`；使用自定义配置时，加上 `-config '/配置文件的完整路径'`。已有配置会保留。重装仍会核验同名服务的程序与配置；只有安装成功才把卸载标记改回 `installed`。不要手工删除标记或同名 plist。
