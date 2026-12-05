package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func updateTestDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func updateTestArchive(t *testing.T, extra ...*tar.Header) []byte {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	writer := tar.NewWriter(gz)
	for _, name := range []string{"linkgate", "linkgate-tray", "configs/linkgate.example.yaml"} {
		body := []byte("new-" + name)
		if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		_, _ = writer.Write(body)
	}
	for _, header := range extra {
		if err := writer.WriteHeader(header); err != nil {
			t.Fatal(err)
		}
		if header.Size > 0 {
			_, _ = writer.Write(make([]byte, header.Size))
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return data.Bytes()
}

func updateTestFetcher(t *testing.T, channel UpdateChannel, body []byte, extra map[string][]byte, intercept http.HandlerFunc) (*UpdateFetcher, UpdateSelection) {
	t.Helper()
	goos, arch := "darwin", "arm64"
	switch channel {
	case UpdateWindowsInno:
		goos, arch = "windows", "amd64"
	case UpdateLinuxDEB, UpdateLinuxRPM, UpdateLinuxTar:
		goos, arch = "linux", "amd64"
	}
	name, _ := updateTarget(channel, goos, arch, "1.2.3")
	checksumName := "checksums.txt"
	if strings.HasSuffix(name, ".exe") || strings.HasSuffix(name, ".dmg") {
		checksumName = name + ".sha256"
	}
	assets := map[string][]byte{name: body, checksumName: []byte(updateTestDigest(body) + "  " + name + "\n")}
	for key, value := range extra {
		assets[key] = value
	}
	selection := UpdateSelection{Release: "v1.2.3", CurrentVersion: "1.0.0", Channel: channel, GOOS: goos, GOARCH: arch}
	for key, value := range assets {
		selection.Assets = append(selection.Assets, UpdateReleaseAsset{Name: key, Size: int64(len(value))})
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("X-Linkgate-Token") != "" ||
			r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Range") != "" || r.Referer() != "" {
			t.Error("update request leaked credentials or tried to resume")
		}
		if intercept != nil {
			intercept(w, r)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/download/v1.2.3/") {
			t.Errorf("wrong release: %s", r.URL.Path)
		}
		value, ok := assets[filepath.Base(r.URL.Path)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(value)
	}))
	t.Cleanup(server.Close)
	fetcher := NewUpdateFetcher(UpdateManifestVerifier{})
	fetcher.releaseBase = server.URL + "/download"
	fetcher.allowURL = func(u *url.URL) bool {
		return u.Scheme == "https" && u.User == nil && u.Host == strings.TrimPrefix(server.URL, "https://")
	}
	fetcher.client = server.Client()
	fetcher.client.CheckRedirect = fetcher.checkRedirect
	fetcher.backoff = []time.Duration{time.Millisecond, time.Millisecond}
	return fetcher, selection
}

func TestUpdateFetchFullChainAndChecksumSources(t *testing.T) {
	for _, channel := range []UpdateChannel{UpdateMacOSManual, UpdateMacOSDMG, UpdateWindowsInno, UpdateLinuxDEB, UpdateLinuxRPM, UpdateLinuxTar} {
		t.Run(string(channel), func(t *testing.T) {
			body := []byte("installer-or-package")
			if channel == UpdateMacOSManual || channel == UpdateLinuxTar {
				body = updateTestArchive(t)
			}
			// A deliberately wrong total table must be ignored for DMG/EXE.
			var extra map[string][]byte
			if channel == UpdateMacOSDMG || channel == UpdateWindowsInno {
				extra = map[string][]byte{"checksums.txt": []byte("wrong source")}
			}
			fetcher, selection := updateTestFetcher(t, channel, body, extra, nil)
			verified, err := fetcher.Fetch(context.Background(), t.TempDir(), selection)
			if err != nil {
				t.Fatal(err)
			}
			if verified.Candidate.Trust != UpdateTrustSHA256 || verified.Candidate.SHA256 != updateTestDigest(body) ||
				verified.Candidate.Release != selection.Release || verified.Candidate.Channel != channel || len(verified.Files) == 0 {
				t.Fatalf("unbound candidate: %+v", verified)
			}
			for _, file := range verified.Files {
				if err := verifyUpdateFile(filepath.Join(verified.Directory, file.Name), file); err != nil {
					t.Fatal(err)
				}
				if runtime.GOOS != "windows" {
					info, _ := os.Stat(filepath.Join(verified.Directory, file.Name))
					if info.Mode().Perm() != 0o600 {
						t.Fatalf("artifact not private: %v", info.Mode())
					}
				}
			}
			if _, err := os.Stat(filepath.Join(verified.Directory, "configs")); !os.IsNotExist(err) {
				t.Fatal("archive example config was extracted")
			}
			if runtime.GOOS != "windows" {
				for _, directory := range []string{verified.Directory, filepath.Dir(verified.Directory)} {
					info, _ := os.Stat(directory)
					if info.Mode().Perm() != 0o700 {
						t.Fatal("staging directory not private")
					}
				}
			}
		})
	}
}

