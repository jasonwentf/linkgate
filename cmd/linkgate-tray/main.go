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

// version is the tray build version, independent of the connected kernel.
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

const darwinColdPortHelp = "若管理端口已保存但尚未重启，请从旧面板 URL 确认实际端口，再用 -admin 127.0.0.1:<旧端口> 打开托盘（IPv6 用 [::1]）；不会自动扫描或保存凭据。"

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
	Version        string   `json:"version"`
	UptimeSec      int64    `json:"uptime_seconds"`
	ConfigPath     string   `json:"config_path"`
	Groups         []group  `json:"groups"`
	PendingRestart []string `json:"pending_restart"`
}

type client struct {
	base      string // http://127.0.0.1:8766
	token     string
	http      *http.Client
	verify    func(context.Context, string) error
	transport func(time.Duration) *http.Client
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
	resp, err := c.doAuthenticated(req)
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

func (c client) withTimeout(timeout time.Duration) *http.Client {
	if c.transport != nil {
		return c.transport(timeout)
	}
	return newLocalHTTPClient(timeout)
}

func (c *client) doAuthenticated(req *http.Request) (*http.Response, error) {
	if c.verify != nil {
		if c.token == "" {
			return nil, fmt.Errorf("管理令牌未就绪")
		}
		if err := c.verify(req.Context(), c.base); err != nil {
			return nil, err
		}
	}
	req.Header.Set("X-Linkgate-Token", c.token)
	return c.http.Do(req)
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
	tokenFile     string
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
	return readSettingsWith(configPath, adminOverride, initialize, true, os.ReadFile)
}

func readSettingsWith(configPath, adminOverride string, initialize, readToken bool, readConfig func(string) ([]byte, error)) localSettings {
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
	b, err := readConfig(configPath)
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
		case "localhost":
			if runtime.GOOS == "darwin" {
				s.adminAddr = net.JoinHostPort("127.0.0.1", port)
			}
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
	if readToken {
		if token := strings.TrimSpace(os.Getenv("LINKGATE_TOKEN")); token != "" {
			s.token = token
			return s
		}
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
	s.tokenFile = tokenPath
	if !readToken {
		return s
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
		return g.Name + " · " + trayCopy("无可用线路", "No available route")
	}
	for _, u := range g.Upstreams {
		if u.Name != g.Active {
			continue
		}
		st := trayServiceStatus(u.Status)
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
	copy := trayCopy("%d 个服务 · %d 正常", "%d services · %d healthy")
	if len(groups) == 1 {
		copy = trayCopy(copy, "%d service · %d healthy")
	}
	return fmt.Sprintf(copy, len(groups), normal)
}

func groupTooltip(g group) string {
	parts := make([]string, 0, len(g.Upstreams))
	for _, u := range g.Upstreams {
		st := trayServiceStatus(u.Status)
		parts = append(parts, u.Name+" "+st)
	}
	return strings.Join(parts, trayCopy("，", ", "))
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
	bundleTray              = func() bool { return false }
	bootstrapKernel         = func(t *tray) (bool, error) { return false, nil }
	restoreKernel           = func(t *tray) (bool, error) { return false, fmt.Errorf("当前平台不支持恢复后台服务") }
	canRestoreKernel        = func(t *tray) (bool, error) { return false, nil }
	configureTrayConnection = func(*tray) {}
	configureTrayOnce       func(*tray)
	registrationText        func(*tray) string
	verifyPanelTarget       func(*tray) error
	runInstalledTray        = func(*tray) bool { return false }
	prepareStopKernel       func(context.Context, *tray) (func() error, error)
	confirmStopKernel       = func(context.Context) (bool, error) { return true, nil }
	stopKernel              = func(t *tray) error { return fmt.Errorf("无法确认内核归属，未停止") }
	trayLog                 = func(format string, args ...any) {}
)

type trayMenuRow struct {
	*menuRow
	item      *systray.MenuItem
	ClickedCh <-chan struct{}
}

func wrapTrayMenu(item *systray.MenuItem, title, tooltip string) *trayMenuRow {
	return &trayMenuRow{menuRow: newMenuRow(item, title, tooltip), item: item, ClickedCh: item.ClickedCh}
}

func addTrayMenu(title, tooltip string) *trayMenuRow {
	return wrapTrayMenu(systray.AddMenuItem(title, tooltip), title, tooltip)
}

type tray struct {
	settings localSettings
	cli      *client

	// The tray loop owns all menu, connection and child state.
	kernelChild     *kernelChild
	bootstrapNotice string

	mTitle            *trayMenuRow
	mRegistration     *trayMenuRow
	iconTooltip       string
	writeIconTooltip  func(string)
	keepAuthenticated bool
	activeSettings    localSettings
	activeGeneration  string
	prepareCandidate  func(context.Context, localSettings, string) (localSettings, string, func(time.Duration) *http.Client, error)
	migrateConnection func(*tray) (*status, error)
	connected         bool
	mInfo             *trayMenuRow
	mGroups           []*trayMenuRow
	mServices         *trayMenuRow
	serviceRows       map[string]*trayMenuRow
	mRetry            *trayMenuRow
	mRestore          *trayMenuRow
	mRestoreInfo      *trayMenuRow
	restoreNotice     string
	mPanel            *trayMenuRow
	panelTap          panelTap
	appPanel          *installedPanelRequest // only the installed macOS app supplies Finder intents
	mReload           *trayMenuRow
	mConfig           *trayMenuRow
	mUpdate           *trayMenuRow
	mUpdateInfo       *trayMenuRow
	mRelease          *trayMenuRow
	mUpdateAction     *trayMenuRow
	mUpdateNote       *trayMenuRow
	mQuit             *trayMenuRow
	mQuitStop         *trayMenuRow
	language          *trayLanguageMenu
	localizedRows     []func()
	connectionCopy    func(bool)
	transientInfo     func() string
	lastUpdate        trayUpdateMenu
}

func newLocalHTTPClient(timeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &http.Client{Timeout: timeout, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

func newTray(s localSettings) *tray {
	t := &tray{
		settings: s,
		cli: &client{
			base:  "http://" + s.adminAddr,
			token: s.token,
			http:  newLocalHTTPClient(1500 * time.Millisecond),
		},
		serviceRows: make(map[string]*trayMenuRow),
	}
	configureTrayConnection(t)
	return t
}

func (t *tray) openVerifiedPanel() error {
	if verifyPanelTarget != nil {
		if err := verifyPanelTarget(t); err != nil {
			return err
		}
	}
	return openPanel(t.panelURL())
}

func (t *tray) panelURL() string {
	if t.keepAuthenticated { // The local panel sets its own cookie. Never put a token in a browser URL.
		return t.cli.base + "/__linkgate/ui"
	}
	return t.cli.base + "/__linkgate/ui#token=" + url.QueryEscape(t.cli.token)
}

func (t *tray) onReady() {
	t.setupLanguage()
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
	t.setIconTooltip("Linkgate")

	t.mTitle = t.addBilingualMenu("Linkgate 菜单栏 · "+version, "Linkgate menu bar · "+version, "", "")
	t.mTitle.Disable()
	t.mInfo = addTrayMenu(trayCopy("未连接", "Disconnected"), "")
	t.mInfo.Disable()
	if registrationText != nil {
		t.mRegistration = addTrayMenu(trayCopy("下次登录：登记未核实", "Next sign-in: registration unverified"), trayCopy(registrationTooltipZH, registrationTooltipEN))
		t.mRegistration.Disable()
	}
	for i := 0; i < detailedServiceRows; i++ {
		m := addTrayMenu("", "")
		m.Disable()
		m.Hide()
		t.mGroups = append(t.mGroups, m)
	}
	t.mServices = addTrayMenu(trayCopy("服务", "Services"), trayCopy(servicesTooltipZH, servicesTooltipEN))
	t.mServices.Hide()
	t.mRetry = t.addBilingualMenu("重试连接", "Retry Connection", "立即重新拉取内核状态", "Check the background service again now")
	if runtime.GOOS == "windows" {
		t.mRetry.SetTooltip("重试连接；仅在管理端口空闲时启动内核")
	}
	if bundleTray() {
		t.mRestore = t.addBilingualMenu("恢复后台服务", "Restore Background Service", "仅恢复本安装的 LaunchAgent；不会恢复已明确卸载的服务", "Restore only this installation’s LaunchAgent; do not restore an explicitly uninstalled service")
		t.mRestore.Hide()
		t.mRestoreInfo = addTrayMenu("", "")
		t.mRestoreInfo.Disable()
		t.mRestoreInfo.Hide()
	}
	systray.AddSeparator()
	t.mPanel = t.addBilingualMenu("打开面板", "Open Panel", "", "")
	t.mReload = t.addBilingualMenu("重新加载配置", "Reload Configuration", "让内核重新读取配置文件并热加载", "Apply the configuration file without restarting the background service")
	t.mConfig = t.addBilingualMenu("打开配置文件", "Open Configuration File", t.settings.configPath, t.settings.configPath)
	systray.AddSeparator()
	t.mUpdate = t.addBilingualMenu("检查更新", "Check for Updates", "检查正式版；不会自动下载或安装", "Check for stable releases without downloading or installing")
	t.mUpdateInfo = addTrayMenu("", "")
	t.mUpdateInfo.Disable()
	t.mUpdateInfo.Hide()
	t.mRelease = addTrayMenu("", trayCopy("在默认浏览器打开发布页", "Open the release page in your default browser"))
	t.mRelease.Hide()
	t.mUpdateAction = addTrayMenu("", "")
	t.mUpdateAction.Hide()
	t.mUpdateNote = addTrayMenu("", "")
	t.mUpdateNote.Disable()
	t.mUpdateNote.Hide()
	systray.AddSeparator()
	t.addLanguageMenu()
	t.mQuit = t.addBilingualMenu("退出托盘", "Quit Menu Bar App", "只退出托盘，内核继续运行", "Quit the menu bar app and leave forwarding running")
	if runtime.GOOS != "darwin" || bundleTray() {
		t.mQuitStop = t.addBilingualMenu("停止转发并退出…", "Stop Forwarding and Quit…", "中断正在转发的请求；不会卸载登录登记", "Interrupt forwarded requests without removing the sign-in registration")
	}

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
	useSystemLanguage
	useChinese
	useEnglish
)

// systray delivers over unbuffered channels and drops clicks if nobody is
// listening. Keep receiving while the tray loop is doing management I/O.
func (t *tray) captureClicks(ctx context.Context) <-chan trayAction {
	queue := make(chan trayAction, 16)
	var restoreClicks <-chan struct{}
	if t.mRestore != nil {
		restoreClicks = t.mRestore.ClickedCh
	}
	var stopClicks <-chan struct{}
	if t.mQuitStop != nil {
		stopClicks = t.mQuitStop.ClickedCh
	}
	system, chinese, english := t.language.clicks()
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
			case <-stopClicks:
				action = quitAndStop
			case <-system:
				action = useSystemLanguage
			case <-chinese:
				action = useChinese
			case <-english:
				action = useEnglish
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
	defer t.panelTap.target.Store(nil)
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	clicks := t.captureClicks(ctx)
	updateResults := make(chan trayUpdateStatus, 1)
	var update trayUpdateStatus
	busyUpdate := false
	var handoffAt time.Time
	resumeResults := make(chan installedPanelResumeResult, 1)
	trayLog("托盘启动")
	update = localTrayTransaction(update, t.settings)
	t.refresh(!update.installing())
	update = localTrayTransaction(update, t.updateSettings())
	t.showUpdate(update)
	var finderOpen <-chan struct{}
	if t.appPanel != nil {
		finderOpen = t.appPanel.wake
	}
	type stopConfirmation struct {
		stop func() error
		err  error
	}
	var stopResult <-chan stopConfirmation
	for {
		finder, poll, updates := finderOpen, tick.C, (<-chan trayUpdateStatus)(updateResults)
		if stopResult != nil {
			// Leave the modal loop alone but continue to accept Quit Menu Bar App.
			finder, poll, updates = nil, nil, nil
		}
		select {
		case result := <-stopResult:
			stopResult = nil
			if result.err == nil && result.stop != nil {
				result.err = result.stop() // Recheck ownership and stop on the tray loop.
				if result.err == nil {
					trayLog("内核已停止，退出托盘")
					systray.Quit()
					return
				}
			}
			if result.err != nil {
				t.showStopFailure(result.err)
			}
		case <-finder:
			if t.appPanel.resuming {
				continue
			}
			updating := update.installing() || update.LocalAction == "confirm"
			if !updating {
				t.refresh(false)
				t.showUpdate(update)
			}
			if updating || !t.appPanel.startResume(ctx, t, resumeResults) {
				t.appPanel.begin(time.Now())
				t.appPanel.advance(t, updating)
			}
		case result := <-resumeResults:
			if t.appPanel.completeResume(result) {
				updating := update.installing() || update.LocalAction == "confirm"
				if !updating {
					t.refresh(false)
				}
				t.appPanel.advance(t, updating)
			}
		case <-poll:
			t.updateLanguage("")
			wasConnected := t.connected
			t.refresh(runtime.GOOS == "darwin" && !update.installing() && !t.appPanel.resumePending())
			if t.appPanel != nil {
				t.appPanel.advance(t, update.installing() || update.LocalAction == "confirm")
			}
			if wasConnected != t.connected {
				t.showUpdate(update)
			}
			if !busyUpdate && (t.connected && platformUpdateInstaller != nil || update.Transaction != nil) {
				if update.LocalAction == "handoff" && time.Since(handoffAt) > 60*time.Second {
					update.LocalAction = ""
					update.Notice = "本机执行器未开始切换；服务未执行重启，请检查后重试"
				}
				busyUpdate = true
				c, previous, settings, connected := *t.cli, update, t.updateSettings(), t.connected
				go func() { updateResults <- refreshTrayUpdate(ctx, c, previous, settings, connected) }()
			}
		case update = <-updates:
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
			if stopResult != nil && action != quitTray {
				continue
			}
			if t.appPanel != nil && t.appPanel.resuming {
				switch action {
				case quitTray, useSystemLanguage, useChinese, useEnglish:
				default:
					continue // Don’t start a competing service action during a Finder resume.
				}
			}
			switch action {
			case useSystemLanguage:
				t.updateLanguage(trayLanguageSystem)
			case useChinese:
				t.updateLanguage(trayLanguageChinese)
			case useEnglish:
				t.updateLanguage(trayLanguageEnglish)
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
				if !t.connected {
					continue
				}
				if t.appPanel != nil && !t.appPanel.claim(time.Now()) {
					continue // Coalesce menu and Finder intents during a handoff.
				}
				trayLog("菜单：打开面板")
				err := t.openVerifiedPanel()
				if t.appPanel != nil {
					t.appPanel.finish(time.Now())
				}
				if err != nil {
					trayLog("打开面板失败")
					t.setLocalizedInfo(func() string {
						return trayCopy("打开面板失败: ", "Couldn’t open the panel: ") + trayReason(err)
					})
				}
			case reloadConfig:
				if !t.connected || update.installing() || update.LocalAction == "confirm" {
					continue
				}
				trayLog("菜单：重新加载配置")
				if err := t.cli.reload(); err != nil {
					trayLog("重新加载配置失败")
					t.setLocalizedInfo(func() string {
						return trayCopy("重新加载失败: ", "Couldn’t reload configuration: ") + trayReason(err)
					})
				} else {
					t.setLocalizedInfo(func() string { return trayCopy("配置已重新加载", "Configuration reloaded") })
				}
			case showConfig:
				trayLog("菜单：打开配置文件")
				if err := openConfigFile(t.settings.configPath); err != nil {
					trayLog("打开配置文件失败")
					t.setLocalizedInfo(func() string {
						return trayCopy("打开配置文件失败: ", "Couldn’t open the configuration file: ") + trayReason(err)
					})
				}
			case checkUpdate:
				if !t.connected || busyUpdate || update.State == "checking" || update.installing() || update.downloading() {
					continue
				}
				trayLog("菜单：检查更新")
				update = trayUpdateStatus{State: "checking"}
				busyUpdate = true
				t.showUpdate(update)
				c := *t.cli // Refresh may change its base or token while the worker is polling.
				go func() { updateResults <- checkTrayUpdates(ctx, c) }()
			case updateWorkflow:
				if busyUpdate || !t.connected {
					continue
				}
				action, _, _ := update.eligibility(t.updateSettings(), t.connected)
				if action == "" {
					continue
				}
				busyUpdate = true
				previous, settings, c := update, t.updateSettings(), *t.cli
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
						t.lastUpdate.releaseFailed = true
						t.mUpdateInfo.SetTitle(trayCopy("无法打开发布页，请重试", "Couldn’t open the release page. Try again."))
					}
				}
			case quitTray:
				if update.installing() || update.LocalAction == "confirm" {
					continue
				}
				trayLog("菜单：只退出托盘")
				cancel() // Invalidate a queued or visible native confirmation before quitting.
				systray.Quit()
				return
			case quitAndStop:
				if update.installing() || update.LocalAction == "confirm" {
					continue
				}
				trayLog("菜单：退出并停止内核")
				if runtime.GOOS == "darwin" && prepareStopKernel != nil {
					stop, err := prepareStopKernel(ctx, t)
					if err != nil {
						t.showStopFailure(err)
						continue
					}
					result := make(chan stopConfirmation, 1)
					stopResult = result
					go func() {
						ok, err := confirmStopKernel(ctx)
						if !ok || err != nil || ctx.Err() != nil {
							stop = nil
						}
						result <- stopConfirmation{stop: stop, err: err}
					}()
					continue
				}
				stopped, err := stopPreparedAfterConfirmation(ctx, t, confirmStopKernel, prepareStopKernel)
				if err != nil {
					t.showStopFailure(err)
				}
				if !stopped {
					continue
				}
				trayLog("内核已停止，退出托盘")
				systray.Quit()
				return
			}
		}
	}
}

func (t *tray) setRestoreNotice(message string) {
	t.restoreNotice = message
	t.renderRestoreNotice()
}

func (t *tray) renderRestoreNotice() {
	if t.mRestoreInfo != nil && t.restoreNotice != "" {
		message := trayDiagnostic(t.restoreNotice)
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

func (t *tray) showStopFailure(err error) {
	trayLog("内核未停止")
	t.setLocalizedInfo(func() string { return trayCopy("停止失败：", "Forwarding was not stopped: ") + trayReason(err) })
}

func stopPreparedAfterConfirmation(ctx context.Context, t *tray, confirm func(context.Context) (bool, error), prepare func(context.Context, *tray) (func() error, error)) (bool, error) {
	if prepare == nil {
		prepare = func(_ context.Context, t *tray) (func() error, error) {
			return func() error { return stopKernel(t) }, nil
		}
	}
	stop, err := prepare(ctx, t)
	if err != nil {
		return false, err
	}
	ok, err := confirm(ctx)
	if err != nil || !ok {
		return false, err
	}
	if err := stop(); err != nil {
		return false, err
	}
	return true, nil
}

func (t *tray) setIconTooltip(value string) {
	if t.iconTooltip != value {
		if t.writeIconTooltip != nil {
			t.writeIconTooltip(value)
		} else {
			systray.SetTooltip(value)
		}
		t.iconTooltip = value
	}
}

func (t *tray) runningSettings() localSettings {
	if t.keepAuthenticated && t.activeSettings.configPath != "" {
		return t.activeSettings
	}
	return t.settings
}

func (t *tray) updateSettings() localSettings {
	if t.keepAuthenticated {
		return t.activeSettings
	} // Never follow a newly staged data_dir for transactions.
	return t.settings
}

func (t *tray) reloadLocalSettings() {
	if t.keepAuthenticated {
		t.settings = readSettingsWith(t.settings.configPath, t.settings.adminOverride, false, false, os.ReadFile)
		return
	}
	fresh := loadSettings(t.settings.configPath, t.settings.adminOverride)
	t.settings = fresh
	if !t.keepAuthenticated {
		t.cli.base, t.cli.token = "http://"+fresh.adminAddr, fresh.token
	}
}

func shouldBootstrap(err error, allow bool) bool {
	return allow && err != nil && !isUnauthorizedError(err)
}

func (t *tray) refresh(allowBootstrap bool) {
	t.reloadLocalSettings()
	st, err := t.pollConnection()
	if shouldBootstrap(err, allowBootstrap) {
		if started, bootstrapErr := bootstrapKernel(t); bootstrapErr != nil {
			err = bootstrapErr
		} else if started {
			st, err = t.pollConnection()
		}
	} else if err == nil && allowBootstrap && runtime.GOOS == "windows" {
		trayLog("跳过内核启动：管理接口已连接")
	}
	t.connected = err == nil
	t.updateRestoreMenu(err != nil)
	registration := ""
	if t.mRegistration != nil {
		registration = registrationText(t)
	}
	if err == nil {
		t.bootstrapNotice = ""
	}
	t.setConnectionCopy(st, err, registration)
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

	s := readSettingsWith(expand(*configPath), *adminAddr, runtime.GOOS != "darwin", runtime.GOOS != "darwin", os.ReadFile)
	t := newTray(s)

	if *once {
		if configureTrayOnce != nil {
			configureTrayOnce(t)
		}
		st, err := t.pollOnce()
		if err != nil {
			if s.tokenErr != nil {
				fmt.Fprintln(os.Stderr, s.tokenErr)
			}
			fmt.Fprintln(os.Stderr, "未连接:", err)
			if t.keepAuthenticated && t.settings.configErr == nil {
				fmt.Fprintln(os.Stderr, darwinColdPortHelp)
			}
			os.Exit(1)
		}
		fmt.Printf("Linkgate · %s  运行 %s\n", st.Version, formatUptime(st.UptimeSec))
		for _, g := range st.Groups {
			fmt.Println(groupSummary(g))
		}
		return
	}

	if runtime.GOOS == "windows" {
		// Register before the native message loop starts; leave right-click alone.
		systray.SetOnTapped(func() { t.panelTap.click(time.Now()) })
	}
	if !runInstalledTray(t) {
		systray.Run(t.onReady, func() {})
	}
}
