package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type updateTimeoutTransport struct{ calls int }

func (t *updateTimeoutTransport) RoundTrip(*http.Request) (*http.Response, error) {
	t.calls++
	return nil, context.DeadlineExceeded
}

func TestUpdateTimeoutRetryAndFailedStageCleanup(t *testing.T) {
	fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, []byte("program"), nil, nil)
	transport := &updateTimeoutTransport{}
	fetcher.client.Transport = transport
	dataDir := t.TempDir()
	if _, err := fetcher.Fetch(context.Background(), dataDir, selection); updateFailureKind(err) != "network" || transport.calls != 3 {
		t.Fatalf("timeout retry limit failed: %v calls=%d", err, transport.calls)
	}
	entries, err := os.ReadDir(updateDirectory(dataDir))
	if err != nil || len(entries) != 0 {
		t.Fatal("failed scratch artifacts retained")
	}
}

func TestUpdateStagingQuota(t *testing.T) {
	root, err := prepareUpdateDirectory(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "retained-snapshot"), make([]byte, 200), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := checkUpdateSpace(root, updateMaxStagedSize-100); updateFailureKind(err) != "quota" {
		t.Fatal("retained staging quota ignored")
	}
	if err := checkUpdateSpace(root, updateMaxStagedSize-200); err != nil {
		t.Fatal("exact staging budget rejected")
	}
	if err := checkUpdateSpace(root, updateMaxStagedSize+1); updateFailureKind(err) != "quota" {
		t.Fatal("oversized reservation accepted")
	}
}

func TestUpdateSelectionAndSizeBoundsBeforeNetwork(t *testing.T) {
	for _, mode := range []string{"oversized", "zero-size", "metadata-oversized", "missing-sidecar", "draft", "prerelease", "downgrade", "wrong-architecture", "duplicate-asset"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			fetcher, selection := updateTestFetcher(t, UpdateWindowsInno, []byte("program"), nil, func(http.ResponseWriter, *http.Request) { calls++ })
			switch mode {
			case "oversized", "zero-size", "metadata-oversized", "missing-sidecar":
				for index := range selection.Assets {
					asset := &selection.Assets[index]
					if strings.HasSuffix(asset.Name, ".exe") {
						if mode == "oversized" {
							asset.Size = updateMaxAssetSize + 1
						}
						if mode == "zero-size" {
							asset.Size = 0
						}
					} else {
						if mode == "metadata-oversized" {
							asset.Size = updateMaxMetadataSize + 1
						}
						if mode == "missing-sidecar" {
							asset.Name = "checksums.txt"
						}
					}
				}
			case "draft":
				selection.Draft = true
			case "prerelease":
				selection.Prerelease = true
			case "downgrade":
				selection.CurrentVersion = "2.0.0"
			case "wrong-architecture":
				selection.GOARCH = "arm64"
			case "duplicate-asset":
				selection.Assets = append(selection.Assets, selection.Assets[0])
			}
			if _, err := fetcher.Fetch(context.Background(), t.TempDir(), selection); err == nil || calls != 0 {
				t.Fatalf("unsafe selection fetched: %v calls=%d", err, calls)
			}
		})
	}
}

func TestUpdateArchiveBoundsAndMissingFiles(t *testing.T) {
	for _, mode := range []string{"large-entry", "missing-tray", "truncated-gzip", "alias-name"} {
		t.Run(mode, func(t *testing.T) {
			var archive bytes.Buffer
			gz := gzip.NewWriter(&archive)
			writer := tar.NewWriter(gz)
			name, size := "linkgate", int64(4)
			if mode == "large-entry" {
				size = updateMaxAssetSize + 1
			}
			if mode == "alias-name" {
				name = "./linkgate"
			}
			if err := writer.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: size}); err != nil {
				t.Fatal(err)
			}
			if mode != "large-entry" {
				_, _ = writer.Write([]byte("data"))
			}
			_ = writer.Close()
			_ = gz.Close()
			body := archive.Bytes()
			if mode == "truncated-gzip" {
				body = body[:len(body)-6]
			}
			fetcher, selection := updateTestFetcher(t, UpdateMacOSManual, body, nil, nil)
			if _, err := fetcher.Fetch(context.Background(), t.TempDir(), selection); updateFailureKind(err) != "archive" {
				t.Fatalf("unsafe/incomplete archive accepted: %v", err)
			}
		})
	}
}

func TestUpdateStorageRejectsSymlinkRootAndStage(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs Windows developer-mode privileges")
	}
	dataDir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, updateDirectory(dataDir)); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenUpdateTransaction(dataDir, nil); err == nil {
		t.Fatal("symlink update root accepted")
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 0 {
		t.Fatal("symlink target modified")
	}
	f := newUpdateTransactionFixture(t)
	verified := f.tx.Journal().Verified
	file := verified.Files[0]
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, []byte("new-program"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Rename the generated staged file rather than deleting a fixture.
	staged := filepath.Join(verified.Directory, file.Name)
	if err := os.Rename(staged, staged+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, staged); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tx.Verified(); err == nil {
		t.Fatal("symlink staged program accepted")
	}
}

func TestUpdateRecoveryRejectsHalfRestoredPair(t *testing.T) {
	f := newUpdateTransactionFixture(t)
	f.prepareSnapshot(t)
	if err := f.tx.StartSwitch(); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(f.dataDir, "installed-tray")
	_ = os.WriteFile(f.live, []byte("new-program"), 0o600)
	_ = os.WriteFile(other, []byte("new-tray"), 0o600)
	hooks := UpdateRecoveryHooks{
		Observe: func(context.Context, UpdateJournal) (UpdateRecoveryObservation, error) {
			program, _ := os.ReadFile(f.live)
			tray, _ := os.ReadFile(other)
			return UpdateRecoveryObservation{OriginalFiles: string(program) == "old-program" && string(tray) == "old-tray", OriginalRuntime: true}, nil
		},
		Restore: func(context.Context, UpdateJournal) error {
			// Simulate a nominally successful platform callback that restored
			// only one file. The core must not announce a completed rollback.
			return os.WriteFile(f.live, []byte("old-program"), 0o600)
		},
	}
	if err := f.tx.Recover(context.Background(), hooks); updateFailureKind(err) != "manual_repair" || f.tx.Journal().Failure != "restore_incomplete" {
		t.Fatalf("half-restored pair concealed: %v", err)
	}
}
