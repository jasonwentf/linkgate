package app

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

const (
	updateMaxAssetSize    int64 = 256 << 20
	updateMaxExpandedSize int64 = 512 << 20
	updateMaxMetadataSize int64 = 1 << 20
	updateDownloadBudget        = 10 * time.Minute
	updateAttemptTimeout        = 2 * time.Minute
)

type UpdateChannel string

const (
	UpdateWindowsInno UpdateChannel = "windows-inno"
	UpdateMacOSManual UpdateChannel = "macos-manual"
	UpdateMacOSDMG    UpdateChannel = "macos-dmg"
	UpdateLinuxDEB    UpdateChannel = "linux-deb"
	UpdateLinuxRPM    UpdateChannel = "linux-rpm"
	UpdateLinuxTar    UpdateChannel = "linux-tarball"
)

type UpdateReleaseAsset struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// UpdateSelection must come from the stable release listing, not HTTP input.
// Asset URLs are deliberately absent; all URLs are constructed by the fetcher.
type UpdateSelection struct {
	Release        string
	Draft          bool
	Prerelease     bool
	Assets         []UpdateReleaseAsset
	CurrentVersion string
	Channel        UpdateChannel
	GOOS           string
	GOARCH         string
}

// UpdateCandidate binds one exact artifact to its release, channel and machine.
// SHA256-only is corruption detection, NOT publisher authentication.
type UpdateCandidate struct {
	Release        string        `json:"release"`
	Version        string        `json:"version"`
	Channel        UpdateChannel `json:"channel"`
	GOOS           string        `json:"os"`
	GOARCH         string        `json:"arch"`
	AssetName      string        `json:"asset_name"`
	Size           int64         `json:"size"`
	SHA256         string        `json:"sha256"`
	Trust          UpdateTrust   `json:"trust"`
	MinimumVersion string        `json:"minimum_version,omitempty"`
}

