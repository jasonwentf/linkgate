package app

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	updateAPI        = "https://api.github.com/repos/jasonwentf/linkgate/releases"
	updateReleaseURL = "https://github.com/jasonwentf/linkgate/releases"
	updateTTL        = 10 * time.Minute
	updateTimeout    = 15 * time.Second
	updatePageSize   = 100
	updateMaxPages   = 3
	updateBodyLimit  = 8 << 20
)

type updateStatus struct {
	State         string                   `json:"state"`
	Current       string                   `json:"current"`
	Latest        string                   `json:"latest,omitempty"`
	ReleaseURL    string                   `json:"release_url,omitempty"`
	AssetReady    *bool                    `json:"asset_ready,omitempty"`
	InstallMethod string                   `json:"install_method"`
	CheckedAt     *time.Time               `json:"checked_at,omitempty"`
	Error         *updateError             `json:"error,omitempty"`
	Message       string                   `json:"message,omitempty"`
	Download      *UpdateDownloadStatus    `json:"download,omitempty"`
	Transaction   *UpdateTransactionStatus `json:"transaction,omitempty"`
}

type updateError struct {
	Kind       string `json:"kind"`
	Message    string `json:"message"`
	RetryAfter *int64 `json:"retry_after,omitempty"`
}

type updateRelease struct {
	Tag        string        `json:"tag_name"`
	Draft      bool          `json:"draft"`
	Prerelease bool          `json:"prerelease"`
	Assets     []updateAsset `json:"assets"`
}

type updateAsset = UpdateReleaseAsset

type updatePage struct {
	etag     string
	releases []updateRelease
}

type updateService struct {
	client   *http.Client
	endpoint string
	goos     string
	goarch   string
	events   *EventLog

	mu      sync.Mutex
	status  updateStatus
	retryAt time.Time
	pages   []updatePage // ETag validators from the last complete listing
}

func newUpdateService(version string, events *EventLog) *updateService {
	return &updateService{
		client: &http.Client{
			Timeout: updateTimeout, // The default transport honors HTTPS_PROXY.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		endpoint: updateAPI,
		goos:     runtime.GOOS,
		goarch:   runtime.GOARCH,
		events:   events,
		status: updateStatus{
			State: "idle", Current: version, InstallMethod: detectUpdateInstallMethod(),
		},
	}
}

func (u *updateService) snapshot() updateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.snapshotLocked(time.Now())
}

func (u *updateService) snapshotLocked(now time.Time) updateStatus {
	status := u.status
	if status.Error != nil && !u.retryAt.IsZero() {
		remaining := max(0, u.retryAt.Sub(now))
		seconds := int64(remaining / time.Second)
		if remaining%time.Second != 0 {
			seconds++
		}
		failure := *status.Error
		failure.RetryAfter = &seconds
		status.Error = &failure
	}
	return status
}

func (u *updateService) start() updateStatus {
	u.mu.Lock()
	defer u.mu.Unlock()
	now := time.Now()
	if u.status.State == "checking" || now.Before(u.retryAt) ||
		(u.status.Error == nil && u.status.CheckedAt != nil && now.Sub(*u.status.CheckedAt) < updateTTL) {
		return u.snapshotLocked(now)
	}
	u.status = updateStatus{State: "checking", Current: u.status.Current, InstallMethod: u.status.InstallMethod}
	u.retryAt = time.Time{}
	// A caller may disconnect after the accepted response; the shared check keeps running.
	go u.run(u.status, u.pages)
	return u.status
}

func (u *updateService) run(status updateStatus, pages []updatePage) {
	ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
	defer cancel()
	var retryAt time.Time
	status, pages, retryAt = u.check(ctx, status, pages)
	now := time.Now()
	status.CheckedAt = &now

	u.mu.Lock()
	defer u.mu.Unlock()
	if u.events != nil {
		event := Event{Time: now, Kind: "config", Level: "info", Message: "更新检查完成：已是最新正式版"}
		switch {
		case status.Error != nil:
			event.Level, event.Message = "warn", "更新检查失败："+status.Error.Message
		case status.State == "available":
			event.Message = "更新检查完成：发现正式版 " + status.Latest
		case status.Message != "":
			event.Message = "更新检查完成：" + status.Message
		}
		u.events.Add(event)
	}
	u.status, u.retryAt = status, retryAt
	if pages != nil {
		u.pages = pages
	}
}

