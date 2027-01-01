//go:build darwin || windows

package main

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
)

func trayServiceStatus(value string) string {
	if trayEnglish.Load() {
		switch value {
		case "healthy":
			return "Healthy"
		case "unhealthy":
			return "Unavailable"
		case "unknown":
			return "Unknown"
		case "disabled":
			return "Disabled"
		}
	} else if label := statusText[value]; label != "" {
		return label
	}
	return value
}

const darwinColdPortHelpEN = "If you saved a new management port but haven’t restarted, check the port in the old panel URL, then open the menu bar app with -admin 127.0.0.1:<old-port> (use [::1] for IPv6). Linkgate won’t scan ports or save credentials."

func trayConnectionReason(err error) string {
	if !trayEnglish.Load() {
		return shortErr(err)
	}
	switch {
	case isUnauthorizedError(err):
		return "Management port or token does not match"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "The background service is not running"
	case errors.Is(err, context.DeadlineExceeded):
		return "The request timed out"
	}
	var urlErr net.Error
	if errors.As(err, &urlErr) && urlErr.Timeout() {
		return "The request timed out"
	}
	return trayReason(err)
}

func trayReason(err error) string {
	if err == nil {
		return ""
	}
	if trayEnglish.Load() {
		if request, ok := err.(*url.Error); ok {
			if reason := trayReason(request.Err); reason != request.Err.Error() {
				return (&url.Error{Op: request.Op, URL: request.URL, Err: errors.New(reason)}).Error()
			}
		}
		switch {
		case errors.Is(err, os.ErrNotExist) && !strings.Contains(err.Error(), ":"):
			return "File not found"
		case errors.Is(err, os.ErrPermission) && !strings.Contains(err.Error(), ":"):
			return "Permission denied"
		}
	}
	return trayDiagnostic(err.Error())
}

// Translate only exact Linkgate-owned messages or the leading fixed part of a
// message with a documented diagnostic suffix. Leave paths, commands, versions
// and unknown backend/user-provided details verbatim.
func trayDiagnostic(value string) string {
	if !trayEnglish.Load() {
		return value
	}
	if text, ok := trayFixedDiagnostics[value]; ok {
		return text
	}
	for _, pair := range trayDiagnosticPrefixes {
		if detail, ok := strings.CutPrefix(value, pair.zh); ok {
			return pair.en + trayDiagnostic(detail)
		}
	}
	if count, ok := strings.CutPrefix(value, "启动失败：自动恢复已停止（"); ok {
		if n, detail, ok := strings.Cut(count, " 次），请手动检查配置或重新安装: "); ok {
			return "Couldn’t start: Automatic recovery stopped after " + n + " attempts. Check the configuration or reinstall: " + trayDiagnostic(detail)
		}
	}
	return value
}

type trayDiagnosticPrefix struct{ zh, en string }

var trayDiagnosticPrefixes = []trayDiagnosticPrefix{
	{"恢复失败：配置不可用：", "Restore failed: Configuration unavailable: "},
	{"恢复失败：", "Restore failed: "},
	{"启动失败：无法定位配置: ", "Couldn’t start: Couldn’t locate the configuration: "},
	{"启动失败：无法读取配置，未修改服务: ", "Couldn’t start: Couldn’t read the configuration; service unchanged: "},
	{"启动失败：无法读取配置: ", "Couldn’t start: Couldn’t read the configuration: "},
	{"启动失败：无法锁定安装状态: ", "Couldn’t start: Couldn’t lock installation state: "},
	{"启动失败：无法核验安装状态: ", "Couldn’t start: Couldn’t verify installation state: "},
	{"启动失败：无法读取 LaunchAgent: ", "Couldn’t start: Couldn’t read the LaunchAgent: "},
	{"启动失败：无法核验 launchd，未修改服务: ", "Couldn’t start: Couldn’t verify launchd; service unchanged: "},
	{"启动失败：无法核验 LaunchAgent，未修改服务: ", "Couldn’t start: Couldn’t verify the LaunchAgent; service unchanged: "},
	{"显式安装后台服务失败: ", "Couldn’t install the background service: "},
	{"启动失败：首次安装失败，请手动检查后运行 -install: ", "Couldn’t start: First-time setup failed. Check manually, then run -install: "},
	{"启动失败：恢复已有 LaunchAgent 失败: ", "Couldn’t start: Couldn’t restore the existing LaunchAgent: "},
	{"启动失败：内核未就绪: ", "Couldn’t start: The background service isn’t ready: "},
	{"已卸载；如需重装，请在终端运行：", "Uninstalled. To reinstall, run in Terminal: "},
	{"无法确认 launchd 服务归属：", "Couldn’t verify ownership of the launchd service: "},
	{"无法打开 macOS 更新确认对话框: ", "Could not open the macOS update confirmation: "},
	{"无法启动独立更新执行器: ", "Could not start the update helper: "},
	{"无法查询当前用户的 LaunchAgent: ", "Could not query the current user’s LaunchAgent: "},
	{"GitHub 发布查询返回 HTTP ", "GitHub release check returned HTTP "},
	{"管理接口返回 HTTP ", "Management API returned HTTP "},
}