func TestUpdateFetchDigestRejectsWithoutRetry(t *testing.T) {
	name, _ := updateTarget(UpdateWindowsInno, "windows", "amd64", "1.2.3")
	var requests atomic.Int32
	fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, []byte("good"), nil, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".sha256") {
			fmt.Fprintf(w, "%s  %s\n", updateTestDigest([]byte("good")), name)
			return
		}
		requests.Add(1)
		_, _ = w.Write([]byte("evil"))
	})
	dataDir := t.TempDir()
	old := filepath.Join(dataDir, "old-program")
	_ = os.WriteFile(old, []byte("old-healthy"), 0o600)
	result, err := fetcher.Fetch(context.Background(), dataDir, selection)
	if updateFailureKind(err) != "digest" || requests.Load() != 1 || result.Directory != "" {
		t.Fatalf("digest failure accepted/retried: %+v %v %d", result, err, requests.Load())
	}
	contents, _ := os.ReadFile(old)
	if string(contents) != "old-healthy" {
		t.Fatal("download failure touched installation")
	}
}

func TestUpdateFetchRetriesAndRateLimit(t *testing.T) {
	for _, mode := range []string{"5xx", "eof", "exhausted", "ratelimit"} {
		t.Run(mode, func(t *testing.T) {
			body := []byte("complete-installer")
			name, _ := updateTarget(UpdateWindowsInno, "windows", "amd64", "1.2.3")
			var requests atomic.Int32
			fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, body, nil, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, ".sha256") {
					fmt.Fprintf(w, "%s  %s\n", updateTestDigest(body), name)
					return
				}
				n := requests.Add(1)
				if mode == "ratelimit" {
					w.Header().Set("Retry-After", "120")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				if n < 3 || mode == "exhausted" {
					if mode == "eof" {
						w.Header().Set("Content-Length", fmt.Sprint(len(body)))
						_, _ = w.Write(body[:3])
					} else {
						w.WriteHeader(http.StatusServiceUnavailable)
					}
					return
				}
				_, _ = w.Write(body)
			})
			result, err := fetcher.Fetch(context.Background(), t.TempDir(), selection)
			if mode == "ratelimit" {
				failure, ok := err.(*UpdateFailure)
				if !ok || failure.Kind != "ratelimit" || failure.RetryAt == nil || time.Until(*failure.RetryAt) < time.Minute || requests.Load() != 1 {
					t.Fatalf("missing cooldown: %v", err)
				}
			} else if mode == "exhausted" {
				if err == nil || requests.Load() != 3 {
					t.Fatal("retry limit not respected")
				}
			} else if err != nil || requests.Load() != 3 || result.Candidate.SHA256 != updateTestDigest(body) {
				t.Fatalf("retry did not restart and recover: %v %d", err, requests.Load())
			}
		})
	}
}