func (u *updateService) check(ctx context.Context, status updateStatus, previous []updatePage) (updateStatus, []updatePage, time.Time) {
	fail := func(kind, message string, retryAt time.Time) (updateStatus, []updatePage, time.Time) {
		status.State = "error"
		status.ReleaseURL = updateReleaseURL
		status.Error = &updateError{Kind: kind, Message: message}
		return status, nil, retryAt
	}
	current := updateLocalVersion.FindStringSubmatch(status.Current)
	if current == nil {
		return fail("parse", "无法比较当前版本，请查看发布页", time.Time{})
	}

	var pages []updatePage
	var best updateRelease
	var bestVersion []string
	for number := 1; number <= updateMaxPages; number++ {
		var cached updatePage
		if number <= len(previous) {
			cached = previous[number-1]
		}
		page, failure, retryAt := u.fetchPage(ctx, status.Current, number, cached)
		if failure != nil {
			return fail(failure.Kind, failure.Message, retryAt)
		}
		pages = append(pages, page)
		for _, release := range page.releases {
			if release.Draft || release.Prerelease {
				continue
			}
			version := updateStableVersion.FindStringSubmatch(release.Tag)
			if version != nil && (bestVersion == nil || compareUpdateVersion(version, bestVersion) > 0) {
				best, bestVersion = release, version
			}
		}
		if len(page.releases) < updatePageSize {
			break
		}
		if number == updateMaxPages {
			return fail("server", "发布列表分页未查完整，请稍后重试", time.Time{})
		}
	}
	if bestVersion == nil {
		return fail("parse", "未找到可比较的正式版，请查看发布页", time.Time{})
	}

	status.Latest = strings.TrimPrefix(best.Tag, "v")
	status.ReleaseURL = updateReleaseURL + "/tag/" + best.Tag
	status.State = "uptodate"
	comparison := compareUpdateVersion(current, bestVersion)
	switch {
	case comparison < 0:
		status.State = "available"
		ready := false
		expected := updateAssetName(u.goos, u.goarch, status.Latest)
		for _, asset := range best.Assets {
			if expected != "" && asset.Name == expected {
				ready = true
				break
			}
		}
		status.AssetReady = &ready
	case comparison > 0:
		status.Message = "当前版本高于最新正式版"
	}
	return status, pages, time.Time{}
}

