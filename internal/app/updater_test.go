package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const updateTestPath = "/__linkgate/v1/update/"

func updateTestAdmin(t *testing.T, current string) *AdminServer {
	t.Helper()
	a := NewAdminServer(&Config{DataDir: t.TempDir()}, nil, nil, NewEventLog(10), "", nil)
	a.SetVersion(current)
	return a
}

func updateTestStatus(t *testing.T, w *httptest.ResponseRecorder, code int) updateStatus {
	t.Helper()
	expectCode(t, w, code)
	var got updateStatus
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func updateTestWait(t *testing.T, a *AdminServer) updateStatus {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		got := updateTestStatus(t, adminRequest(a, http.MethodGet, updateTestPath+"status", ""), http.StatusOK)
		if got.State != "checking" {
			if got.CheckedAt == nil {
				t.Fatalf("missing checked_at: %+v", got)
			}
			return got
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("update check did not finish")
	return updateStatus{}
}

func updateTestMock(t *testing.T, a *AdminServer, handler http.HandlerFunc) *updateService {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	u := newUpdateService(a.version, a.events)
	u.endpoint = server.URL + "/repos/jasonwentf/linkgate/releases"
	u.client = server.Client()
	a.updater = u
	return u
}

func TestCompareUpdateVersion(t *testing.T) {
	for _, tc := range []struct {
		local, remote string
		want          int
	}{
		{"0.4.8-dev", "0.4.8", -1},
		{"0.4.8-dev", "0.4.7", 1},
		{"0.4.8", "0.4.8-dev", 1},
		{"0.4.8-rc1", "0.4.8", -1},
		{"0.4.8+local.1", "0.4.8", 0},
	} {
		t.Run(tc.local+"_vs_"+tc.remote, func(t *testing.T) {
			local := updateLocalVersion.FindStringSubmatch(tc.local)
			remote := updateLocalVersion.FindStringSubmatch(tc.remote)
			if got := compareUpdateVersion(local, remote); got != tc.want {
				t.Fatalf("comparison = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestUpdateReleaseSelection(t *testing.T) {
	ready, notReady := true, false
	for _, tc := range []struct {
		name, current, goos, arch, asset, wantState, message string
		wantAsset                                            *bool
	}{
		{name: "dev-to-same-stable", current: "0.10.0-dev", goos: "darwin", arch: "arm64", asset: "Linkgate-0.10.0.dmg", wantState: "available", wantAsset: &ready},
		{name: "dev-ahead", current: "0.10.1-dev", wantState: "uptodate", message: "当前版本高于最新正式版"},
		{name: "rc-to-same-stable", current: "0.10.0-rc1", goos: "windows", arch: "amd64", asset: "Linkgate-Setup-0.10.0-win64.exe", wantState: "available", wantAsset: &ready},
		{name: "staged-mac-asset", current: "0.9.0-rc2", goos: "darwin", arch: "arm64", asset: "Linkgate-0.10.0.dmg.sha256", wantState: "available", wantAsset: &notReady},
		{name: "linux-architecture-mismatch", current: "0.9.0", goos: "linux", arch: "arm64", asset: "linkgate_0.10.0_amd64.deb", wantState: "available", wantAsset: &notReady},
		{name: "linux-architecture-match", current: "v0.9.0", goos: "linux", arch: "arm64", asset: "linkgate_0.10.0_arm64.deb", wantState: "available", wantAsset: &ready},
		{name: "mac-universal-dmg", current: "0.9.0", goos: "darwin", arch: "amd64", asset: "Linkgate-0.10.0.dmg", wantState: "available", wantAsset: &ready},
		{name: "windows-unsupported-architecture", current: "0.9.0", goos: "windows", arch: "arm64", asset: "Linkgate-Setup-0.10.0-win64.exe", wantState: "available", wantAsset: &notReady},
		{name: "current-ahead", current: "0.11.0-rc1", wantState: "uptodate", message: "当前版本高于最新正式版"},
		{name: "build-metadata-ignored", current: "v0.10.0+local.1", wantState: "uptodate"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := updateTestAdmin(t, tc.current)
			u := updateTestMock(t, a, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.RequestURI() != "/repos/jasonwentf/linkgate/releases?per_page=100" || r.Header.Get("User-Agent") != "Linkgate/"+tc.current {
					t.Errorf("unexpected GitHub request: %s %s, UA %q", r.Method, r.URL, r.UserAgent())
				}
				if r.Header.Get("X-Linkgate-Token") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Error("admin credentials sent to release service")
				}
				// Exclude prerelease tags even if GitHub does not flag them.
				fmt.Fprintf(w, `[
					{"tag_name":"v0.10.0-rc6","published_at":"2026-12-02T12:00:00Z"},
					{"tag_name":"v0.99.0-dev"},
					{"tag_name":"v99.0.0","draft":true},
					{"tag_name":"v98.0.0","prerelease":true},
					{"tag_name":"v97.0"}, {"tag_name":"v96.0.0.1"}, {"tag_name":"v95.0.0+build"},
					{"tag_name":"v0.9.19","published_at":"2026-12-01T00:00:00Z"},
					{"tag_name":"v0.10.0","published_at":"2026-11-30T00:00:00Z","assets":[{"name":%q}],"html_url":"https://untrusted.invalid/"}
				]`, tc.asset)
			})
			u.goos, u.goarch = tc.goos, tc.arch
			updateTestStatus(t, adminRequest(a, http.MethodPost, updateTestPath+"check", ""), http.StatusAccepted)
			got := updateTestWait(t, a)
			if got.State != tc.wantState || got.Current != tc.current || got.Latest != "0.10.0" || got.Message != tc.message ||
				got.Error != nil || got.ReleaseURL != updateReleaseURL+"/tag/v0.10.0" || got.InstallMethod == "" {
				t.Fatalf("unexpected result: %+v", got)
			}
			if (tc.wantAsset == nil) != (got.AssetReady == nil) || tc.wantAsset != nil && *tc.wantAsset != *got.AssetReady {
				t.Fatalf("unexpected asset_ready in %+v", got)
			}
		})
	}
}

func TestUpdateReleasePagination(t *testing.T) {
	for _, exhausted := range []bool{false, true} {
		t.Run(fmt.Sprintf("page-limit-exhausted=%t", exhausted), func(t *testing.T) {
			a := updateTestAdmin(t, "1.0.0")
			var requests atomic.Int32
			updateTestMock(t, a, func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				wantPage := ""
				if n > 1 {
					wantPage = strconv.Itoa(int(n))
				}
				if r.URL.Query().Get("per_page") != "100" || r.URL.Query().Get("page") != wantPage {
					t.Errorf("unexpected page %d request: %s", n, r.URL)
				}
				if n == 2 && !exhausted {
					fmt.Fprint(w, `[{"tag_name":"2.10.0"}]`)
					return
				}
				page := make([]updateRelease, 100)
				for i := range page {
					page[i].Tag = fmt.Sprintf("v1.9.%d", i)
				}
				_ = json.NewEncoder(w).Encode(page)
			})
			updateTestStatus(t, adminRequest(a, http.MethodPost, updateTestPath+"check", ""), http.StatusAccepted)
			got := updateTestWait(t, a)
			if exhausted {
				if requests.Load() != 3 || got.State != "error" || got.Latest != "" || got.Error == nil || got.Error.Kind != "server" {
					t.Fatalf("incomplete listing reported as valid: requests=%d, status=%+v", requests.Load(), got)
				}
			} else if requests.Load() != 2 || got.State != "available" || got.Latest != "2.10.0" || got.ReleaseURL != updateReleaseURL+"/tag/2.10.0" {
				t.Fatalf("lost paginated release: requests=%d, status=%+v", requests.Load(), got)
			}
		})
	}
}

func TestUpdateAPICoalescesAndCaches(t *testing.T) {
	a := updateTestAdmin(t, "0.3.0")
	if a.updater != nil {
		t.Fatal("updater should start uninitialized")
	}
	idle := updateTestStatus(t, adminRequest(a, http.MethodGet, updateTestPath+"status", ""), http.StatusOK)
	if idle.State != "idle" || idle.Current != "0.3.0" || idle.CheckedAt != nil || idle.InstallMethod == "" {
		t.Fatalf("invalid initial status: %+v", idle)
	}

	entered, release := make(chan struct{}), make(chan struct{})
	var allowResponse sync.Once
	var requests atomic.Int32
	u := updateTestMock(t, a, func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(entered)
			<-release
			w.Header().Set("ETag", `"test-list"`)
			fmt.Fprint(w, `[{"tag_name":"v0.4.0"}]`)
			return
		}
		if r.Header.Get("If-None-Match") != `"test-list"` {
			t.Errorf("prior ETag not sent: %q", r.Header.Get("If-None-Match"))
		}
		w.WriteHeader(http.StatusNotModified)
	})
	defer allowResponse.Do(func() { close(release) })

	var checks sync.WaitGroup
	for range 20 {
		checks.Go(func() {
			w := adminRequest(a, http.MethodPost, updateTestPath+"check", "")
			var got updateStatus
			err := json.Unmarshal(w.Body.Bytes(), &got)
			if w.Code != http.StatusAccepted || w.Header().Get("Retry-After") != "1" || err != nil || got.State != "checking" {
				t.Errorf("expected accepted checking snapshot: HTTP %d, %s", w.Code, w.Body.String())
			}
		})
	}
	checks.Wait()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no outbound release request")
	}
	for range 5 {
		status := updateTestStatus(t, adminRequest(a, http.MethodGet, updateTestPath+"status", ""), http.StatusOK)
		if status.State != "checking" {
			t.Fatalf("expected checking status: %+v", status)
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("concurrent check triggered %d requests", requests.Load())
	}
	allowResponse.Do(func() { close(release) })

	complete := updateTestWait(t, a)
	cached := updateTestStatus(t, adminRequest(a, http.MethodPost, updateTestPath+"check", ""), http.StatusOK)
	if complete.State != "available" || cached.State != complete.State || cached.Latest != complete.Latest || !cached.CheckedAt.Equal(*complete.CheckedAt) || requests.Load() != 1 {
		t.Fatalf("cached result differs or hit GitHub again: requests=%d, status=%+v", requests.Load(), cached)
	}
	if events, _ := a.events.QueryStream("", "state", "config", 0, 0); len(events) != 1 || events[0].Level != "info" {
		t.Fatalf("expected one completion event: %+v", events)
	}

	past := time.Now().Add(-updateTTL)
	u.mu.Lock()
	u.status.CheckedAt = &past
	u.mu.Unlock()
	updateTestStatus(t, adminRequest(a, http.MethodPost, updateTestPath+"check", ""), http.StatusAccepted)
	refreshed := updateTestWait(t, a)
	if requests.Load() != 2 || refreshed.Latest != cached.Latest || refreshed.State != cached.State || !refreshed.CheckedAt.After(past) {
		t.Fatalf("conditional refresh lost listing: requests=%d, status=%+v", requests.Load(), refreshed)
	}
}

func TestUpdateRateLimit(t *testing.T) {
	for _, code := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		t.Run(strconv.Itoa(code), func(t *testing.T) {
			a := updateTestAdmin(t, "1.0.0")
			var requests atomic.Int32
			u := updateTestMock(t, a, func(w http.ResponseWriter, _ *http.Request) {
				if requests.Add(1) == 1 {
					if code == http.StatusForbidden {
						w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(time.Now().Add(60*time.Second).Unix(), 10))
					} else {
						w.Header().Set("Retry-After", "60")
					}
					w.WriteHeader(code)
					return
				}
				fmt.Fprint(w, `[{"tag_name":"v1.0.0"}]`)
			})
			updateTestStatus(t, adminRequest(a, http.MethodPost, updateTestPath+"check", ""), http.StatusAccepted)
			got := updateTestWait(t, a)
			if got.State != "error" || got.Error == nil || got.Error.Kind != "ratelimit" || got.Error.RetryAfter == nil || *got.Error.RetryAfter < 1 || *got.Error.RetryAfter > 60 {
				t.Fatalf("bad rate limit status: %+v error=%+v", got, got.Error)
			}
			cached := updateTestStatus(t, adminRequest(a, http.MethodPost, updateTestPath+"check", ""), http.StatusOK)
			if cached.State != "error" || requests.Load() != 1 {
				t.Fatalf("query retried during cooldown: requests=%d, status=%+v", requests.Load(), cached)
			}
			if events, _ := a.events.QueryStream("", "state", "config", 0, 0); len(events) != 1 || events[0].Level != "warn" {
				t.Fatalf("expected one failed completion event: %+v", events)
			}
			u.mu.Lock()
			u.retryAt = time.Now().Add(-time.Second)
			u.mu.Unlock()
			updateTestStatus(t, adminRequest(a, http.MethodPost, updateTestPath+"check", ""), http.StatusAccepted)
			if retry := updateTestWait(t, a); requests.Load() != 2 || retry.State != "uptodate" {
				t.Fatalf("failed to retry after cooldown: requests=%d, status=%+v", requests.Load(), retry)
			}
		})
	}
}

