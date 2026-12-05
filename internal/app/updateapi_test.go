package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func updateDownloadRequest(a *AdminServer, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8766/__linkgate/v1/update/download", strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:12345"
	r.Header.Set("X-Linkgate-Token", a.Token())
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	return w
}

func updateDownloadTestPrepare(t *testing.T, a *AdminServer, fetcher *UpdateFetcher, selection UpdateSelection) {
	t.Helper()
	u := updateTestMock(t, a, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]updateRelease{{Tag: selection.Release, Assets: selection.Assets}})
	})
	u.goos, u.goarch = selection.GOOS, selection.GOARCH
	u.status.InstallMethod = "unknown"
	a.updateDownload = newUpdateDownloadService(a.cfg.DataDir, a.events)
	a.updateDownload.fetcher = fetcher
	expectCode(t, adminRequest(a, http.MethodPost, updateTestPath+"check", ""), http.StatusAccepted)
	status := updateTestWait(t, a)
	if status.State != "available" {
		t.Fatalf("release not selected: %+v", status)
	}
}

func waitUpdateDownload(t *testing.T, a *AdminServer) updateStatus {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		status := updateTestStatus(t, adminRequest(a, http.MethodGet, updateTestPath+"status", ""), http.StatusOK)
		if status.Download != nil && status.Download.State != "downloading" {
			return status
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("download did not finish")
	return updateStatus{}
}

func TestUpdateDownloadAPIAsyncCoalescingAndRestartStatus(t *testing.T) {
	a := updateTestAdmin(t, "1.0.0")
	body := []byte("new-installer")
	name, _ := updateTarget(UpdateWindowsInno, "windows", "amd64", "1.2.3")
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	var requests atomic.Int32
	fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, body, nil, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			fmt.Fprintf(w, "%s  %s\n", updateTestDigest(body), name)
			return
		}
		if requests.Add(1) == 1 {
			close(entered)
		}
		<-release
		_, _ = w.Write(body)
	})
	updateDownloadTestPrepare(t, a, fetcher, selection)
	var callers sync.WaitGroup
	for range 12 {
		callers.Go(func() {
			w := updateDownloadRequest(a, `{"channel":"windows-inno"}`)
			if w.Code != http.StatusAccepted || w.Header().Get("Retry-After") != "1" {
				t.Errorf("HTTP %d: %s", w.Code, w.Body.String())
			}
		})
	}
	callers.Wait()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no asynchronous download")
	}
	if requests.Load() != 1 {
		t.Fatal("concurrent API calls launched multiple downloads")
	}
	if status := updateTestStatus(t, adminRequest(a, http.MethodGet, updateTestPath+"status", ""), http.StatusOK); status.Download.State != "downloading" {
		t.Fatal("download not observable")
	}
	if _, err := OpenUpdateTransaction(a.cfg.DataDir, nil); updateFailureKind(err) != "busy" {
		t.Fatal("download did not hold shared transaction lock")
	}
	once.Do(func() { close(release) })
	status := waitUpdateDownload(t, a)
	if status.Download.State != "verified" || status.Download.Candidate == nil || status.Download.Candidate.Trust != UpdateTrustSHA256 || status.Transaction == nil || status.Transaction.Phase != UpdateVerified {
		t.Fatalf("download not durably verified: %+v", status)
	}
	expectCode(t, updateDownloadRequest(a, `{"channel":"windows-inno"}`), http.StatusOK)
	if requests.Load() != 1 {
		t.Fatal("verified candidate downloaded again")
	}
	journal, err := ReadUpdateJournal(a.cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, _ := os.Stat(filepath.Join(updateDirectory(a.cfg.DataDir), "transaction.json"))
		if info.Mode().Perm() != 0o600 {
			t.Fatal("journal not private")
		}
	}
	response := adminRequest(a, http.MethodGet, updateTestPath+"status", "").Body.String()
	if strings.Contains(response, journal.Verified.Directory) || strings.Contains(response, "download/v1") || strings.Contains(response, a.Token()) {
		t.Fatal("public status leaked local path, address or token")
	}
	a2 := NewAdminServer(&Config{DataDir: a.cfg.DataDir}, nil, nil, NewEventLog(20), "", nil)
	status = updateTestStatus(t, adminRequest(a2, http.MethodGet, updateTestPath+"status", ""), http.StatusOK)
	if status.Transaction == nil || status.Transaction.ID != journal.ID || status.Download.State != "verified" {
		t.Fatal("restart lost persistent status")
	}
	events, _ := a.events.QueryStream("", "state", "update", 0, 100)
	if len(events) < 3 {
		t.Fatalf("missing lifecycle events: %+v", events)
	}
	for _, event := range events {
		if strings.ContainsAny(event.Message, "/\\") || strings.Contains(event.Message, "127.0.0.1") || strings.Contains(event.Message, a.Token()) {
			t.Fatalf("sensitive event: %+v", event)
		}
	}
}