var (
	updateStableVersion = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)
	updateLocalVersion  = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?(?:\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*)?$`)
)

func compareUpdateVersion(a, b []string) int {
	for i := 1; i <= 3; i++ {
		// Compare decimal components without machine-integer overflow.
		left, right := strings.TrimLeft(a[i], "0"), strings.TrimLeft(b[i], "0")
		if n := cmp.Compare(len(left), len(right)); n != 0 {
			return n
		}
		if n := strings.Compare(left, right); n != 0 {
			return n
		}
	}
	// Release checks only rank stable candidates. When the numeric base is
	// equal, a local prerelease precedes its stable release.
	leftPre, rightPre := len(a) > 4 && a[4] != "", len(b) > 4 && b[4] != ""
	switch {
	case leftPre && !rightPre:
		return -1
	case !leftPre && rightPre:
		return 1
	default:
		return 0
	}
}

func (u *updateService) fetchPage(ctx context.Context, version string, number int, cached updatePage) (updatePage, *updateError, time.Time) {
	endpoint := u.endpoint + "?per_page=" + strconv.Itoa(updatePageSize)
	if number > 1 {
		endpoint += "&page=" + strconv.Itoa(number)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return updatePage{}, updateNetworkError(err), time.Time{}
	}
	req.Header.Set("User-Agent", "Linkgate/"+version)
	req.Header.Set("Accept", "application/vnd.github+json")
	if cached.etag != "" {
		req.Header.Set("If-None-Match", cached.etag)
	}
	resp, err := u.client.Do(req)
	if err != nil {
		return updatePage{}, updateNetworkError(err), time.Time{}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && cached.etag != "" {
		return cached, nil, time.Time{}
	}
	if status := resp.StatusCode; status != http.StatusOK {
		if status == http.StatusForbidden || status == http.StatusTooManyRequests {
			retryAt := updateRateLimitReset(resp.Header, time.Now())
			if !retryAt.IsZero() || status == http.StatusTooManyRequests {
				return updatePage{}, &updateError{Kind: "ratelimit", Message: "GitHub 请求受限，请稍后重试"}, retryAt
			}
		}
		return updatePage{}, &updateError{Kind: "server", Message: fmt.Sprintf("GitHub 发布查询返回 HTTP %d", status)}, time.Time{}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, updateBodyLimit+1))
	if err != nil {
		return updatePage{}, updateNetworkError(err), time.Time{}
	}
	page := updatePage{etag: resp.Header.Get("ETag")}
	if len(body) > updateBodyLimit || json.Unmarshal(body, &page.releases) != nil || page.releases == nil || len(page.releases) > updatePageSize {
		return updatePage{}, &updateError{Kind: "parse", Message: "无法解析 GitHub 发布列表"}, time.Time{}
	}
	return page, nil, time.Time{}
}

func updateNetworkError(err error) *updateError {
	if os.IsTimeout(err) {
		return &updateError{Kind: "timeout", Message: "连接 GitHub 查询发布超时"}
	}
	// Do not expose transport errors, which may contain proxy addresses or credentials.
	return &updateError{Kind: "network", Message: "无法连接 GitHub 查询发布"}
}

func updateRateLimitReset(header http.Header, now time.Time) time.Time {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		seconds = min(seconds, int64((1<<63-1)/time.Second))
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if date, err := http.ParseTime(value); err == nil {
		return date
	}
	if stamp, err := strconv.ParseInt(header.Get("X-RateLimit-Reset"), 10, 64); err == nil && stamp >= 0 {
		return time.Unix(stamp, 0)
	}
	return time.Time{}
}

func updateAssetName(goos, arch, version string) string {
	switch goos {
	case "windows":
		if arch == "amd64" {
			return "Linkgate-Setup-" + version + "-win64.exe"
		}
	case "darwin":
		if arch == "amd64" || arch == "arm64" {
			return "Linkgate-" + version + ".dmg"
		}
	case "linux":
		return "linkgate_" + version + "_" + arch + ".deb"
	}
	return ""
}

func detectUpdateInstallMethod() string {
	if runtime.GOOS == "linux" {
		marker, _ := os.ReadFile("/usr/lib/linkgate/install-method")
		return updateLinuxInstallMethod(marker)
	}
	exe, err := os.Executable()
	if err != nil {
		return "unknown"
	}
	return updateExecutableInstallMethod(runtime.GOOS, exe, "/opt/homebrew/Caskroom", "/usr/local/Caskroom")
}

func updateLinuxInstallMethod(marker []byte) string {
	switch method := strings.TrimSpace(string(marker)); method {
	case "deb", "rpm", "tarball":
		return method
	default:
		return "unknown"
	}
}

func updateExecutableInstallMethod(goos, exe string, caskrooms ...string) string {
	realExe, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "unknown"
	}
	dir := filepath.Dir(realExe)
	switch goos {
	case "windows":
		uninstaller, err := os.Stat(filepath.Join(dir, "unins000.exe"))
		if os.IsNotExist(err) {
			return "portable"
		}
		if err != nil || !uninstaller.Mode().IsRegular() {
			return "unknown"
		}
		if state, err := os.Stat(filepath.Join(dir, "install-state.json")); err == nil && state.Mode().IsRegular() {
			return "inno"
		}
	case "darwin":
		for path := dir; filepath.Dir(path) != path; path = filepath.Dir(path) {
			if filepath.Base(path) == "Caskroom" {
				return "brew"
			}
		}
		contents := filepath.Dir(dir)
		if filepath.Base(dir) == "MacOS" && filepath.Base(contents) == "Contents" &&
			strings.EqualFold(filepath.Base(filepath.Dir(contents)), "Linkgate.app") {
			// A cask can move its app into Applications, outside the Caskroom.
			for _, root := range caskrooms {
				if receipt, err := os.Stat(filepath.Join(root, "linkgate")); err == nil && receipt.IsDir() {
					return "brew"
				}
			}
			return "dmg"
		}
	}
	return "unknown"
}
