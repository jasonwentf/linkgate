//go:build darwin

package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"linkgate/internal/app"
)

func TestTrayLanguagePreference(t *testing.T) {
	cases := []struct {
		preference string
		languages  []string
		want       trayLanguage
	}{
		{"", []string{"zh-Hans-CN", "en"}, trayLanguageChinese},
		{"", []string{"en-GB", "zh-CN"}, trayLanguageEnglish},
		{"system", []string{"fr-FR", "zh_CN", "en"}, trayLanguageChinese},
		{"system", []string{"zh-Hant-TW", "en-GB", "zh-Hans"}, trayLanguageEnglish},
		{"system", []string{"zh-TW"}, trayLanguageEnglish},
		{"system", []string{"ja-JP"}, trayLanguageEnglish},
		{"invalid", []string{"zh-SG"}, trayLanguageChinese},
		{"en", []string{"zh-CN"}, trayLanguageEnglish},
		{"zh-Hans", nil, trayLanguageChinese},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprint(tc.preference, tc.languages), func(t *testing.T) {
			pref := newTrayLanguagePreference(trayLanguageStore{
				load: func() string { return tc.preference },
				save: func(value string) { t.Fatalf("startup wrote unexpected preference: %s", value) },
				preferred: func() []string {
					if tc.preference == "en" || tc.preference == "zh-Hans" {
						t.Fatal("explicit preference read system language")
					}
					return tc.languages
				},
			})
			if pref.effective != tc.want {
				t.Fatalf("effective language = %q, want %q", pref.effective, tc.want)
			}
		})
	}
}

type fakeMenuCheck struct {
	checked bool
	writes  int
}

func (m *fakeMenuCheck) Checked() bool { return m.checked }
func (m *fakeMenuCheck) Check()        { m.checked = true; m.writes++ }
func (m *fakeMenuCheck) Uncheck()      { m.checked = false; m.writes++ }

func TestTrayLanguageSwitchRedrawsCachedMenu(t *testing.T) {
	original := trayEnglish.Load()
	t.Cleanup(func() { trayEnglish.Store(original) })
	stored := ""
	preferred := []string{"zh-Hans"}
	var writes []string
	store := trayLanguageStore{
		load:      func() string { return stored },
		save:      func(value string) { writes = append(writes, value); stored = value },
		preferred: func() []string { return preferred },
	}
	row := func() *trayMenuRow { return &trayMenuRow{menuRow: newMenuRow(new(fakeNativeMenu), "", "")} }
	tt := &tray{
		language: &trayLanguageMenu{preference: newTrayLanguagePreference(store), root: row()},
		mInfo:    row(), mRegistration: row(), mServices: row(), mGroups: []*trayMenuRow{row()},
		mRetry: row(), mPanel: row(), mReload: row(), mRestoreInfo: row(),
		mUpdate: row(), mUpdateInfo: row(), mUpdateNote: row(), mUpdateAction: row(), mRelease: row(),
		writeIconTooltip: func(string) {},
	}
	checks := make([]*fakeMenuCheck, len(trayLanguageOptions))
	for i := range tt.language.options {
		checks[i] = &fakeMenuCheck{checked: i == 0}
		tt.language.options[i] = trayLanguageOption{row(), checks[i]}
	}
	assertChecked := func(index int) {
		t.Helper()
		for i, check := range checks {
			if check.checked != (i == index) {
				t.Fatalf("option %d selection = %v, wanted only %d checked", i, check.checked, index)
			}
		}
	}
	g := group{Name: "我的服务", Active: "正常", Upstreams: []upstream{{Name: "正常", Status: "healthy", Enabled: true, LastProbeLatency: 12}}}
	tt.serviceRows = map[string]*trayMenuRow{g.Name: row()}
	tt.language.publish()
	tt.connected = true
	st := &status{Version: "v0.4.42", ConfigPath: "/fixture/未核实/config.yaml", PendingRestart: []string{"admin.listen"}, Groups: []group{g}}
	tt.setConnectionCopy(st, nil, "下次登录：未找到登记")
	tt.setRestoreNotice("恢复成功：后台服务已恢复")
	tt.lastUpdate = trayUpdateMenu{status: trayUpdateStatus{Download: &app.UpdateDownloadStatus{State: "downloading", Total: 4 << 20, Received: 1 << 20}}, action: "cancel", label: "取消下载"}
	tt.renderUpdate(tt.lastUpdate)
	tt.updateLanguage(trayLanguageEnglish)
	assertChecked(2)
	if tt.language.root.title != "Language" || tt.language.options[0].title != "Follow System" || tt.language.options[1].title != "简体中文" || tt.language.options[2].title != "English" {
		t.Fatal("language labels did not switch or stopped using their own language")
	}
	if tt.mInfo.title != "Background service · v0.4.42 · Settings pending restart" || tt.mInfo.tooltip != st.ConfigPath || tt.mRegistration.title != "Next sign-in: registration not found" {
		t.Fatalf("pending/registration/path: %q / %q / %q", tt.mInfo.title, tt.mRegistration.title, tt.mInfo.tooltip)
	}
	if tt.mGroups[0].title != "我的服务 · 正常 Healthy 12ms" || tt.serviceRows[g.Name].tooltip != "正常 Healthy" || !strings.Contains(tt.iconTooltip, "1 service · 1 healthy") {
		t.Fatalf("services: %q / %q / %q", tt.mGroups[0].title, tt.serviceRows[g.Name].tooltip, tt.iconTooltip)
	}
	if tt.mRestoreInfo.title != "The background service was restored" || tt.mUpdateAction.title != "Cancel Download" || tt.mUpdateInfo.title != "Downloading · 25% (1.0 / 4.0 MiB)" {
		t.Fatalf("restore/update: %q / %q / %q", tt.mRestoreInfo.title, tt.mUpdateAction.title, tt.mUpdateInfo.title)
	}
	if reopened := newTrayLanguagePreference(store); reopened.selection != trayLanguageEnglish || reopened.effective != trayLanguageEnglish {
		t.Fatal("explicit selection was not loaded on restart")
	}
	tt.setLocalizedInfo(func() string { return trayCopy("配置已重新加载", "Configuration reloaded") })
	tt.updateLanguage(trayLanguageChinese)
	assertChecked(1)
	if tt.mInfo.title != "配置已重新加载" || tt.mGroups[0].title != "我的服务 · 正常 正常 12ms" || tt.mUpdateAction.title != "取消下载" {
		t.Fatalf("menu did not rerender existing operation and service: %q / %q / %q", tt.mInfo.title, tt.mGroups[0].title, tt.mUpdateAction.title)
	}
	tt.updateLanguage(trayLanguageSystem)
	assertChecked(0)
	if reopened := newTrayLanguagePreference(store); reopened.selection != trayLanguageSystem || reopened.effective != trayLanguageChinese {
		t.Fatal("system selection was not loaded on restart")
	}
	tt.updateLanguage(trayLanguageSystem) // unchanged selection should not write
	preferred = []string{"en-US"}
	tt.updateLanguage("")
	assertChecked(0)
	if tt.mInfo.title != "Configuration reloaded" || !reflect.DeepEqual(writes, []string{"en", "zh-Hans", "system"}) {
		t.Fatalf("automatic update: %q, writes=%v", tt.mInfo.title, writes)
	}
	if checks[0].writes != 2 || checks[1].writes != 2 || checks[2].writes != 2 {
		t.Fatalf("unnecessary native check writes: %v", checks)
	}
}

