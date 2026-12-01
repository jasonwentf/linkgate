package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"linkgate/internal/app"
)

func TestWindowsInstallHealthWithGeneratedConfig(t *testing.T) {
	var home = t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	configPath := filepath.Join(home, "测试目录", "config with spaces.yaml")
	if err := writeExample(configPath); err != nil {
		t.Fatal(err)
	}
	cfg, err := app.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Admin.TokenFile != "" {
		t.Fatal("fixture must use the default token path")
	}
	store := app.NewStore(cfg, app.Thresholds{})
	admin := app.NewAdminServer(cfg, nil, store, app.NewEventLog(16), configPath, nil)
	server := httptest.NewServer(admin.Handler())
	defer server.Close()
	probeConfig := *cfg
	probeConfig.Admin.Listen = server.Listener.Addr().String()
	if err := probeWindowsKernel(context.Background(), &probeConfig, configPath, ""); err != nil {
		t.Fatalf("running kernel with the generated config must pass the authenticated installer probe: %v", err)
	}
}

func TestWindowsInstallStopsFailedChild(t *testing.T) {
	const childEnv = "LINKGATE_TEST_INSTALL_CLEANUP_CHILD"
	if os.Getenv(childEnv) == "1" {
		time.Sleep(30 * time.Second)
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(executable, "-test.run=^TestWindowsInstallStopsFailedChild$")
	child.Env = append(os.Environ(), childEnv+"=1")
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill() }()
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- child.Wait()
	}()
	startupFailure := errors.New("test startup failure")
	err = stopFailedWindowsInstallChild(child.Process, done, startupFailure)
	if !errors.Is(err, startupFailure) || !strings.Contains(err.Error(), "已停止本次启动的内核") {
		t.Fatalf("expected original error and confirmed child cleanup, got %v", err)
	}
}

func TestWindowsInstallHealthDiagnostics(t *testing.T) {
	config := filepath.Join(t.TempDir(), "测试", "config with spaces.yaml")
	tokenDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tokenDir, "token"), []byte("test-only-token"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, token, body, want string
		code                    int
	}{
		{name: "same config and child working directory", token: "token", code: 200, body: fmt.Sprintf(`{"config_path":%q}`, config)},
		{name: "token missing", token: "absent", want: "token_read_failed source=explicit reason=not_found"},
		{name: "authentication refused", token: "token", code: 401, want: "http_status=401 token_source=explicit"},
		{name: "invalid JSON", token: "token", code: 200, body: `{`, want: "status_json_invalid"},
		{name: "missing config path", token: "token", code: 200, body: `{}`, want: "config_path_missing"},
		{name: "wrong config path", token: "token", code: 200, body: fmt.Sprintf(`{"config_path":%q}`, config+".other"), want: "config_path_mismatch reported_absolute=true"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := app.Default()
			cfg.Admin.TokenFile = tc.token
			if tc.code != 0 {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Header.Get("X-Linkgate-Token") != "test-only-token" {
						t.Error("test token not sent")
					}
					w.WriteHeader(tc.code)
					_, _ = fmt.Fprint(w, tc.body)
				}))
				defer server.Close()
				cfg.Admin.Listen = server.Listener.Addr().String()
			}
			err := probeWindowsKernel(context.Background(), cfg, config, tokenDir)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || err.Error() != tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
			if err != nil && (strings.Contains(err.Error(), config) || strings.Contains(err.Error(), "test-only-token")) {
				t.Fatal("diagnostic exposed private values")
			}
		})
	}
}
