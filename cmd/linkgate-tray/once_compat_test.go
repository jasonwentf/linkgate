//go:build darwin || windows

package main

import (
	"errors"
	"io"
	"net/http"
	"runtime"
	"strings"
	"testing"
)

func TestLegacyOnceStillRequestsStatusDespiteConfigError(t *testing.T) {
	called := false
	v := &tray{settings: localSettings{configErr: errors.New("config unavailable")}, cli: &client{base: "http://localhost:8766", token: "fixture", http: &http.Client{Transport: fakeHTTP(func(r *http.Request) (*http.Response, error) {
		called = true
		if r.URL.Host != "localhost:8766" || r.Header.Get("X-Linkgate-Token") != "fixture" {
			t.Fatal("legacy once changed target or token")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"version":"fixture"}`))}, nil
	})}}}
	if st, err := v.pollOnce(); err != nil || !called || st.Version != "fixture" {
		t.Fatal(called, err)
	}
}

func TestWindowsSettingsPreserveLocalhost(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows policy")
	}
	t.Setenv("LINKGATE_ADMIN", "")
	s := readSettingsWith("fixture", "", false, false, func(string) ([]byte, error) { return []byte("admin:\n  listen: localhost:18766\n"), nil })
	if s.adminAddr != "localhost:18766" {
		t.Fatal(s.adminAddr)
	}
}
