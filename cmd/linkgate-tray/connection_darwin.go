//go:build darwin

package main

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"linkgate/internal/app"
	"linkgate/internal/launchd"
)

type darwinAdminIdentity struct {
	process app.UpdateProcessIdentity
}

type darwinAdminOps struct {
	identify  func(context.Context) (darwinAdminIdentity, error)
	transport func(darwinAdminIdentity, time.Duration) *http.Client
}

func productionDarwinAdminIdentity(ctx context.Context, config string) (darwinAdminIdentity, error) {
	executable, err := os.Executable()
	if err != nil {
		return darwinAdminIdentity{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return darwinAdminIdentity{}, err
	}
	cmd := func(name string, args ...string) ([]byte, error) { return darwinUpdateCommand(ctx, name, args...) }
	return identifyDarwinAdmin(executable, config, home, func(label string) (launchd.Job, bool, error) {
		if err := launchd.CheckGUI(cmd); err != nil {
			return launchd.Job{}, false, err
		}
		return launchd.ReadJob(cmd, "gui/"+strconv.Itoa(os.Getuid())+"/"+label)
	}, darwinUpdateProcess)
}

func init() {
	configureTrayConnection = func(t *tray) {
		t.keepAuthenticated = true
		t.migrateConnection = migrateDarwinConnection
		ops := darwinAdminOps{
			identify: func(ctx context.Context) (darwinAdminIdentity, error) {
				return productionDarwinAdminIdentity(ctx, t.settings.configPath)
			},
			transport: func(id darwinAdminIdentity, timeout time.Duration) *http.Client { return darwinPeerHTTP(id, timeout) },
		}
		t.prepareCandidate = func(ctx context.Context, s localSettings, prior string) (localSettings, string, func(time.Duration) *http.Client, error) {
			return prepareDarwinCandidate(ctx, s, prior, ops)
		}
	}
	registrationText = darwinRegistrationText
	verifyPanelTarget = func(t *tray) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		id, err := productionDarwinAdminIdentity(ctx, t.activeSettings.configPath)
		if err != nil || id.process.Instance != t.activeGeneration {
			return errors.New("后台内核已变化，请先重试连接")
		}
		return verifyDarwinListener(t.cli.base, id, darwinUpdateProcess, func(name string, args ...string) ([]byte, error) { return darwinUpdateCommand(ctx, name, args...) })
	}
}

// Pin the exact connected TCP stream before sending any HTTP bytes. A new
// listener on the same port cannot take over an already connected stream.
func darwinPeerHTTP(id darwinAdminIdentity, timeout time.Duration) *http.Client {
	transport := &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		endpoint, port, err := darwinLoopbackEndpoint("http://" + addr)
		if err != nil || endpoint != addr {
			return nil, errors.New("未核实管理连接目标")
		}
		cmd := func(name string, args ...string) ([]byte, error) { return darwinUpdateCommand(ctx, name, args...) }
		if err := verifyDarwinListener("http://"+endpoint, id, darwinUpdateProcess, cmd); err != nil {
			return nil, err
		}
		conn, err := (&net.Dialer{}).DialContext(ctx, network, endpoint)
		if err != nil {
			return nil, err
		}
		if err := verifyDarwinStream(id, conn.RemoteAddr().String(), conn.LocalAddr().String(), port, darwinUpdateProcess, cmd); err != nil {
			conn.Close()
			return nil, err
		}
		return conn, nil
	}}
	return &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func verifyDarwinStream(id darwinAdminIdentity, remote, local, port string, process func(int, string) (app.UpdateProcessIdentity, error), command launchd.Command) error {
	out, err := command("/usr/sbin/lsof", "-nP", "-a", "-p", strconv.Itoa(id.process.PID), "-iTCP:"+port, "-sTCP:ESTABLISHED", "-Fpn")
	bad := errors.New("管理连接对端未核实，未发送令牌")
	if err != nil {
		return bad
	}
	pid := "p" + strconv.Itoa(id.process.PID)
	found, owned := false, false
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "p") {
			owned = line == pid
			if !owned {
				return bad
			}
		}
		if owned && line == "n"+remote+"->"+local {
			found = true
		}
	}
	current, err := process(id.process.PID, id.process.Executable)
	if !found || err != nil || current != id.process {
		return bad
	}
	return nil
}

func darwinLoopbackEndpoint(base string) (string, string, error) {
	endpoint, ok := strings.CutPrefix(base, "http://")
	host, port, err := net.SplitHostPort(endpoint)
	n, numberErr := strconv.Atoi(port)
	if strings.EqualFold(host, "localhost") {
		host = "127.0.0.1"
	}
	ip := net.ParseIP(host)
	if !ok || err != nil || numberErr != nil || n < 1 || n > 65535 || ip == nil || !ip.IsLoopback() {
		return "", "", errors.New("管理接口必须使用回环地址")
	}
	return net.JoinHostPort(ip.String(), strconv.Itoa(n)), strconv.Itoa(n), nil
}