type UpdateFile struct {
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// VerifiedUpdate contains only private staged files. Platform code must recheck
// them through the transaction before use; it must never execute a download URL.
type VerifiedUpdate struct {
	Candidate UpdateCandidate `json:"candidate"`
	Directory string          `json:"directory"`
	Files     []UpdateFile    `json:"files"`
}

type UpdateFetcher struct {
	client      *http.Client
	releaseBase string
	allowURL    func(*url.URL) bool
	verifier    UpdateManifestVerifier
	backoff     []time.Duration
	progress    func(name string, received, total int64)
}

func NewUpdateFetcher(verifier UpdateManifestVerifier) *UpdateFetcher {
	keys := make(map[string]ed25519.PublicKey, len(verifier.Keys))
	for id, key := range verifier.Keys {
		keys[id] = append(ed25519.PublicKey(nil), key...)
	}
	verifier.Keys = keys
	f := &UpdateFetcher{
		releaseBase: updateReleaseURL + "/download", allowURL: officialUpdateURL,
		verifier: verifier, backoff: []time.Duration{250 * time.Millisecond, time.Second},
	}
	transport := &http.Transport{
		Proxy:             anonymousUpdateProxy,
		DialContext:       (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2: true, DisableCompression: true,
		TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout: 30 * time.Second,
	}
	f.client = &http.Client{Transport: transport, CheckRedirect: f.checkRedirect}
	return f
}

func anonymousUpdateProxy(request *http.Request) (*url.URL, error) {
	proxy, err := http.ProxyFromEnvironment(request)
	if err != nil || proxy == nil {
		return proxy, err
	}
	copy := *proxy
	copy.User = nil // Even HTTPS_PROXY credentials must not enter an update request.
	return &copy, nil
}

func officialUpdateURL(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Fragment != "" ||
		path.Clean(u.Path) != u.Path || strings.ContainsAny(u.Path, "\\\\\x00") ||
		(u.Port() != "" && u.Port() != "443") {
		return false
	}
	switch u.Hostname() {
	case "github.com":
		return strings.HasPrefix(u.EscapedPath(), "/jasonwentf/linkgate/releases/download/")
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com":
		return strings.HasPrefix(u.EscapedPath(), "/github-production-release-asset/") ||
			strings.HasPrefix(u.EscapedPath(), "/github-production-release-asset-")
	}
	return false
}

func (f *UpdateFetcher) checkRedirect(request *http.Request, via []*http.Request) error {
	if len(via) >= 5 || !f.allowURL(request.URL) {
		return updateFailure("redirect")
	}
	// Do not forward cookies, authorization, Referer or caller-supplied headers.
	request.Header = http.Header{"User-Agent": {"Linkgate-Updater"}, "Accept-Encoding": {"identity"}}
	return nil
}

func updateTarget(channel UpdateChannel, goos, arch, version string) (string, []string) {
	if updateStableVersion.FindStringSubmatch(version) == nil || strings.HasPrefix(version, "v") ||
		(arch != "amd64" && arch != "arm64") {
		return "", nil
	}
	switch {
	case channel == UpdateWindowsInno && goos == "windows" && arch == "amd64":
		return "Linkgate-Setup-" + version + "-win64.exe", nil
	case channel == UpdateMacOSDMG && goos == "darwin":
		return "Linkgate-" + version + ".dmg", nil
	case channel == UpdateMacOSManual && goos == "darwin":
		return "linkgate_" + version + "_darwin_" + arch + ".tar.gz", []string{"linkgate", "linkgate-tray"}
	case channel == UpdateLinuxDEB && goos == "linux":
		return "linkgate_" + version + "_" + arch + ".deb", nil
	case channel == UpdateLinuxRPM && goos == "linux":
		return "linkgate_" + version + "_" + arch + ".rpm", nil
	case channel == UpdateLinuxTar && goos == "linux":
		return "linkgate_" + version + "_linux_" + arch + ".tar.gz", []string{"linkgate"}
	}
	return "", nil
}

func (c UpdateCandidate) validate() error {
	name, _ := updateTarget(c.Channel, c.GOOS, c.GOARCH, c.Version)
	if name == "" || name != c.AssetName || strings.TrimPrefix(c.Release, "v") != c.Version ||
		c.Size <= 0 || c.Size > updateMaxAssetSize || !validUpdateDigest(c.SHA256) ||
		(c.Trust != UpdateTrustSHA256 && c.Trust != UpdateTrustSigned) ||
		(c.Trust == UpdateTrustSigned && updateStableVersion.FindStringSubmatch(c.MinimumVersion) == nil) {
		return updateFailure("candidate")
	}
	return nil
}

// Fetch performs no service/process operations. Every retry truncates the local
// partial file and starts a fresh GET; Range/resume and external mirrors are forbidden.
func (f *UpdateFetcher) Fetch(ctx context.Context, dataDir string, selection UpdateSelection) (result VerifiedUpdate, err error) {
	version := strings.TrimPrefix(selection.Release, "v")
	remote := updateStableVersion.FindStringSubmatch(selection.Release)
	current := updateLocalVersion.FindStringSubmatch(selection.CurrentVersion)
	name, expected := updateTarget(selection.Channel, selection.GOOS, selection.GOARCH, version)
	if name == "" || selection.Draft || selection.Prerelease || remote == nil || current == nil ||
		compareUpdateVersion(current, remote) > 0 || compareUpdateVersion(current, remote) == 0 && current[4] == "" {
		return result, updateFailure("selection")
	}
	assets := make(map[string]int64)
	for _, asset := range selection.Assets {
		if _, duplicate := assets[asset.Name]; duplicate {
			return result, updateFailure("selection")
		}
		assets[asset.Name] = asset.Size
	}
	size := assets[name]
	checksumName := "checksums.txt"
	if strings.HasSuffix(name, ".exe") || strings.HasSuffix(name, ".dmg") {
		checksumName = name + ".sha256"
	}
	if size <= 0 || size > updateMaxAssetSize || assets[checksumName] <= 0 || assets[checksumName] > updateMaxMetadataSize {
		return result, updateFailure("asset_unavailable")
	}
	manifestName := UpdateManifestName
	if selection.Channel == UpdateWindowsInno {
		if _, exists := assets[UpdateWindowsManifestName]; exists {
			manifestName = UpdateWindowsManifestName
		}
	}
	_, manifestListed := assets[manifestName]
	if !manifestListed && f.verifier.RequireSigned {
		return result, updateFailure("signature_required")
	}
	if manifestListed && (assets[manifestName] <= 0 || assets[manifestName] > updateMaxMetadataSize) {
		return result, updateFailure("manifest")
	}
	root, err := prepareUpdateDirectory(dataDir)
	if err != nil {
		return result, err
	}
	reserve := size + assets[checksumName] + assets[manifestName]
	if len(expected) > 0 {
		reserve += updateMaxExpandedSize
	}
	if err := checkUpdateSpace(root, reserve); err != nil {
		return result, err
	}
	directory, err := os.MkdirTemp(root, "stage-")
	if err != nil || secureUpdatePath(directory, true) != nil {
		return result, updateFailure("storage")
	}
	// Only this newly allocated scratch directory is eligible for cleanup.
	// Repeated failures must not accumulate an unbounded collection of packages.
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(directory)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, updateDownloadBudget)
	defer cancel()
	fetch := func(asset string, limit, exact int64) ([]byte, error) {
		file, openErr := os.OpenFile(filepath.Join(directory, asset), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o600)
		if openErr != nil {
			return nil, updateFailure("storage")
		}
		defer file.Close()
		if secureUpdatePath(file.Name(), false) != nil {
			return nil, updateFailure("storage")
		}
		endpoint := f.releaseBase + "/" + url.PathEscape(selection.Release) + "/" + url.PathEscape(asset)
		if err := f.download(ctx, endpoint, file, limit, exact); err != nil {
			return nil, err
		}
		if asset == name {
			return nil, nil
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return nil, updateFailure("storage")
		}
		data, err := io.ReadAll(io.LimitReader(file, limit+1))
		if err != nil || int64(len(data)) > limit {
			return nil, updateFailure("storage")
		}
		return data, nil
	}
	checksums, err := fetch(checksumName, updateMaxMetadataSize, assets[checksumName])
	if err != nil {
		return result, err
	}
	digest, err := parseUpdateChecksums(checksums, name, checksumName != "checksums.txt")
	if err != nil {
		return result, err
	}
	candidate := UpdateCandidate{Release: selection.Release, Version: version, Channel: selection.Channel,
		GOOS: selection.GOOS, GOARCH: selection.GOARCH, AssetName: name, Size: size, SHA256: digest, Trust: UpdateTrustSHA256}
	if manifestListed {
		data, err := fetch(manifestName, updateMaxMetadataSize, assets[manifestName])
		if err != nil {
			return result, err
		}
		minimum, err := f.verifier.Verify(data, candidate, selection.CurrentVersion)
		if err != nil {
			return result, err
		}
		candidate.Trust, candidate.MinimumVersion = UpdateTrustSigned, minimum
	}
	if _, err := fetch(name, updateMaxAssetSize, size); err != nil {
		return result, err
	}
	if err := verifyUpdateFile(filepath.Join(directory, name), UpdateFile{Name: name, Size: size, SHA256: digest}); err != nil {
		return result, err
	}
	files := []UpdateFile{{Name: name, Size: size, SHA256: digest}}
	if len(expected) > 0 {
		extracted, err := extractUpdateTar(directory, name, expected)
		if err != nil {
			return result, err
		}
		files = append(files, extracted...)
	}
	if err := syncUpdateDirectory(directory); err != nil {
		return result, updateFailure("storage")
	}
	complete = true
	return VerifiedUpdate{Candidate: candidate, Directory: directory, Files: files}, nil
}

func (f *UpdateFetcher) download(ctx context.Context, endpoint string, file *os.File, limit, exact int64) error {
	u, err := url.Parse(endpoint)
	if err != nil || !f.allowURL(u) {
		return updateFailure("redirect")
	}
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			timer := time.NewTimer(f.backoff[attempt-1])
			select {
			case <-ctx.Done():
				timer.Stop()
				return updateFailure("canceled")
			case <-timer.C:
			}
		}
		if file.Truncate(0) != nil {
			return updateFailure("storage")
		}
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			return updateFailure("storage")
		}
		retry, err := f.downloadAttempt(ctx, endpoint, file, limit, exact)
		if err == nil {
			if file.Sync() != nil {
				return updateFailure("storage")
			}
			return nil
		}
		if !retry || ctx.Err() != nil || attempt == 2 {
			return err
		}
	}
	return updateFailure("network")
}