func TestUpdateDownloadAPIGuardsAndStrictInput(t *testing.T) {
	a := updateTestAdmin(t, "1.0.0")
	for _, tc := range []struct {
		name, remote, origin, host, token string
		want                              int
	}{
		{name: "remote", remote: "192.0.2.1:12345", host: "127.0.0.1:8766", token: a.Token(), want: http.StatusForbidden},
		{name: "host", remote: "127.0.0.1:12345", host: "evil.example.invalid:8766", token: a.Token(), want: http.StatusForbidden},
		{name: "token", remote: "127.0.0.1:12345", host: "127.0.0.1:8766", token: "wrong", want: http.StatusUnauthorized},
		{name: "origin", remote: "127.0.0.1:12345", host: "127.0.0.1:8766", origin: "https://evil.invalid", token: a.Token(), want: http.StatusForbidden},
		{name: "other-local-port", remote: "127.0.0.1:12345", host: "127.0.0.1:8766", origin: "http://127.0.0.1:9999", token: a.Token(), want: http.StatusForbidden},
		{name: "same-origin", remote: "127.0.0.1:12345", host: "127.0.0.1:8766", origin: "http://127.0.0.1:8766", token: a.Token(), want: http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodPost, "http://"+tc.host+updateTestPath+"download", strings.NewReader(`{}`))
			r.RemoteAddr = tc.remote
			r.Header.Set("Origin", tc.origin)
			r.Header.Set("X-Linkgate-Token", tc.token)
			w := httptest.NewRecorder()
			a.Handler().ServeHTTP(w, r)
			expectCode(t, w, tc.want)
		})
	}
	for _, body := range []string{`{"url":"https://evil.invalid/file"}`, `{"channel":"windows-inno","channel":"macos-manual"}`, `{"Channel":"windows-inno"}`, `{"channel":null}`, `{"channel":123}`, `{} {}`, `[]`, strings.Repeat("x", 4097)} {
		expectCode(t, updateDownloadRequest(a, body), http.StatusBadRequest)
	}
	expectCode(t, adminRequest(a, http.MethodGet, updateTestPath+"download", ""), http.StatusMethodNotAllowed)
	if _, err := os.Stat(updateDirectory(a.cfg.DataDir)); !os.IsNotExist(err) {
		t.Fatal("rejected/read-only API created storage")
	}
	a.cfg.Admin.Disabled = true
	expectCode(t, updateDownloadRequest(a, `{}`), http.StatusNotFound)
}

func TestUpdateDownloadAPIRateLimitAndConflict(t *testing.T) {
	a := updateTestAdmin(t, "1.0.0")
	var calls atomic.Int32
	fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, []byte("body"), nil, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	updateDownloadTestPrepare(t, a, fetcher, selection)
	expectCode(t, updateDownloadRequest(a, `{}`), http.StatusAccepted)
	status := waitUpdateDownload(t, a)
	if status.Download.Error == nil || status.Download.Error.RetryAt == nil || status.Download.Error.Kind != "ratelimit" {
		t.Fatal("cooldown missing")
	}
	response := updateDownloadRequest(a, `{}`)
	expectCode(t, response, http.StatusTooManyRequests)
	if response.Header().Get("Retry-After") == "" || calls.Load() != 1 {
		t.Fatal("cooldown ignored")
	}
	if journal, err := ReadUpdateJournal(a.cfg.DataDir); err != nil || journal != nil {
		t.Fatal("failed download created transaction")
	}
}