func TestUpdateFetchArchiveRejectsUnsafeEntries(t *testing.T) {
	for _, header := range []*tar.Header{
		{Name: "../escape", Typeflag: tar.TypeReg, Size: 1},
		{Name: "/absolute", Typeflag: tar.TypeReg, Size: 1},
		{Name: "config/../../escape", Typeflag: tar.TypeReg, Size: 1},
		{Name: `C:\\escape`, Typeflag: tar.TypeReg, Size: 1},
		{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../../escape"},
		{Name: "hard", Typeflag: tar.TypeLink, Linkname: "linkgate"},
		{Name: "device", Typeflag: tar.TypeChar},
		{Name: "linkgate", Typeflag: tar.TypeReg, Size: 1},
	} {
		t.Run(header.Name, func(t *testing.T) {
			fetcher, selection := updateTestFetcher(t, UpdateMacOSManual, updateTestArchive(t, header), nil, nil)
			if _, err := fetcher.Fetch(context.Background(), t.TempDir(), selection); updateFailureKind(err) != "archive" {
				t.Fatalf("unsafe archive accepted: %v", err)
			}
		})
	}
}

func TestUpdateChecksumsStrict(t *testing.T) {
	digest := strings.Repeat("a", 64)
	for _, data := range []string{
		digest + "  other\n", digest + "  target\n" + digest + "  target\n", digest + "  ../target\n",
		"not-a-checksum  target\n", digest + "  target\nmalformed", digest + " *target\n" + digest + "  other\n",
	} {
		if _, err := parseUpdateChecksums([]byte(data), "target", true); err == nil {
			t.Fatalf("accepted %q", data)
		}
	}
	if got, err := parseUpdateChecksums([]byte(digest+" *target\r\n"), "target", true); err != nil || got != digest {
		t.Fatal("valid checksum rejected")
	}
}

func TestUpdateURLPolicyAndRedirects(t *testing.T) {
	for _, raw := range []string{
		"http://github.com/jasonwentf/linkgate/releases/download/v1.0.0/a",
		"https://github.com.evil.invalid/jasonwentf/linkgate/releases/download/v1.0.0/a",
		"https://user:secret@github.com/jasonwentf/linkgate/releases/download/v1.0.0/a",
		"https://github.com:444/jasonwentf/linkgate/releases/download/v1.0.0/a",
		"https://github.com/other/repo/releases/download/v1.0.0/a",
		"https://raw.githubusercontent.com/arbitrary", "https://127.0.0.1/private",
	} {
		u, _ := url.Parse(raw)
		if officialUpdateURL(u) {
			t.Fatalf("unsafe URL accepted: %s", raw)
		}
	}
	for _, raw := range []string{
		updateReleaseURL + "/download/v1.0.0/a", "https://release-assets.githubusercontent.com/github-production-release-asset/1/a?signature=opaque",
		"https://objects.githubusercontent.com/github-production-release-asset-abc/1/a",
	} {
		u, _ := url.Parse(raw)
		if !officialUpdateURL(u) {
			t.Fatal("official asset URL rejected")
		}
	}
	fetcher := NewUpdateFetcher(UpdateManifestVerifier{})
	u, _ := url.Parse("https://release-assets.githubusercontent.com/github-production-release-asset/1/a")
	request := &http.Request{URL: u, Header: http.Header{"Authorization": {"secret"}, "Cookie": {"secret"}, "Referer": {"secret"}}}
	if fetcher.checkRedirect(request, nil) != nil || request.Header.Get("Authorization") != "" || request.Header.Get("Cookie") != "" || request.Referer() != "" {
		t.Fatal("redirect leaked headers")
	}
	if fetcher.checkRedirect(request, make([]*http.Request, 5)) == nil {
		t.Fatal("unbounded redirect chain")
	}
	var destinationCalls atomic.Int32
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { destinationCalls.Add(1) }))
	defer destination.Close()
	fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, []byte("body"), nil, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destination.URL, http.StatusFound)
	})
	if _, err := fetcher.Fetch(context.Background(), t.TempDir(), selection); updateFailureKind(err) != "redirect" || destinationCalls.Load() != 0 {
		t.Fatalf("foreign redirect followed: %v", err)
	}
}

func TestUpdateAnonymousProxy(t *testing.T) {
	if os.Getenv("LINKGATE_UPDATE_PROXY_TEST") == "1" {
		u, _ := url.Parse("https://releases.example.invalid/asset")
		proxy, err := anonymousUpdateProxy(&http.Request{URL: u})
		if err != nil || proxy == nil || proxy.User != nil || proxy.Hostname() != "proxy.example.invalid" {
			t.Fatal("HTTPS_PROXY unsupported or credentials retained")
		}
		return
	}
	command := exec.Command(os.Args[0], "-test.run=^TestUpdateAnonymousProxy$")
	for _, entry := range os.Environ() {
		key := strings.ToLower(strings.SplitN(entry, "=", 2)[0])
		if key != "https_proxy" && key != "http_proxy" && key != "no_proxy" {
			command.Env = append(command.Env, entry)
		}
	}
	command.Env = append(command.Env, "LINKGATE_UPDATE_PROXY_TEST=1", "HTTPS_PROXY=http://user:secret@proxy.example.invalid:8080", "NO_PROXY=")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("proxy child failed: %v %s", err, output)
	}
}