var trayFixedDiagnostics = map[string]string{
	"下次登录：登记未核实":                                   "Next sign-in: registration unverified",
	"下次登录：已卸载（保留配置）":                               "Next sign-in: uninstalled (configuration kept)",
	"下次登录：未找到登记":                                   "Next sign-in: registration not found",
	"下次登录：有登记文件（归属与启用状态未核实）":                       "Next sign-in: registration found (ownership and enablement unverified)",
	"管理令牌未就绪":                                      "Management token is not ready",
	"管理接口已禁用":                                      "The management interface is disabled",
	"管理接口已禁用，内核不会被重启":                              "The management interface is disabled; the background service won’t be restarted",
	"后台内核已变化，请先重试连接":                               "The background service changed. Retry the connection first.",
	"未核实管理连接目标":                                    "The management connection target could not be verified",
	"管理连接对端未核实，未发送令牌":                              "The management connection peer could not be verified; no token was sent",
	"管理接口必须使用回环地址":                                 "The management interface must use a loopback address",
	"管理端口不是本托盘对应的内核，未发送令牌":                         "The management port does not belong to this menu bar app’s service; no token was sent",
	"管理端口不是已核验内核唯一监听，未发送令牌":                        "The management port is not held exclusively by the verified service; no token was sent",
	"管理端口进程已变化，未发送令牌":                              "The process on the management port changed; no token was sent",
	"内核进程代未变，未重新读取凭据":                              "The background service process did not change; credentials were not reread",
	"无可核验的管理端口迁移":                                  "No management port change could be verified",
	"新端口未证明持有生效令牌，未发送旧凭据":                          "The service at the new port did not prove it holds the active token; no credentials were sent",
	"新端口不是内核当前生效的管理地址":                             "The new port is not the background service’s active management port",
	"内核未提供本机管理会话":                                  "The background service did not provide a local management session",
	"本机管理会话不唯一":                                    "The background service returned more than one local management session",
	"内核未提供可核验的本机管理会话":                              "The background service did not provide a verifiable local management session",
	"启动失败：请先把 Linkgate.app 拖进 Applications，再从那里启动": "Couldn’t start: Drag Linkgate.app into Applications, then open it from there",
	"启动失败：LaunchAgent 属于其他安装或配置，请先从原安装位置卸载":        "Couldn’t start: The LaunchAgent belongs to another installation or configuration. Uninstall it from its original location first.",
	"找不到配置文件，请先恢复配置后重试":                            "Configuration file not found. Restore it and try again.",
	"配置不存在，未启动服务":                                  "Configuration file not found; the service was not started",
	"无法识别安装状态，未修改服务":                               "Installation state could not be determined; service unchanged",
	"安装或卸载操作正在进行，暂不恢复内核":                           "Installation or uninstallation is in progress; the service was not restored",
	"启动失败：本安装的后台服务注册已移除，请在托盘菜单选择“恢复后台服务”；不会自动重装":                                "Couldn’t start: Registration for this installation was removed. Choose Restore Background Service from the menu. Linkgate won’t reinstall it automatically.",
	"管理端口已占用或无法确认空闲，未启动服务":                                                      "The management port is in use or cannot be confirmed free; the service was not started",
	"启动失败：内核运行中但管理接口不可用，不会停止或重装服务":                                              "Couldn’t connect: The background service is running but its management interface is unavailable. Linkgate won’t stop or reinstall it.",
	"已有后台登记但未加载；旧端口可能仍有手工启动的内核，未自动启动。请先确认旧面板或用 -admin 指定旧端口；确认无旧实例后再按原安装方式显式启动": "The service is registered but not loaded. A manually started service might still be using the old port. Check the old panel or pass the old port with -admin. Once you know no old instance is running, start it using the original installation method.",
	"内核已被显式卸载，停止恢复":                                  "The background service was explicitly uninstalled; recovery stopped",
	"请查看配置目录中的 kernel.log":                           "Check kernel.log in the configuration directory",
	"正在核验并恢复后台服务…":                                   "Verifying and restoring the background service…",
	"恢复成功：后台服务已恢复":                                   "The background service was restored",
	"后台服务已注册，无需恢复":                                   "The background service is already registered; no restore is needed",
	"无法确认内核进程代，未停止":                                  "The background service process could not be verified; forwarding was not stopped",
	"确认期间后台进程已变化，未停止":                                "The background process changed during confirmation; forwarding was not stopped",
	"安装锁归属未核实，未停止":                                   "The installation lock could not be verified; forwarding was not stopped",
	"安装或卸载正在进行，未停止服务":                                "Installation or uninstallation is in progress; forwarding was not stopped",
	"运行中的内核不属于当前 launchd 服务，未停止":                     "The running process does not belong to this launchd service; forwarding was not stopped",
	"launchd 服务属于其他安装或配置，未停止":                        "The launchd service belongs to another installation or configuration; forwarding was not stopped",
	"等待内核返回更新结果超时":                                   "Timed out waiting for the background service to return the update result",
	"管理接口地址无效":                                       "Invalid management interface address",
	"无法连接内核或请求超时":                                    "Could not connect to the background service, or the request timed out",
	"请求过于频繁，请稍后再试":                                   "Too many requests. Try again later.",
	"管理令牌未就绪或不匹配":                                    "Management token is not ready or does not match",
	"当前内核不支持检查更新":                                    "This version of the background service does not support update checks",
	"无法读取内核返回的更新结果":                                  "Could not read the update result returned by the background service",
	"新版信息缺少有效的版本或发布页链接":                              "Update information is missing a valid version or release link",
	"内核未返回有效的更新状态":                                   "The background service did not return a valid update status",
	"本机执行器未开始切换；服务未执行重启，请检查后重试":                      "The update helper did not start the switch. The service was not restarted. Check and try again.",
	"已取消安装 · 原服务继续运行":                                "Installation canceled · The service is still running",
	"无法读取当前在途请求数，未开始安装；请恢复管理连接后重试":                   "Could not read the number of in-flight requests. Installation did not start. Reconnect and try again.",
	"更新管理接口地址无效":                                     "Invalid update interface address",
	"无法连接更新管理接口；未停止服务":                               "Could not connect to the update interface; the service was not stopped",
	"内核未返回有效下载状态":                                    "The background service did not return a valid download status",
	"手工安装更新要求使用绝对配置路径":                               "Manual installation updates require an absolute configuration path",
	"无法核验配置或管理接口已禁用":                                 "Configuration could not be verified, or the management interface is disabled",
	"无法核验管理端口":                                       "The management port could not be verified",
	"更新要求管理接口可通过本机回环访问":                              "Updates require a management interface reachable over loopback",
	"无法核验私有管理令牌文件":                                   "Could not verify the private management token file",
	"无法读取原管理令牌":                                      "Could not read the original management token",
	"管理地址、令牌路径或数据目录尚未生效；未读取新凭据":                      "The management address, token path, or data directory isn’t active yet; no new credentials were read",
	"无法核验 macOS 用户目录":                                "Could not verify the macOS home directory",
	"当前在 Rosetta 下运行；请从发布页安装原生 arm64 版本":             "Linkgate is running under Rosetta. Install the native arm64 release.",
	"由 Homebrew 管理，请运行 brew upgrade --cask linkgate": "Managed by Homebrew. Run brew upgrade --cask linkgate",
	"Linkgate.app 请从官方发布页下载更新":                       "Download Linkgate.app updates from the official release page",
	"不属于当前用户的手工二进制安装，请从官方发布页获取对应安装包":                 "This is not a manual binary installation owned by the current user. Get the correct installer from the official release page.",
	"当前托盘或内核不是本安装的运行任务":                              "The current menu bar app or background service doesn’t belong to this installation",
	"管理令牌文件已变化；暂不安装，仍可检查或下载更新":                       "The management token file changed. Installation is unavailable, but you can still check or download updates.",
	"此包仅通过 SHA256 损坏检查，未认证发布者；请使用官方发布页":              "The checksum verifies the file isn’t corrupted, but does not verify the publisher. Use the official release page.",
	"缺少匹配的 macOS 手工安装更新":                             "No matching update for this manual macOS installation",
	"无法读取 macOS 更新确认结果":                              "Could not read the macOS update confirmation result",
	"下载的安装通道与 macOS 手工安装不匹配":                         "The download does not match the manual macOS installation channel",
	"无效的更新事务":                                        "Invalid update transaction",
	"待安装更新已变化，请重新检查":                                 "The selected update changed. Check for updates again.",
	"更新执行器已登记，请查看事务状态":                               "The update helper is already registered. Check the update status.",
	"管理凭据来源未核实":                                      "The source of the management credentials could not be verified",
	"尚未核实新内核进程代":                                     "The new background service process has not been verified yet",
	"内核配置来源未核实":                                      "The source of the background service configuration could not be verified",
	"内核配置来源不匹配":                                      "The background service is using a different configuration",
	"无法核验运行中的 LaunchAgent":                           "The running LaunchAgent could not be verified",
	"无法解析 launchctl list 输出，未修改服务":                   "Could not read launchctl output; service unchanged",
	"当前版本高于最新正式版":                                    "This version is newer than the latest stable release",
	"无法比较当前版本，请查看发布页":                                "Could not compare the current version. Check the release page.",
	"发布列表分页未查完整，请稍后重试":                               "Could not retrieve the full release list. Try again later.",
	"未找到可比较的正式版，请查看发布页":                              "No comparable stable release found. Check the release page.",
	"GitHub 请求受限，请稍后重试":                              "GitHub limited the request. Try again later.",
	"无法解析 GitHub 发布列表":                               "Could not read the GitHub release list",
	"连接 GitHub 查询发布超时":                               "Timed out while checking GitHub releases",
	"无法连接 GitHub 查询发布":                               "Could not connect to GitHub to check releases",
	"无法显示停止确认":                                       "Could not display the stop confirmation",
}