func (f *UpdateFetcher) downloadAttempt(ctx context.Context, endpoint string, file *os.File, limit, exact int64) (bool, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, updateAttemptTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, updateFailure("selection")
	}
	req.Header.Set("User-Agent", "Linkgate-Updater")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := f.client.Do(req)
	if err != nil {
		var failure *UpdateFailure
		if errors.As(err, &failure) {
			return false, failure
		}
		return retryUpdateNetwork(err), updateFailure("network")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden &&
		(resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0") {
		retryAt := updateRateLimitReset(resp.Header, time.Now())
		if retryAt.Before(time.Now()) {
			retryAt = time.Now().Add(time.Minute)
		}
		return false, &UpdateFailure{Kind: "ratelimit", RetryAt: &retryAt}
	}
	if resp.StatusCode >= 500 && resp.StatusCode <= 599 {
		return true, updateFailure("server")
	}
	if resp.StatusCode != http.StatusOK {
		return false, updateFailure("server")
	}
	if resp.ContentLength > limit || resp.ContentLength >= 0 && resp.ContentLength != exact ||
		(resp.Header.Get("Content-Encoding") != "" && resp.Header.Get("Content-Encoding") != "identity") {
		return false, updateFailure("size")
	}
	var destination io.Writer = file
	if f.progress != nil {
		f.progress(filepath.Base(file.Name()), 0, exact)
		destination = &updateProgressWriter{Writer: file, total: exact, report: func(received, total int64) {
			f.progress(filepath.Base(file.Name()), received, total)
		}}
	}
	n, err := io.Copy(destination, io.LimitReader(resp.Body, min(limit, exact)+1))
	if err != nil {
		return retryUpdateNetwork(err), updateFailure("network")
	}
	if n < exact {
		return true, updateFailure("incomplete")
	}
	if n != exact {
		return false, updateFailure("size")
	}
	return false, nil
}

