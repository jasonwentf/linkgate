//go:build darwin || windows

// linkgate-tray 是托盘外壳：只负责状态展示与打开面板，代理本身在 linkgate 内核里。
//
// 它只通过管理 API（回环地址）与内核通信，不导入内核状态，也不统计 Token。
package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"linkgate/internal/app"

	"fyne.io/systray"
	"gopkg.in/yaml.v3"
)

// version 可用 -ldflags "-X main.version=x.y.z" 覆盖；连上内核后以内核版本为准。
var version string

func init() {
	if version == "" {
		version = app.Version
	}
}

//go:embed icons/tray-mac.png
var iconMac []byte

//go:embed icons/logo.png
var iconLogo []byte

//go:embed icons/tray-win.ico
var iconWin []byte

const (
	pollInterval        = 2 * time.Second
	detailedServiceRows = 6 // Larger configurations use a summary and a complete submenu.
	panelW              = 1000
	panelH              = 760
)

// ---------- 管理 API 客户端 ----------

type upstream struct {
	Name             string `json:"name"`
	Status           string `json:"status"`
	Enabled          bool   `json:"enabled"`
	LastProbeLatency int64  `json:"last_probe_latency_ms"`
	LastProbeError   string `json:"last_probe_error"`
}

type group struct {
	Name      string     `json:"name"`
	Active    string     `json:"active"`
	Upstreams []upstream `json:"upstreams"`
}

type status struct {
	Version    string  `json:"version"`
	UptimeSec  int64   `json:"uptime_seconds"`
	ConfigPath string  `json:"config_path"`
	Groups     []group `json:"groups"`
}

type client struct {
	base  string // http://127.0.0.1:8766
	token string
	http  *http.Client
}