func TestUpdateFailureKinds(t *testing.T) {
	for _, tc := range []struct {
		name, current, kind string
		handler             http.HandlerFunc
	}{
		{"timeout-before-headers", "0.3.0", "timeout", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }},
		{"timeout-in-body", "0.3.0", "timeout", func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, "[")
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		}},
		{"network", "0.3.0", "network", func(w http.ResponseWriter, _ *http.Request) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		}},
		{"server", "0.3.0", "server", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }},
		{"malformed-json", "0.3.0", "parse", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `[] {}`) }},
		{"no-stable-release", "0.3.0", "parse", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, `[{"tag_name":"v0.4.0-rc1"}]`) }},
		{"development-version", "dev", "parse", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := updateTestAdmin(t, tc.current)
			u := updateTestMock(t, a, func(w http.ResponseWriter, r *http.Request) {
				if tc.handler == nil {
					t.Error("unparseable local version should not contact GitHub")
					return
				}
				tc.handler(w, r)
			})
			if tc.kind == "timeout" {
				u.client.Timeout = 50 * time.Millisecond
			}
			updateTestStatus(t, adminRequest(a, http.MethodPost, updateTestPath+"check", ""), http.StatusAccepted)
			got := updateTestWait(t, a)
			if got.State != "error" || got.Error == nil || got.Error.Kind != tc.kind || got.ReleaseURL != updateReleaseURL || got.Latest != "" {
				t.Fatalf("wrong failure mapping: status=%+v error=%+v", got, got.Error)
			}
		})
	}
}