func TestUpdateDownloadAPIReadOnlyCorruptJournalAndSelection(t *testing.T) {
	a := updateTestAdmin(t, "1.0.0")
	fetcher, selection := updateTestFetcher(t, UpdateMacOSManual, updateTestArchive(t), nil, nil)
	updateDownloadTestPrepare(t, a, fetcher, selection)
	a.updater.mu.Lock()
	a.updater.status.InstallMethod = "brew"
	a.updater.mu.Unlock()
	response := updateDownloadRequest(a, `{"channel":"macos-manual"}`)
	expectCode(t, response, http.StatusConflict)
	if !strings.Contains(response.Body.String(), "managed_externally") {
		t.Fatal("brew ownership bypassed")
	}
	root, err := prepareUpdateDirectory(a.cfg.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	contents := []byte(`{"phase":"switching","corrupt":true}`)
	if err := os.WriteFile(filepath.Join(root, "transaction.json"), contents, 0o600); err != nil {
		t.Fatal(err)
	}
	status := updateTestStatus(t, adminRequest(a, http.MethodGet, updateTestPath+"status", ""), http.StatusOK)
	if status.Download.Error == nil || status.Download.Error.Kind != "journal" {
		t.Fatal("corrupt journal hidden")
	}
	after, _ := os.ReadFile(filepath.Join(root, "transaction.json"))
	if string(after) != string(contents) {
		t.Fatal("GET repaired journal")
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 1 {
		t.Fatal("GET created lock or files")
	}
}

func TestUpdateDownloadedTransactionBlocksOtherCandidate(t *testing.T) {
	f := newUpdateTransactionFixture(t)
	journal := f.tx.Journal()
	_ = f.tx.Close()
	service := newUpdateDownloadService(f.dataDir, nil)
	selection := UpdateSelection{Release: "v1.2.4", Channel: UpdateWindowsInno, GOOS: "windows", GOARCH: "amd64"}
	status, code := service.start(selection)
	if code != http.StatusConflict || status.Error.Kind != "transaction_active" {
		t.Fatal("active verified transaction replaced")
	}
	persisted, _ := ReadUpdateJournal(f.dataDir)
	if persisted.ID != journal.ID {
		t.Fatal("active journal overwritten")
	}
}

func TestUpdateDownloadShowsProgressAndCancelsWithoutJournal(t *testing.T) {
	a := updateTestAdmin(t, "1.0.0")
	body := []byte(strings.Repeat("package", 8192))
	name, _ := updateTarget(UpdateWindowsInno, "windows", "amd64", "1.2.3")
	streaming := make(chan struct{})
	stop := make(chan struct{})
	defer close(stop)
	fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, body, nil, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			fmt.Fprintf(w, "%s  %s\n", updateTestDigest(body), name)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(body)))
		_, _ = w.Write(body[:16384])
		w.(http.Flusher).Flush()
		close(streaming)
		select {
		case <-r.Context().Done():
		case <-stop:
		}
	})
	updateDownloadTestPrepare(t, a, fetcher, selection)
	expectCode(t, updateDownloadRequest(a, `{"channel":"windows-inno"}`), http.StatusAccepted)
	select {
	case <-streaming:
	case <-time.After(3 * time.Second):
		t.Fatal("package body did not begin")
	}
	seen := false
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		status := updateTestStatus(t, adminRequest(a, http.MethodGet, updateTestPath+"status", ""), http.StatusOK)
		if status.Download.Received > 0 && status.Download.Received < status.Download.Total && status.Download.Total == int64(len(body)) {
			seen = true
			break
		}
		time.Sleep(time.Millisecond)
	}
	if !seen {
		t.Fatal("partial package progress not reported")
	}
	r := httptest.NewRequest(http.MethodDelete, "http://127.0.0.1:8766"+updateTestPath+"download", nil)
	r.RemoteAddr = "127.0.0.1:41800"
	r.Header.Set("X-Linkgate-Token", a.Token())
	w := httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	expectCode(t, w, http.StatusOK)
	status := waitUpdateDownload(t, a)
	if status.Download.State != "canceled" || status.Transaction != nil {
		t.Fatal("cancel persisted a usable candidate")
	}
}

func TestUpdateStatusReadDoesNotCreateStorage(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "not-created")
	if journal, err := ReadUpdateJournal(dataDir); err != nil || journal != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dataDir); !os.IsNotExist(err) {
		t.Fatal("read created data directory")
	}
}