func normalizeDarwinAdmin(addr string) (string, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "", err
	}
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	endpoint, _, err := darwinLoopbackEndpoint("http://" + net.JoinHostPort(host, port))
	return endpoint, err
}

func identifyDarwinAdmin(executable, config, home string, query func(string) (launchd.Job, bool, error), process func(int, string) (app.UpdateProcessIdentity, error)) (darwinAdminIdentity, error) {
	unknown := errors.New("管理端口不是本托盘对应的内核，未发送令牌")
	executable, err := filepath.EvalSymlinks(executable)
	if err != nil || home == "" {
		return darwinAdminIdentity{}, unknown
	}
	config, err = filepath.EvalSymlinks(config)
	if err != nil {
		return darwinAdminIdentity{}, unknown
	}
	expected := bundledKernel(executable)
	if expected != "" {
		if !stableDarwinBundle(expected, home) {
			return darwinAdminIdentity{}, unknown
		}
	} else {
		dir := filepath.Dir(executable)
		if filepath.Base(executable) != "linkgate-tray" || filepath.Base(dir) != "bin" || config != filepath.Join(filepath.Dir(dir), "config.yaml") {
			return darwinAdminIdentity{}, unknown
		}
		expected = filepath.Join(dir, "linkgate")
	}
	// Require the literal sibling binary; a symlink must not turn this proof into
	// an authorization for an unrelated installation.
	if resolved, err := filepath.EvalSymlinks(expected); err != nil || resolved != expected {
		return darwinAdminIdentity{}, unknown
	}
	job, loaded, err := query(darwinLaunchdLabel)
	if err != nil {
		return darwinAdminIdentity{}, err
	}
	dir := darwinLaunchagentsDir
	if dir == "" {
		dir = filepath.Join(home, "Library", "LaunchAgents")
	}
	if !loaded || job.PID <= 0 || job.Program != expected || !slices.Equal(job.Arguments, []string{expected, "-config", config}) ||
		job.Path != filepath.Join(dir, darwinLaunchdLabel+".plist") ||
		(job.Environment["HOME"] != "" && job.Environment["HOME"] != home) || (job.Environment["LINKGATE_CONFIG"] != "" && job.Environment["LINKGATE_CONFIG"] != config) ||
		job.Environment["LINKGATE_ADMIN"] != "" || job.Environment["LINKGATE_TOKEN"] != "" {
		return darwinAdminIdentity{}, unknown
	}
	p, err := process(job.PID, expected)
	if err != nil {
		return darwinAdminIdentity{}, unknown
	}
	if p.Instance == "" || p.PID != job.PID || p.Executable != expected {
		return darwinAdminIdentity{}, unknown
	}
	return darwinAdminIdentity{process: p}, nil
}

func verifyDarwinListener(base string, id darwinAdminIdentity, process func(int, string) (app.UpdateProcessIdentity, error), command launchd.Command) error {
	endpoint, port, err := darwinLoopbackEndpoint(base)
	if err != nil {
		return err
	}
	out, err := command("/usr/sbin/lsof", "-nP", "-a", "-iTCP:"+port, "-sTCP:LISTEN", "-Fpn")
	if err != nil || !darwinUpdateListenerOwned(out, id.process.PID, endpoint, port) {
		return errors.New("管理端口不是已核验内核唯一监听，未发送令牌")
	}
	current, err := process(id.process.PID, id.process.Executable)
	if err != nil || current != id.process {
		return errors.New("管理端口进程已变化，未发送令牌")
	}
	return nil
}