func TestUpdateAdminAccess(t *testing.T) {
	a := updateTestAdmin(t, "0.3.0")
	for _, tc := range []struct{ method, path string }{{http.MethodGet, "status"}, {http.MethodPost, "check"}} {
		r := httptest.NewRequest(tc.method, updateTestPath+tc.path, nil)
		w := httptest.NewRecorder()
		a.Handler().ServeHTTP(w, r)
		expectCode(t, w, http.StatusUnauthorized)
	}
	r := httptest.NewRequest(http.MethodPost, "http://localhost:8766"+updateTestPath+"check", nil)
	r.Header.Set("X-Linkgate-Token", a.Token())
	r.Header.Set("Origin", "https://untrusted.invalid")
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	expectCode(t, w, http.StatusForbidden)
	expectCode(t, adminRequest(a, http.MethodGet, updateTestPath+"check", ""), http.StatusMethodNotAllowed)
	expectCode(t, adminRequest(a, http.MethodPost, updateTestPath+"status", ""), http.StatusMethodNotAllowed)
	expectCode(t, adminRequest(a, http.MethodPost, updateTestPath+"download", ""), http.StatusForbidden)
	for _, absent := range []string{"apply", "execute", "recover"} {
		expectCode(t, adminRequest(a, http.MethodPost, updateTestPath+absent, ""), http.StatusNotFound)
	}
	a.Update(&Config{Admin: AdminConfig{Disabled: true}})
	expectCode(t, adminRequest(a, http.MethodGet, updateTestPath+"status", ""), http.StatusNotFound)
	expectCode(t, adminRequest(a, http.MethodPost, updateTestPath+"check", ""), http.StatusNotFound)
	if a.updater != nil {
		t.Fatal("rejected requests initialized update service")
	}
}