func TestUpdateManifestVerification(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	name, _ := updateTarget(UpdateWindowsInno, "windows", "amd64", "1.2.3")
	body := []byte("signed-installer")
	candidate := UpdateCandidate{Release: "v1.2.3", Version: "1.2.3", Channel: UpdateWindowsInno, GOOS: "windows", GOARCH: "amd64",
		AssetName: name, Size: int64(len(body)), SHA256: updateTestDigest(body), Trust: UpdateTrustSHA256}
	manifest := UpdateManifest{SchemaVersion: 1, Release: "v1.2.3", Version: "1.2.3", MinimumVersion: "1.0.0", KeyID: "release-1",
		Assets: []UpdateManifestAsset{{Channel: candidate.Channel, GOOS: candidate.GOOS, GOARCH: candidate.GOARCH, Name: name, Size: candidate.Size, SHA256: candidate.SHA256}}}
	sign := func(m UpdateManifest) []byte {
		payload, _ := UpdateManifestSigningBytes(m)
		m.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(private, payload))
		data, _ := json.Marshal(m)
		return data
	}
	verifier := UpdateManifestVerifier{Keys: map[string]ed25519.PublicKey{"release-1": public}}
	data := sign(manifest)
	if minimum, err := verifier.Verify(data, candidate, "1.0.0"); err != nil || minimum != "1.0.0" {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	for _, mode := range []string{"tamper", "unknown-key", "release", "size", "digest", "architecture", "channel", "filename", "minimum", "schema", "unsigned"} {
		t.Run(mode, func(t *testing.T) {
			m := manifest
			m.Assets = append([]UpdateManifestAsset(nil), manifest.Assets...)
			switch mode {
			case "unknown-key":
				m.KeyID = "unknown"
			case "release":
				m.Release = "v1.2.2"
			case "size":
				m.Assets[0].Size++
			case "digest":
				m.Assets[0].SHA256 = strings.Repeat("b", 64)
			case "architecture":
				m.Assets[0].GOARCH = "arm64"
			case "channel":
				m.Assets[0].Channel = UpdateMacOSDMG
			case "filename":
				m.Assets[0].Name = "other.exe"
			case "minimum":
				m.MinimumVersion = "1.1.0"
			case "schema":
				m.SchemaVersion = 2
			}
			invalid := sign(m)
			if mode == "tamper" {
				invalid = bytes.Replace(invalid, []byte("1.0.0"), []byte("0.0.0"), 1)
			}
			if mode == "unsigned" {
				invalid, _ = json.Marshal(m)
			}
			if _, err := verifier.Verify(invalid, candidate, "1.0.0"); err == nil {
				t.Fatal("invalid signed manifest accepted")
			}
		})
	}
	fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, body, map[string][]byte{UpdateManifestName: data}, nil)
	fetcher.verifier = verifier
	verified, err := fetcher.Fetch(context.Background(), t.TempDir(), selection)
	if err != nil || verified.Candidate.Trust != UpdateTrustSigned || verified.Candidate.MinimumVersion != "1.0.0" {
		t.Fatalf("signed full chain failed: %+v %v", verified, err)
	}
	fetcher.verifier = UpdateManifestVerifier{}
	if _, err := fetcher.Fetch(context.Background(), t.TempDir(), selection); updateFailureKind(err) != "signature" {
		t.Fatal("invalid present signature downgraded")
	}
	fetcher, selection = updateTestFetcher(t, UpdateWindowsInno, body, nil, nil)
	fetcher.verifier.RequireSigned = true
	if _, err := fetcher.Fetch(context.Background(), t.TempDir(), selection); updateFailureKind(err) != "signature_required" {
		t.Fatal("required missing manifest downgraded")
	}
}

func TestUpdateFetchSingleDirectoryIsolation(t *testing.T) {
	fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, []byte("body"), nil, nil)
	var wg sync.WaitGroup
	dataDir := t.TempDir()
	for range 4 {
		wg.Go(func() {
			if _, err := fetcher.Fetch(context.Background(), dataDir, selection); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}