func prepareDarwinCandidate(ctx context.Context, saved localSettings, prior string, ops darwinAdminOps) (localSettings, string, func(time.Duration) *http.Client, error) {
	fail := func(err error) (localSettings, string, func(time.Duration) *http.Client, error) {
		return localSettings{}, "", nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	id, err := ops.identify(ctx)
	if err != nil {
		return fail(err)
	}
	if id.process.Instance == "" || id.process.Instance == prior {
		return fail(errors.New("内核进程代未变，未重新读取凭据"))
	}
	if saved.configErr != nil {
		return fail(saved.configErr)
	}
	if saved.adminDisabled {
		return fail(errors.New("管理接口已禁用"))
	}
	endpoint, err := normalizeDarwinAdmin(saved.adminAddr)
	if err != nil {
		return fail(err)
	}
	_, port, err := darwinLoopbackEndpoint("http://" + endpoint)
	if err != nil {
		return fail(err)
	}
	config, err := filepath.EvalSymlinks(saved.configPath)
	if err != nil {
		return fail(err)
	}
	base := "http://" + endpoint
	makeHTTP := func(timeout time.Duration) *http.Client { return ops.transport(id, timeout) }
	httpClient := makeHTTP(4 * time.Second)
	defer httpClient.CloseIdleConnections()
	token, err := darwinPanelToken(ctx, httpClient, base, port)
	if err != nil {
		return fail(err)
	}
	candidate := client{base: base, token: token, http: httpClient}
	// Learn the effective tuple only after status proves this is our config.
	if _, err := statusForConfig(&candidate, config); err != nil {
		return fail(err)
	}
	var settings struct {
		Active struct {
			DataDir string `json:"data_dir"`
			Admin   struct {
				Listen    string `json:"listen"`
				TokenFile string `json:"token_file"`
			} `json:"admin"`
		} `json:"active_settings"`
	}
	active := localSettings{configPath: config, adminAddr: endpoint, adminOverride: saved.adminOverride, token: token}
	if err := candidate.do(http.MethodGet, "/__linkgate/v1/settings", nil, &settings); err == nil {
		effective, err := normalizeDarwinAdmin(settings.Active.Admin.Listen)
		if err == nil && effective == endpoint && filepath.IsAbs(settings.Active.DataDir) {
			active.adminListen, active.dataDir = settings.Active.Admin.Listen, settings.Active.DataDir
			active.tokenFile = expand(settings.Active.Admin.TokenFile)
			if active.tokenFile == "" {
				active.tokenFile = filepath.Join(active.dataDir, "admin.token")
			}
		}
	}
	return active, id.process.Instance, makeHTTP, nil
}

// A full-YAML reload can move the management listener in the same process.
// Its old verified transport pins the exact generation. Before returning the
// old token to the new port, require the existing panel bootstrap to prove
// it already holds that token; a forwarding listener gets no credential.
func migrateDarwinConnection(t *tray) (*status, error) {
	if t.settings.configErr != nil || t.settings.adminDisabled || t.cli.transport == nil || t.cli.token == "" {
		return nil, errors.New("无可核验的管理端口迁移")
	}
	endpoint, err := normalizeDarwinAdmin(t.settings.adminAddr)
	if err != nil || "http://"+endpoint == t.cli.base {
		return nil, errors.New("无可核验的管理端口迁移")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	candidate := *t.cli
	candidate.base = "http://" + endpoint
	candidate.http = candidate.withTimeout(2 * time.Second)
	defer candidate.http.CloseIdleConnections()
	_, port, err := darwinLoopbackEndpoint(candidate.base)
	if err != nil {
		return nil, err
	}
	witness, err := darwinPanelToken(ctx, candidate.http, candidate.base, port)
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(candidate.token), []byte(witness)) != 1 {
		return nil, errors.New("新端口未证明持有生效令牌，未发送旧凭据")
	}
	st, err := statusForConfig(&candidate, t.activeSettings.configPath)
	if err != nil {
		return nil, err
	}
	var settings struct {
		Active struct {
			Admin struct {
				Listen string `json:"listen"`
			} `json:"admin"`
		} `json:"active_settings"`
	}
	if err := candidate.do(http.MethodGet, "/__linkgate/v1/settings", nil, &settings); err != nil {
		return nil, err
	}
	if live, err := normalizeDarwinAdmin(settings.Active.Admin.Listen); err != nil || live != endpoint {
		return nil, errors.New("新端口不是内核当前生效的管理地址")
	}
	t.activeSettings.adminAddr, t.activeSettings.adminListen = endpoint, settings.Active.Admin.Listen
	*t.cli = candidate
	return st, nil
}

func darwinPanelToken(ctx context.Context, httpClient *http.Client, base, port string) (string, error) {
	// Reuse c26's existing loopback-panel bootstrap, on this verified stream
	// only. Disk YAML is a locator, never an authority for credential paths.
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, base+"/__linkgate/ui", nil)
	if err != nil {
		return "", err
	}
	response, err := httpClient.Do(request)
	if err != nil {
		return "", err
	}
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", errors.New("内核未提供本机管理会话")
	}
	token := ""
	for _, cookie := range response.Cookies() {
		if cookie.Name == "linkgate_token_"+port && cookie.Path == "/__linkgate/" && cookie.HttpOnly && cookie.Domain == "" && len(cookie.Value) >= 16 {
			if token != "" {
				return "", errors.New("本机管理会话不唯一")
			}
			token = cookie.Value
		}
	}
	if token == "" {
		return "", errors.New("内核未提供可核验的本机管理会话")
	}
	return token, nil
}

func darwinRegistrationText(t *tray) string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "下次登录：登记未核实"
	}
	dir := darwinLaunchagentsDir
	if dir == "" {
		dir = filepath.Join(home, "Library", "LaunchAgents")
	}
	return inspectRegistrationText(filepath.Join(dir, darwinLaunchdLabel+".plist"), filepath.Dir(t.settings.configPath), os.ReadFile)
}

func inspectRegistrationText(plistPath, configDir string, read func(string) ([]byte, error)) string {
	_, err := read(plistPath)
	if errors.Is(err, os.ErrNotExist) {
		marker, err := read(filepath.Join(configDir, "."+darwinLaunchdLabel+".install-state"))
		if err == nil && strings.TrimSpace(string(marker)) == "uninstalled" {
			return "下次登录：已卸载（保留配置）"
		}
		return "下次登录：未找到登记"
	}
	if err != nil {
		return "下次登录：登记未核实"
	}
	return "下次登录：有登记文件（归属与启用状态未核实）"
}