type updateProgressWriter struct {
	io.Writer
	received, total int64
	report          func(int64, int64)
}

func (w *updateProgressWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.received += int64(n)
	w.report(min(w.received, w.total), w.total)
	return n, err
}

func retryUpdateNetwork(err error) bool {
	var network net.Error
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.As(err, &network) && network.Timeout()
}

func parseUpdateChecksums(data []byte, target string, single bool) (string, error) {
	if int64(len(data)) > updateMaxMetadataSize {
		return "", updateFailure("checksum_format")
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	scanner.Buffer(make([]byte, 4096), 4096)
	entries := make(map[string]string)
	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if line == "" {
			continue
		}
		if len(line) < 67 || line[64] != ' ' || (line[65] != ' ' && line[65] != '*') {
			return "", updateFailure("checksum_format")
		}
		digest, name := strings.ToLower(line[:64]), line[66:]
		if !validUpdateDigest(digest) || !safeUpdateArchiveName(name) || strings.Contains(name, "/") || entries[name] != "" {
			return "", updateFailure("checksum_format")
		}
		entries[name] = digest
	}
	if scanner.Err() != nil || entries[target] == "" || single && len(entries) != 1 {
		return "", updateFailure("checksum_format")
	}
	return entries[target], nil
}

func safeUpdateArchiveName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.HasPrefix(name, "/") &&
		!strings.HasPrefix(name, "../") && !strings.ContainsAny(name, "\\:\x00\r\n") && path.Clean(name) == name
}

func extractUpdateTar(directory, asset string, expected []string) ([]UpdateFile, error) {
	archive, err := os.Open(filepath.Join(directory, asset))
	if err != nil {
		return nil, updateFailure("storage")
	}
	defer archive.Close()
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return nil, updateFailure("archive")
	}
	defer gz.Close()
	limited := &io.LimitedReader{R: gz, N: updateMaxExpandedSize + 1}
	reader := tar.NewReader(limited)
	wanted := make(map[string]bool, len(expected))
	for _, name := range expected {
		if !safeUpdateArchiveName(name) || strings.Contains(name, "/") {
			return nil, updateFailure("archive")
		}
		wanted[name] = true
	}
	seen := make(map[string]bool)
	var files []UpdateFile
	for count := 0; ; count++ {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil || count >= 256 || limited.N <= 0 {
			return nil, updateFailure("archive")
		}
		name := header.Name
		if header.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		if !safeUpdateArchiveName(name) || seen[name] ||
			(header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeDir) ||
			header.Size < 0 || header.Size > updateMaxAssetSize || wanted[name] && header.Typeflag != tar.TypeReg {
			return nil, updateFailure("archive")
		}
		seen[name] = true
		if !wanted[name] {
			continue // Archive docs/configs are never extracted or applied.
		}
		if header.Size == 0 {
			return nil, updateFailure("archive")
		}
		file, err := os.OpenFile(filepath.Join(directory, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, updateFailure("storage")
		}
		hash := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(file, hash), reader)
		syncErr, closeErr := file.Sync(), file.Close()
		if copyErr != nil || n != header.Size || syncErr != nil || closeErr != nil || secureUpdatePath(file.Name(), false) != nil {
			return nil, updateFailure("archive")
		}
		files = append(files, UpdateFile{Name: name, Size: n, SHA256: hex.EncodeToString(hash.Sum(nil))})
	}
	// Validate the gzip trailer and bound even padding/trailing compressed members.
	if _, err := io.Copy(io.Discard, limited); err != nil || limited.N <= 0 || len(files) != len(wanted) {
		return nil, updateFailure("archive")
	}
	return files, nil
}

func verifyUpdateFile(filename string, expected UpdateFile) error {
	info, err := os.Lstat(filename)
	if err != nil || !info.Mode().IsRegular() || info.Size() != expected.Size || !validUpdateDigest(expected.SHA256) {
		return updateFailure("size")
	}
	file, err := os.Open(filename)
	if err != nil {
		return updateFailure("storage")
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return updateFailure("storage")
	}
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(file, expected.Size+1))
	if err != nil || n != expected.Size {
		return updateFailure("storage")
	}
	if hex.EncodeToString(hash.Sum(nil)) != expected.SHA256 {
		return updateFailure("digest")
	}
	return nil
}
