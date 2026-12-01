package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"linkgate/internal/app"
)

func windowsAdminURL(cfg *app.Config) string {
	address := cfg.Admin.Listen
	host, port, err := net.SplitHostPort(address)
	if err == nil && (host == "" || host == "0.0.0.0" || host == "::") {
		address = net.JoinHostPort("127.0.0.1", port)
		if host == "::" {
			address = net.JoinHostPort("::1", port)
		}
	}
	return "http://" + address
}

// Failures are safe to include in installer logs: no token, response body, URL or user path.
func probeWindowsKernel(ctx context.Context, cfg *app.Config, configPath, kernelDir string) error {
	if cfg.Admin.Disabled {
		return errors.New("admin_disabled")
	}
	path, source := cfg.Admin.TokenFile, "explicit"
	if path == "" {
		// Match the kernel's loadOrCreateToken default when token_file is omitted.
		path, source = filepath.Join(app.ExpandPath(cfg.DataDir), "admin.token"), "data_dir"
	}
	path = app.ExpandPath(path)
	if kernelDir != "" && filepath.IsLocal(path) {
		path = filepath.Join(kernelDir, path)
	}
	token, err := os.ReadFile(path)
	if err != nil {
		kind := "io_error"
		switch {
		case errors.Is(err, os.ErrNotExist):
			kind = "not_found"
		case errors.Is(err, os.ErrPermission):
			kind = "permission_denied"
		}
		return fmt.Errorf("token_read_failed source=%s reason=%s", source, kind)
	}
	value := strings.TrimSpace(string(token))
	if value == "" {
		return fmt.Errorf("token_empty source=%s", source)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, windowsAdminURL(cfg)+"/__linkgate/v1/status", nil)
	if err != nil {
		return errors.New("http_request_invalid")
	}
	request.Header.Set("X-Linkgate-Token", value)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Timeout: 2 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		var networkErr net.Error
		var networkOp *net.OpError
		switch {
		case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &networkErr) && networkErr.Timeout()):
			return errors.New("http_timeout")
		case errors.As(err, &networkOp) && networkOp.Op == "dial":
			return errors.New("http_connection_failed")
		default:
			return errors.New("http_transport_failed")
		}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("http_status=%d token_source=%s", response.StatusCode, source)
	}
	var status struct {
		ConfigPath string `json:"config_path"`
	}
	if err := json.NewDecoder(response.Body).Decode(&status); err != nil {
		return errors.New("status_json_invalid")
	}
	reported := app.ExpandPath(status.ConfigPath)
	if reported == "" {
		return errors.New("config_path_missing")
	}
	if !sameWindowsPath(reported, configPath) {
		return fmt.Errorf("config_path_mismatch reported_absolute=%t", filepath.IsAbs(reported))
	}
	return nil
}

func stopFailedWindowsInstallChild(child *os.Process, done <-chan error, failure error) error {
	select {
	case <-done:
		return fmt.Errorf("%w；本次启动的内核已退出", failure)
	default:
	}
	// Use the retained child handle, never a PID lookup or a name-based kill.
	if err := child.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		select {
		case <-done:
			return fmt.Errorf("%w；本次启动的内核已退出", failure)
		default:
			return fmt.Errorf("%w；未能停止本次启动的内核（PID %d），它可能仍在运行: %w", failure, child.Pid, err)
		}
	}
	select {
	case <-done:
		return fmt.Errorf("%w；已停止本次启动的内核", failure)
	case <-time.After(5 * time.Second):
		return fmt.Errorf("%w；未能确认本次启动的内核（PID %d）已退出", failure, child.Pid)
	}
}