func TestUpdateInstallMethod(t *testing.T) {
	root := t.TempDir()
	write := func(path string) string {
		t.Helper()
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	inno := write("Inno/linkgate.exe")
	write("Inno/unins000.exe")
	write("Inno/install-state.json")
	portable := write("Portable/linkgate.exe")
	write("Portable/install-state.json")
	partial := write("Partial/linkgate.exe")
	write("Partial/unins000.exe")
	bundle := write("Applications/Linkgate.app/Contents/MacOS/linkgate")
	for _, tc := range []struct{ goos, executable, want string }{
		{"windows", inno, "inno"}, {"windows", portable, "portable"}, {"windows", partial, "unknown"},
		{"darwin", bundle, "dmg"},
		{"darwin", write("homebrew/Caskroom/linkgate/0.3.0/Linkgate.app/Contents/MacOS/linkgate"), "brew"},
		{"darwin", write("bin/linkgate"), "unknown"},
	} {
		if got := updateExecutableInstallMethod(tc.goos, tc.executable); got != tc.want {
			t.Errorf("%s %s: got %q, want %q", tc.goos, tc.executable, got, tc.want)
		}
	}
	if got := updateExecutableInstallMethod("darwin", bundle, filepath.Join(root, "homebrew", "Caskroom")); got != "brew" {
		t.Errorf("macOS app with Caskroom marker: got %q, want brew", got)
	}
	for _, tc := range []struct{ marker, want string }{{"deb\n", "deb"}, {"rpm", "rpm"}, {"tarball", "tarball"}, {"", "unknown"}, {"other", "unknown"}} {
		if got := updateLinuxInstallMethod([]byte(tc.marker)); got != tc.want {
			t.Errorf("Linux marker %q: got %q, want %q", tc.marker, got, tc.want)
		}
	}
}
