//go:build darwin || windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindowsBootstrapDecision(t *testing.T) {
	dir := t.TempDir()
	actualExe := filepath.Join(dir, "linkgate.exe")
	if err := os.WriteFile(actualExe, []byte("test only"), 0600); err != nil {
		t.Fatal(err)
	}
	const admin = "127.0.0.1:8766"
	config := filepath.Join(dir, "测试 config.yaml")
	for _, tt := range []struct {
		name    string
		port    bool
		portErr error
		missing bool
		wantErr string
	}{
		{name: "occupied", wantErr: "已被占用"},
		{name: "free", port: true},
		{name: "no sibling kernel", port: true, missing: true, wantErr: "找不到"},
		{name: "unknown port", portErr: errors.New("invalid address"), wantErr: "无法确认"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			started, err := tryWindowsBootstrap(localSettings{configPath: config, adminListen: admin}, windowsBootOps{
				portFree: func(addr string) (bool, error) {
					calls = append(calls, "port")
					if addr != admin {
						t.Fatal("did not check configured management port")
					}
					return tt.port, tt.portErr
				},
				locateExe: func() (string, error) {
					calls = append(calls, "exe")
					return filepath.Join(dir, "linkgate-tray.exe"), nil
				},
				stat: func(path string) (os.FileInfo, error) {
					calls = append(calls, "stat")
					if tt.missing {
						return nil, os.ErrNotExist
					}
					return os.Stat(path)
				},
				start: func(kernel, path string) error {
					calls = append(calls, "start")
					if kernel != actualExe || path != config {
						t.Fatalf("wrong kernel or config: %q %q", kernel, path)
					}
					return nil
				},
			})
			want := "port"
			if tt.port {
				want += ",exe,stat"
				if !tt.missing {
					want += ",start"
				}
			}
			if strings.Join(calls, ",") != want || started != (tt.wantErr == "") || (err == nil) != (tt.wantErr == "") || err != nil && !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("calls=%v started=%t err=%v", calls, started, err)
			}
		})
	}
}

func TestTrayLogTruncatesAtOneMegabyte(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "tray.log")
	log := newTrayFileLogger(path)
	log("first decision")
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "first decision") {
		t.Fatalf("file logger did not create a log: %v %q", err, data)
	}
	if err := os.Truncate(path, trayLogMaxSize); err != nil {
		t.Fatal(err)
	}
	log("second decision")
	data, err = os.ReadFile(path)
	if err != nil || len(data) > 1024 || !strings.Contains(string(data), "second decision") || strings.Contains(string(data), "first decision") {
		t.Fatalf("file logger did not truncate: %v, %d bytes", err, len(data))
	}
}
