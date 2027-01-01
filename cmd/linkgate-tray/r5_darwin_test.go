//go:build darwin

package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDarwinSameGenerationManagementMove(t *testing.T) {
	for _, caseName := range []string{"old healthy", "new verified", "foreign listener", "wrong cookie", "wrong active address"} {
		t.Run(caseName, func(t *testing.T) {
			config := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(config, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			const old, newAddr, secret = "127.0.0.1:18766", "127.0.0.1:18767", "original-fixture-token"
			contacts, authenticated := 0, 0
			transport := func(time.Duration) *http.Client {
				return &http.Client{Transport: fakeHTTP(func(r *http.Request) (*http.Response, error) {
					switch r.URL.Host {
					case old:
						if caseName != "old healthy" {
							return nil, errors.New("the old listener was closed")
						}
					case newAddr:
						contacts++
						if caseName == "foreign listener" {
							return nil, errors.New("stream not owned")
						}
					default:
						t.Fatal(r.URL.Host)
					}
					headers := http.Header{}
					body := ""
					if r.Method == http.MethodHead && r.URL.Path == "/__linkgate/ui" {
						if r.Header.Get("X-Linkgate-Token") != "" {
							t.Fatal("sent token before verification")
						}
						witness := secret
						if caseName == "wrong cookie" {
							witness = "unrelated-fixture-token"
						}
						headers.Add("Set-Cookie", (&http.Cookie{Name: "linkgate_token_18767", Value: witness, Path: "/__linkgate/", HttpOnly: true}).String())
					} else {
						if r.Header.Get("X-Linkgate-Token") != secret {
							t.Fatal("did not use original credential")
						}
						if r.URL.Host == newAddr {
							authenticated++
						}
						switch r.URL.Path {
						case "/__linkgate/v1/status":
							body = fmt.Sprintf(`{"config_path":%q}`, config)
						case "/__linkgate/v1/settings":
							listen := newAddr
							if caseName == "wrong active address" {
								listen = old
							}
							body = fmt.Sprintf(`{"active_settings":{"admin":{"listen":%q}}}`, listen)
						default:
							t.Fatal(r.URL.Path)
						}
					}
					return &http.Response{StatusCode: 200, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
				})}
			}
			t1 := &tray{keepAuthenticated: true, settings: localSettings{configPath: config, adminAddr: newAddr, token: "wrong-on-disk", dataDir: "staged"}, activeGeneration: "same", activeSettings: localSettings{configPath: config, adminAddr: old, token: secret, dataDir: "original"}, cli: &client{base: "http://" + old, token: secret, http: transport(time.Second), transport: transport}, migrateConnection: migrateDarwinConnection}
			_, err := t1.pollConnection()
			switch caseName {
			case "old healthy":
				if err != nil || contacts != 0 || t1.activeSettings.adminAddr != old {
					t.Fatal(err, contacts)
				}
			case "new verified":
				if err != nil || t1.activeSettings.adminAddr != newAddr || authenticated != 2 {
					t.Fatal(err, authenticated)
				}
			case "foreign listener", "wrong cookie":
				if err == nil || authenticated != 0 || t1.activeSettings.adminAddr != old {
					t.Fatal(err, authenticated)
				}
			default:
				if err == nil || t1.activeSettings.adminAddr != old {
					t.Fatal("unverified active address promoted")
				}
			}
			if t1.activeGeneration != "same" || t1.cli.token != secret || t1.activeSettings.dataDir != "original" {
				t.Fatal("migration replaced active credential or identity")
			}
		})
	}
}

func TestDarwinColdRegistrationDoesNotBootstrapUnknownOldInstance(t *testing.T) {
	f := newDarwinBootstrapFixture(t, true)
	f.loaded = false
	f.tray.settings.adminListen, f.tray.settings.adminAddr = "127.0.0.1:18767", "127.0.0.1:18767"
	row := func() *trayMenuRow { return &trayMenuRow{menuRow: newMenuRow(new(fakeNativeMenu), "", "")} }
	f.tray.mInfo, f.tray.mServices, f.tray.mRetry, f.tray.mPanel, f.tray.mReload = row(), row(), row(), row(), row()
	f.tray.writeIconTooltip = func(string) {}
	original := trayEnglish.Load()
	t.Cleanup(func() { trayEnglish.Store(original) })

	for i, tc := range []struct {
		english bool
		want    string
	}{
		{false, "未连接：后台未运行。请从「应用程序」重新打开 Linkgate 并确认启动。"},
		{true, "Disconnected: Service isn’t running. Reopen Linkgate from Applications and confirm."},
	} {
		started, err := f.ensure()
		if started || err == nil || len(f.calls) != 0 {
			t.Fatal(started, err, f.calls)
		}
		trayEnglish.Store(tc.english)
		if i == 0 {
			f.tray.setConnectionCopy(nil, err, "")
		} else {
			f.tray.redrawConnectionCopy() // Switching languages redraws the same status.
		}
		if info := f.tray.mInfo; info.title != truncate(tc.want, 60) || info.tooltip != tc.want || f.tray.iconTooltip != tc.want {
			t.Fatalf("English=%v: title %q, menu tooltip %q, icon tooltip %q", tc.english, info.title, info.tooltip, f.tray.iconTooltip)
		}
	}
}

func TestDarwinLocalhostNormalizationStaysOnDarwin(t *testing.T) {
	t.Setenv("LINKGATE_ADMIN", "")
	s := readSettingsWith("fixture", "", false, false, func(string) ([]byte, error) { return []byte("admin:\n  listen: localhost:18766\n"), nil })
	if s.adminAddr != "127.0.0.1:18766" || s.adminListen != "localhost:18766" {
		t.Fatal(s)
	}
}