func (c *client) do(method, path string, body []byte, out any) error {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequest(method, c.base+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("X-Linkgate-Token", c.token)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(b, &e)
		if e.Error == "" {
			e.Error = strings.TrimSpace(string(b))
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, e.Error)
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

func (c *client) status() (*status, error) {
	var s status
	if err := c.do(http.MethodGet, "/__linkgate/v1/status", nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// reload 让内核重新读取磁盘上的配置并热加载，不写盘、不产生 .bak。
func (c *client) reload() error {
	return c.do(http.MethodPost, "/__linkgate/v1/reload", nil, nil)
}

// ---------- 本机配置定位（只读，不校验整份配置） ----------

type localSettings struct {
	configPath    string
	dataDir       string
	adminOverride string
	adminAddr     string
	adminListen   string
	adminDisabled bool
	configErr     error
	token         string
	tokenErr      error
}

func expand(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, strings.TrimLeft(p[1:], `/\`))
		}
	}
	return p
}

func defaultConfigPath() string {
	if p := strings.TrimSpace(os.Getenv("LINKGATE_CONFIG")); p != "" {
		return expand(p)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "linkgate.yaml"
	}
	return filepath.Join(home, ".linkgate", "config.yaml")
}

func loadSettings(configPath, adminOverride string) localSettings {
	return readSettings(configPath, adminOverride, !bundleTray())
}

func readSettings(configPath, adminOverride string, initialize bool) localSettings {
	configPath = expand(configPath)
	s := localSettings{configPath: configPath, adminOverride: adminOverride, adminAddr: "127.0.0.1:8766"}
	var initErr error
	// The bundle installer initializes only after checking the marker under lock.
	// A status poll must not recreate a missing config before a restore decision.
	if initialize {
		_, initErr = app.EnsureDefaultConfig(configPath)
	}

	// 只取 admin 与 data_dir 两项；配置有别的错误时托盘仍能工作。
	var partial struct {
		DataDir string `yaml:"data_dir"`
		Admin   struct {
			Listen    string `yaml:"listen"`
			TokenFile string `yaml:"token_file"`
			Disabled  bool   `yaml:"disabled"`
		} `yaml:"admin"`
	}
	b, err := os.ReadFile(configPath)
	if err == nil {
		err = yaml.Unmarshal(b, &partial)
	}
	if initErr != nil {
		if err != nil {
			s.configErr = fmt.Errorf("%v；%w", initErr, err)
		} else {
			s.configErr = initErr
		}
	} else {
		s.configErr = err
	}
	if partial.Admin.Listen != "" {
		s.adminAddr = partial.Admin.Listen
	}
	s.adminListen, s.adminDisabled = s.adminAddr, partial.Admin.Disabled
	if v := strings.TrimSpace(os.Getenv("LINKGATE_ADMIN")); v != "" {
		s.adminAddr = v
	}
	if adminOverride != "" {
		s.adminAddr = adminOverride
	}
	// Wildcard listeners are accessed over loopback; keep the original bind address for bootstrap.
	if host, port, err := net.SplitHostPort(s.adminAddr); err == nil {
		switch host {
		case "", "0.0.0.0":
			s.adminAddr = net.JoinHostPort("127.0.0.1", port)
		case "::":
			s.adminAddr = net.JoinHostPort("::1", port)
		}
	}

	s.dataDir = expand(partial.DataDir)
	if s.dataDir == "" {
		home, err := os.UserHomeDir()
		if err == nil {
			s.dataDir = filepath.Join(home, ".linkgate")
		}
	}
	if t := strings.TrimSpace(os.Getenv("LINKGATE_TOKEN")); t != "" {
		s.token = t
		return s
	}
	tokenPath := expand(partial.Admin.TokenFile)
	if tokenPath == "" {
		dataDir := expand(partial.DataDir)
		if dataDir == "" {
			home, _ := os.UserHomeDir()
			dataDir = filepath.Join(home, ".linkgate")
		}
		tokenPath = filepath.Join(dataDir, "admin.token")
	}
	tokenData, err := os.ReadFile(tokenPath)
	if err != nil {
		s.tokenErr = fmt.Errorf("读取令牌 %s 失败: %w", tokenPath, err)
		return s
	}
	s.token = strings.TrimSpace(string(tokenData))
	return s
}

// ---------- 文案 ----------

var statusText = map[string]string{
	"healthy":   "正常",
	"unhealthy": "不可用",
	"unknown":   "未知",
	"disabled":  "已停用",
}

func groupSummary(g group) string {
	if g.Active == "" {
		return g.Name + " · 无可用线路"
	}
	for _, u := range g.Upstreams {
		if u.Name != g.Active {
			continue
		}
		st := statusText[u.Status]
		if st == "" {
			st = u.Status
		}
		line := fmt.Sprintf("%s · %s %s", g.Name, u.Name, st)
		if u.LastProbeLatency > 0 {
			line += fmt.Sprintf(" %dms", u.LastProbeLatency)
		}
		return line
	}
	return g.Name + " · " + g.Active
}

func servicesSummary(groups []group) string {
	normal := 0
	for _, g := range groups {
		for _, u := range g.Upstreams {
			if u.Name == g.Active && u.Enabled && u.Status == "healthy" {
				normal++
				break
			}
		}
	}
	return fmt.Sprintf("%d 个服务 · %d 正常", len(groups), normal)
}

func groupTooltip(g group) string {
	parts := make([]string, 0, len(g.Upstreams))
	for _, u := range g.Upstreams {
		st := statusText[u.Status]
		if st == "" {
			st = u.Status
		}
		parts = append(parts, u.Name+" "+st)
	}
	return strings.Join(parts, "，")
}

func formatUptime(sec int64) string {
	d := time.Duration(sec) * time.Second
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%d天%d小时", int(d.Hours())/24, int(d.Hours())%24)
	case d >= time.Hour:
		return fmt.Sprintf("%d小时%d分", int(d.Hours()), int(d.Minutes())%60)
	default:
		return fmt.Sprintf("%d分", int(d.Minutes()))
	}
}

// ---------- 打开面板 / 文件 ----------

func browserCandidates() []string {
	switch runtime.GOOS {
	case "darwin":
		home, _ := os.UserHomeDir()
		var out []string
		for _, root := range []string{"/Applications", filepath.Join(home, "Applications")} {
			out = append(out,
				filepath.Join(root, "Google Chrome.app/Contents/MacOS/Google Chrome"),
				filepath.Join(root, "Microsoft Edge.app/Contents/MacOS/Microsoft Edge"),
			)
		}
		return out
	case "windows":
		var out []string
		for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			root := os.Getenv(env)
			if root == "" {
				continue
			}
			out = append(out,
				filepath.Join(root, `Google\Chrome\Application\chrome.exe`),
				filepath.Join(root, `Microsoft\Edge\Application\msedge.exe`),
			)
		}
		return out
	}
	return nil
}

func openPanel(panelURL string) error {
	for _, bin := range browserCandidates() {
		if _, err := os.Stat(bin); err != nil {
			continue
		}
		cmd := exec.Command(bin,
			"--app="+panelURL,
			fmt.Sprintf("--window-size=%d,%d", panelW, panelH),
		)
		if err := cmd.Start(); err == nil {
			go func() { _ = cmd.Wait() }()
			return nil
		}
	}
	return openDefault(panelURL)
}

func openDefault(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	default:
		return fmt.Errorf("不支持的平台 %s", runtime.GOOS)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func openConfigFile(path string) error {
	if _, err := os.Stat(path); err != nil {
		return err
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-t", path) // 用默认文本编辑器，避免 .yaml 无关联
	case "windows":
		cmd = exec.Command("notepad.exe", path)
	default:
		return fmt.Errorf("不支持的平台 %s", runtime.GOOS)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

// ---------- 托盘 ----------

// 平台钩子。只有 macOS 沿用既有 launchd 恢复；Windows 只在首次或手动重试时尝试。
var (
	bundleTray       = func() bool { return false }
	bootstrapKernel  = func(t *tray) (bool, error) { return false, nil }
	restoreKernel    = func(t *tray) (bool, error) { return false, fmt.Errorf("当前平台不支持恢复后台服务") }
	canRestoreKernel = func(t *tray) (bool, error) { return false, nil }
	stopKernel       = func(t *tray) error { return fmt.Errorf("无法确认内核归属，未停止") }
	trayLog          = func(format string, args ...any) {}
)

type tray struct {
	settings localSettings
	cli      *client

	// The tray loop owns all menu, connection and child state.
	kernelChild     *kernelChild
	bootstrapNotice string

	mTitle        *systray.MenuItem
	mInfo         *systray.MenuItem
	mGroups       []*systray.MenuItem
	mServices     *systray.MenuItem
	serviceRows   map[string]*systray.MenuItem
	mRetry        *systray.MenuItem
	mRestore      *systray.MenuItem
	mRestoreInfo  *systray.MenuItem
	restoreNotice string
	mPanel        *systray.MenuItem
	mReload       *systray.MenuItem
	mConfig       *systray.MenuItem
	mUpdate       *systray.MenuItem
	mUpdateInfo   *systray.MenuItem
	mRelease      *systray.MenuItem
	mUpdateAction *systray.MenuItem
	mUpdateNote   *systray.MenuItem
	mQuit         *systray.MenuItem
	mQuitStop     *systray.MenuItem
}

func newLocalHTTPClient(timeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func newTray(s localSettings) *tray {
	return &tray{
		settings: s,
		cli: &client{
			base:  "http://" + s.adminAddr,
			token: s.token,
			http:  newLocalHTTPClient(1500 * time.Millisecond),
		},
		serviceRows: make(map[string]*systray.MenuItem),
	}
}

func (t *tray) panelURL() string {
	return t.cli.base + "/__linkgate/ui#token=" + url.QueryEscape(t.cli.token)
}

func (t *tray) onReady() {
	if runtime.GOOS == "darwin" {
		systray.SetTemplateIcon(iconMac, iconMac)
	} else {
		icon, err := windowsIcon(iconLogo)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			icon = iconWin // Retain the generated ICO if the PNG is ever invalid.
		}
		systray.SetIcon(icon)
	}
	systray.SetTooltip("Linkgate")

	t.mTitle = systray.AddMenuItem("Linkgate · "+version, "")
	t.mTitle.Disable()
	t.mInfo = systray.AddMenuItem("未连接", "")
	t.mInfo.Disable()
	for i := 0; i < detailedServiceRows; i++ {
		m := systray.AddMenuItem("", "")
		m.Disable()
		m.Hide()
		t.mGroups = append(t.mGroups, m)
	}
	t.mServices = systray.AddMenuItem("服务", "展开查看所有服务的当前线路")
	t.mServices.Hide()
	t.mRetry = systray.AddMenuItem("重试连接", "立即重新拉取内核状态")
	if runtime.GOOS == "windows" {
		t.mRetry.SetTooltip("重试连接；仅在管理端口空闲时启动内核")
	}
	if bundleTray() {
		t.mRestore = systray.AddMenuItem("恢复后台服务", "仅恢复本安装的 LaunchAgent；不会恢复已明确卸载的服务")
		t.mRestore.Hide()
		t.mRestoreInfo = systray.AddMenuItem("", "")
		t.mRestoreInfo.Disable()
		t.mRestoreInfo.Hide()
	}
	systray.AddSeparator()
	t.mPanel = systray.AddMenuItem("打开面板", "")
	t.mReload = systray.AddMenuItem("重新加载配置", "让内核重新读取配置文件并热加载")
	t.mConfig = systray.AddMenuItem("打开配置文件", t.settings.configPath)
	systray.AddSeparator()
	t.mUpdate = systray.AddMenuItem("检查更新", "检查正式版；不会自动下载或安装")
	t.mUpdateInfo = systray.AddMenuItem("", "")
	t.mUpdateInfo.Disable()
	t.mUpdateInfo.Hide()
	t.mRelease = systray.AddMenuItem("", "在默认浏览器打开发布页")
	t.mRelease.Hide()
	t.mUpdateAction = systray.AddMenuItem("", "")
	t.mUpdateAction.Hide()
	t.mUpdateNote = systray.AddMenuItem("", "")
	t.mUpdateNote.Disable()
	t.mUpdateNote.Hide()
	systray.AddSeparator()
	t.mQuit = systray.AddMenuItem("退出托盘", "只退出托盘，内核继续运行")
	t.mQuitStop = systray.AddMenuItem("退出并停止内核", "停止当前安装的内核，会中断正在转发的请求")

	go t.loop()
}

type trayAction int

const (
	retryConnection trayAction = iota
	restoreService
	showPanel
	reloadConfig
	showConfig
	checkUpdate
	showRelease
	updateWorkflow
	quitTray
	quitAndStop
)

// systray delivers over unbuffered channels and drops clicks if nobody is
// listening. Keep receiving while the tray loop is doing management I/O.
func (t *tray) captureClicks(ctx context.Context) <-chan trayAction {
	queue := make(chan trayAction, 16)
	var restoreClicks <-chan struct{}
	if t.mRestore != nil {
		restoreClicks = t.mRestore.ClickedCh
	}
	go func() {
		for {
			var action trayAction
			select {
			case <-ctx.Done():
				return
			case <-t.mRetry.ClickedCh:
				action = retryConnection
			case <-restoreClicks:
				action = restoreService
			case <-t.mPanel.ClickedCh:
				action = showPanel
			case <-t.mReload.ClickedCh:
				action = reloadConfig
			case <-t.mConfig.ClickedCh:
				action = showConfig
			case <-t.mUpdate.ClickedCh:
				action = checkUpdate
			case <-t.mUpdateAction.ClickedCh:
				action = updateWorkflow
			case <-t.mRelease.ClickedCh:
				action = showRelease
			case <-t.mQuit.ClickedCh:
				action = quitTray
			case <-t.mQuitStop.ClickedCh:
				action = quitAndStop
			}
			select {
			case queue <- action:
			case <-ctx.Done():
				return
			}
		}
	}()
	return queue
}

func (t *tray) loop() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	clicks := t.captureClicks(ctx)
	updateResults := make(chan trayUpdateStatus, 1)
	var update trayUpdateStatus
	busyUpdate := false
	var handoffAt time.Time
	trayLog("托盘启动")
	t.refresh(true)
	update = localTrayTransaction(update, t.settings)
	if update.Transaction != nil {
		t.showUpdate(update)
	}
	for {
		select {
		case <-tick.C:
			t.refresh(runtime.GOOS == "darwin" && !update.installing())
			if !busyUpdate && (platformUpdateInstaller != nil || update.Transaction != nil) {
				if update.LocalAction == "handoff" && time.Since(handoffAt) > 60*time.Second {
					update.LocalAction = ""
					update.Notice = "本机执行器未开始切换；服务未执行重启，请检查后重试"
				}
				busyUpdate = true
				c, previous, settings := *t.cli, update, t.settings
				go func() { updateResults <- refreshTrayUpdate(ctx, c, previous, settings) }()
			}
		case update = <-updateResults:
			busyUpdate = false
			if update.LocalAction != "handoff" {
				handoffAt = time.Time{}
			} else if handoffAt.IsZero() {
				handoffAt = time.Now()
			}
			kind := ""
			if update.Error != nil {
				kind = update.Error.Kind
			}
			trayLog("更新检查结果：state=%q kind=%q", update.State, kind)
			t.showUpdate(update)
		case action := <-clicks:
			switch action {
			case retryConnection:
				if update.installing() || update.LocalAction == "confirm" {
					continue
				}
				trayLog("菜单：重试连接")
				t.refresh(true)
			case restoreService:
				trayLog("菜单：恢复后台服务")
				t.restoreBackgroundService()
			case showPanel:
				trayLog("菜单：打开面板")
				if err := openPanel(t.panelURL()); err != nil {
					trayLog("打开面板失败")
					t.setInfo("打开面板失败: " + err.Error())
				}
			case reloadConfig:
				if update.installing() || update.LocalAction == "confirm" {
					continue
				}
				trayLog("菜单：重新加载配置")
				if err := t.cli.reload(); err != nil {
					trayLog("重新加载配置失败")
					t.setInfo("重新加载失败: " + err.Error())
				} else {
					t.setInfo("配置已重新加载")
				}
			case showConfig:
				trayLog("菜单：打开配置文件")
				if err := openConfigFile(t.settings.configPath); err != nil {
					trayLog("打开配置文件失败")
					t.setInfo("打开配置文件失败: " + err.Error())
				}
			case checkUpdate:
				if busyUpdate || update.State == "checking" || update.installing() || update.downloading() {
					continue
				}
				trayLog("菜单：检查更新")
				update = trayUpdateStatus{State: "checking"}
				busyUpdate = true
				t.showUpdate(update)
				c := *t.cli // Refresh may change its base or token while the worker is polling.
				go func() { updateResults <- checkTrayUpdates(ctx, c) }()
			case updateWorkflow:
				if busyUpdate {
					continue
				}
				action, _ := update.action(t.settings)
				if action == "" {
					continue
				}
				busyUpdate = true
				previous, settings, c := update, t.settings, *t.cli
				update.LocalAction, update.Notice = action, ""
				if action == "install" {
					update.LocalAction = "confirm"
				}
				t.showUpdate(update)
				go func() { updateResults <- runTrayUpdateAction(ctx, c, settings, previous, action) }()
			case showRelease:
				if link := updateReleaseLink(update); link != "" {
					trayLog("菜单：打开发布页")
					if err := openDefault(link); err != nil {
						trayLog("打开发布页失败")
						t.mUpdateInfo.SetTitle("无法打开发布页，请重试")
					}
				}
			case quitTray:
				if update.installing() || update.LocalAction == "confirm" {
					continue
				}
				trayLog("菜单：只退出托盘")
				systray.Quit()
				return
			case quitAndStop:
				if update.installing() || update.LocalAction == "confirm" {
					continue
				}
				trayLog("菜单：退出并停止内核")
				if err := stopKernel(t); err != nil {
					trayLog("内核未停止")
					t.mQuitStop.SetTitle(truncate("停止失败："+err.Error(), 60))
					t.mQuitStop.SetTooltip(err.Error())
					continue
				}
				trayLog("内核已停止，退出托盘")
				systray.Quit()
				return
			}
		}
	}
}

func (t *tray) showUpdate(s trayUpdateStatus) {
	info, release := s.menuText()
	if s.State == "checking" || s.installing() || s.downloading() || s.LocalAction != "" {
		t.mUpdate.Disable()
	} else {
		t.mUpdate.Enable()
	}
	t.mUpdateInfo.SetTitle(truncate(info, 88))
	t.mUpdateInfo.SetTooltip(info)
	if info == "" {
		t.mUpdateInfo.Hide()
	} else {
		t.mUpdateInfo.Show()
	}
	if _, label := s.action(t.settings); label != "" {
		t.mUpdateAction.SetTitle(label)
		t.mUpdateAction.Show()
	} else {
		t.mUpdateAction.Hide()
	}
	if note := s.availabilityNotice(t.settings); note != "" && (s.State == "available" || s.Transaction != nil && s.Transaction.Phase == app.UpdateVerified) {
		t.mUpdateNote.SetTitle(truncate(note, 88))
		t.mUpdateNote.SetTooltip(note)
		t.mUpdateNote.Show()
	} else {
		t.mUpdateNote.Hide()
	}
	if release == "" {
		t.mRelease.Hide()
	} else {
		t.mRelease.SetTitle(release)
		t.mRelease.Show()
	}
}

func (t *tray) setRestoreNotice(message string) {
	t.restoreNotice = message
	if t.mRestoreInfo != nil {
		t.mRestoreInfo.SetTitle(truncate(message, 88))
		t.mRestoreInfo.SetTooltip(message)
		t.mRestoreInfo.Show()
	}
}

func (t *tray) restoreBackgroundService() {
	t.setRestoreNotice("正在核验并恢复后台服务…")
	t.reloadLocalSettings()
	if t.settings.configErr != nil {
		t.setRestoreNotice("恢复失败：配置不可用：" + t.settings.configErr.Error())
		return
	}
	started, err := restoreKernel(t) // Always rechecks durable state and ownership.
	switch {
	case err != nil:
		t.setRestoreNotice("恢复失败：" + err.Error())
	case started:
		t.setRestoreNotice("恢复成功：后台服务已恢复")
	default:
		t.setRestoreNotice("后台服务已注册，无需恢复")
	}
	if t.mTitle != nil {
		t.refresh(false)
	}
}

func (t *tray) restoreAvailable(disconnected bool) bool {
	if !disconnected || t.settings.configErr != nil || t.settings.adminDisabled {
		return false
	}
	available, err := canRestoreKernel(t)
	return err == nil && available
}

func (t *tray) updateRestoreMenu(disconnected bool) {
	if t.mRestore == nil {
		return
	}
	if t.restoreAvailable(disconnected) {
		t.mRestore.Show()
	} else {
		t.mRestore.Hide()
	}
}

func (t *tray) setInfo(s string) {
	t.mInfo.SetTitle(truncate(s, 60))
	t.mInfo.SetTooltip(s)
}

func (t *tray) reloadLocalSettings() {
	fresh := loadSettings(t.settings.configPath, t.settings.adminOverride)
	t.settings = fresh
	t.cli.base, t.cli.token = "http://"+fresh.adminAddr, fresh.token
}

func shouldBootstrap(err error, allow bool) bool {
	return allow && err != nil && !isUnauthorizedError(err)
}

func (t *tray) refresh(allowBootstrap bool) {
	// Every poll re-reads both URL and token; Windows manual retry and periodic
	// updates must observe edits, while bootstrap itself remains separately gated.
	t.reloadLocalSettings()

	var st *status
	err := t.settings.configErr
	if err == nil {
		st, err = t.cli.status()
	}
	if shouldBootstrap(err, allowBootstrap) {
		if started, bootstrapErr := bootstrapKernel(t); bootstrapErr != nil {
			err = bootstrapErr
		} else if started {
			st, err = t.cli.status()
		}
	} else if err == nil && allowBootstrap && runtime.GOOS == "windows" {
		trayLog("跳过内核启动：管理接口已连接")
	}
	t.updateRestoreMenu(err != nil)
	if err != nil {
		msg := "未连接：" + shortErr(err)
		if t.settings.configErr != nil {
			msg = "配置不可用：" + t.settings.configErr.Error()
		} else if !isUnauthorizedError(err) {
			if t.settings.tokenErr != nil && !(runtime.GOOS == "windows" && t.bootstrapNotice != "") {
				msg = "未连接：" + t.settings.tokenErr.Error()
			}
			if t.bootstrapNotice != "" {
				msg = t.bootstrapNotice
			}
		}
		t.mTitle.SetTitle("Linkgate · " + version)
		t.setInfo(msg)
		for _, m := range t.mGroups {
			m.Hide()
		}
		t.mServices.Hide()
		t.mRetry.Show()
		t.mPanel.Disable()
		t.mReload.Disable()
		systray.SetTooltip(msg)
		return
	}

	t.bootstrapNotice = ""
	ver := st.Version
	if ver == "" {
		ver = version
	}
	t.mTitle.SetTitle("Linkgate · " + ver)
	t.mInfo.SetTitle("运行 " + formatUptime(st.UptimeSec))
	t.mInfo.SetTooltip(st.ConfigPath)
	t.mRetry.Hide()
	t.mPanel.Enable()
	t.mReload.Enable()

	tips := []string{"Linkgate " + ver, servicesSummary(st.Groups)}
	seen := make(map[string]bool, len(st.Groups))
	for _, g := range st.Groups {
		line := groupSummary(g)
		tips = append(tips, line)
		seen[g.Name] = true
		m := t.serviceRows[g.Name]
		if m == nil {
			m = t.mServices.AddSubMenuItem(line, groupTooltip(g))
			m.Disable()
			t.serviceRows[g.Name] = m
		}
		m.SetTitle(truncate(line, 72))
		m.SetTooltip(groupTooltip(g))
		m.Show()
	}
	for name, m := range t.serviceRows {
		if !seen[name] {
			m.Hide()
		}
	}
	if len(st.Groups) > detailedServiceRows {
		for _, m := range t.mGroups {
			m.Hide()
		}
		t.mServices.SetTitle(servicesSummary(st.Groups))
		t.mServices.Show()
	} else {
		t.mServices.Hide()
		for i, m := range t.mGroups {
			if i < len(st.Groups) {
				m.SetTitle(truncate(groupSummary(st.Groups[i]), 72))
				m.SetTooltip(groupTooltip(st.Groups[i]))
				m.Show()
			} else {
				m.Hide()
			}
		}
	}
	if len(st.Groups) == 0 {
		t.mGroups[0].SetTitle("暂无服务 · 在面板中添加")
		t.mGroups[0].Show()
	}
	systray.SetTooltip(strings.Join(tips, "\n"))
}

func isUnauthorizedError(err error) bool {
	return err != nil && strings.HasPrefix(err.Error(), "HTTP 401:")
}

func shortErr(err error) string {
	s := err.Error()
	if strings.Contains(s, "connection refused") || strings.Contains(s, "actively refused") {
		return "内核未运行"
	}
	if strings.Contains(s, "Client.Timeout") || strings.Contains(s, "timeout") {
		return "请求超时"
	}
	if strings.HasPrefix(s, "HTTP 401") {
		return "端口或令牌不匹配"
	}
	// Menu titles are truncated by setInfo; preserve full diagnostics (including
	// shell commands) here for the status line and tooltip.
	return s
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func main() {
	if platformUpdateEarlyMain() {
		return
	}
	configPath := flag.String("config", defaultConfigPath(), "配置文件路径（默认 LINKGATE_CONFIG 或 ~/.linkgate/config.yaml）")
	adminAddr := flag.String("admin", "", "管理接口地址，覆盖配置里的 admin.listen（也可用 LINKGATE_ADMIN）")
	once := flag.Bool("once", false, "只拉取一次状态并打印菜单摘要，然后退出（用于排查）")
	showVersion := flag.Bool("version", false, "打印托盘版本后退出")
	flag.Parse()
	if *showVersion {
		fmt.Printf("linkgate-tray %s\n", version)
		return
	}

	s := loadSettings(expand(*configPath), *adminAddr)
	t := newTray(s)

	if *once {
		st, err := t.cli.status()
		if err != nil {
			if s.tokenErr != nil {
				fmt.Fprintln(os.Stderr, s.tokenErr)
			}
			fmt.Fprintln(os.Stderr, "未连接:", err)
			os.Exit(1)
		}
		fmt.Printf("Linkgate · %s  运行 %s\n", st.Version, formatUptime(st.UptimeSec))
		for _, g := range st.Groups {
			fmt.Println(groupSummary(g))
		}
		return
	}

	systray.Run(t.onReady, func() {})
}