type trayDialogCopy struct{ title, body, cancel, confirm string }

func darwinPanelWarningCopy(reason panelOpenFailure) trayDialogCopy {
	copy := trayDialogCopy{
		title:   trayCopy("未能打开 Linkgate 面板", "Couldn’t Open the Linkgate Panel"),
		confirm: trayCopy("好", "OK"),
	}
	switch reason {
	case panelBrowserUnavailable:
		copy.body = trayCopy("系统未能打开默认浏览器。请检查默认浏览器设置，然后重新双击 Linkgate。", "macOS couldn’t open the default browser. Check your default browser settings, then double-click Linkgate again.")
	case panelUpdateInProgress:
		copy.body = trayCopy("后台正在更新或恢复。请等操作完成，再重新双击 Linkgate。", "The background service is updating or restoring. Wait for it to finish, then double-click Linkgate again.")
	default:
		copy.body = trayCopy("暂时无法核实后台连接。请点菜单栏 Linkgate 图标查看原因，选择「重试连接」；如刚改过管理端口，请先确认当前端口。连接恢复后可重新双击 Linkgate。", "The connection to the background service couldn’t be verified. Click the Linkgate menu bar icon for details and choose Retry Connection. If you just changed the management port, check which port is active. Once connected, double-click Linkgate again.")
	}
	return copy
}

func darwinStopCopy() trayDialogCopy {
	return trayDialogCopy{
		title:   trayCopy("停止转发并退出菜单栏？", "Stop Forwarding and Quit the Menu Bar App?"),
		body:    trayCopy("正在转发的请求可能中断，新请求将无法通过。此操作不会卸载后台服务；如果保留登录登记，下次登录仍可能启动。若只想关闭菜单栏，请取消并选择‘退出托盘’。", "In-flight requests may be interrupted, and new requests won’t be forwarded. This does not uninstall the background service. If it is registered to start at sign-in, it may start again next time you sign in. To close only the menu bar app, cancel and choose Quit Menu Bar App."),
		cancel:  trayCopy("取消", "Cancel"),
		confirm: trayCopy("停止转发", "Stop Forwarding"),
	}
}