func TestTrayReasonsAndDialogCopy(t *testing.T) {
	original := trayEnglish.Load()
	t.Cleanup(func() { trayEnglish.Store(original) })
	trayEnglish.Store(true)
	cases := []struct {
		err  error
		want string
	}{
		{errors.New("HTTP 401: opaque-backend-detail"), "Management port or token does not match"},
		{fmt.Errorf("dial synthetic port: %w", syscall.ECONNREFUSED), "The background service is not running"},
		{context.DeadlineExceeded, "The request timed out"},
		{errors.New("管理接口已禁用"), "The management interface is disabled"},
		{errors.New("管理端口不是本托盘对应的内核，未发送令牌"), "The management port does not belong to this menu bar app’s service; no token was sent"},
		{&url.Error{Op: "Get", URL: "http://localhost/原始路径", Err: errors.New("管理连接对端未核实，未发送令牌")}, `Get "http://localhost/原始路径": The management connection peer could not be verified; no token was sent`},
		{errors.New("已卸载；如需重装，请在终端运行：'/fixture/未核实/linkgate' -install"), "Uninstalled. To reinstall, run in Terminal: '/fixture/未核实/linkgate' -install"},
		{errors.New("Opaque backend content: 用户路径/内核未运行.yaml"), "Opaque backend content: 用户路径/内核未运行.yaml"},
	}
	for _, tc := range cases {
		if got := trayConnectionReason(tc.err); got != tc.want {
			t.Errorf("%v: got %q, want %q", tc.err, got, tc.want)
		}
	}
	stop := darwinStopCopy()
	if stop.cancel != "Cancel" || stop.confirm != "Stop Forwarding" || !strings.Contains(stop.body, "does not uninstall") {
		t.Fatalf("English stop dialog: %#v", stop)
	}
	for failure, word := range map[panelOpenFailure]string{panelBackendUnavailable: "Retry Connection", panelBrowserUnavailable: "default browser", panelUpdateInProgress: "updating or restoring"} {
		copy := darwinPanelWarningCopy(failure)
		if copy.title != "Couldn’t Open the Linkgate Panel" || copy.confirm != "OK" || !strings.Contains(copy.body, word) {
			t.Errorf("failure %v: %#v", failure, copy)
		}
	}
	if copy := darwinUpdateDialogCopy("0.4.42", 3); copy.cancel != "Cancel" || copy.confirm != "Install Update" || !strings.Contains(copy.body, "v0.4.42") || !strings.Contains(copy.body, "3 requests") {
		t.Fatalf("English update dialog: %#v", copy)
	}
	trayEnglish.Store(false)
	if stop := darwinStopCopy(); stop.cancel != "取消" || stop.confirm != "停止转发" || !strings.Contains(stop.title, "停止转发") {
		t.Fatalf("Chinese stop dialog: %#v", stop)
	}
	if copy := darwinPanelWarningCopy(panelBackendUnavailable); copy.confirm != "好" || !strings.Contains(copy.body, "重试连接") {
		t.Fatalf("Chinese startup dialog: %#v", copy)
	}
}
