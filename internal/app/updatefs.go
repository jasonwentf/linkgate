package app

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const updateMaxStagedSize int64 = 2 << 30

// Enforced while holding the transaction lock. Retained recovery sets are never
// automatically deleted to make room; a full staging area fails closed.
func checkUpdateSpace(root string, reserve int64) error {
	if reserve < 0 || reserve > updateMaxStagedSize {
		return updateFailure("quota")
	}
	remaining, entries := updateMaxStagedSize-reserve, 0
	err := filepath.WalkDir(root, func(filename string, entry fs.DirEntry, err error) error {
		entries++
		if err != nil || entries > 10000 {
			return updateFailure("quota")
		}
		if entry.Type().IsRegular() {
			info, err := entry.Info()
			if err != nil || info.Size() > remaining {
				return updateFailure("quota")
			}
			remaining -= info.Size()
		}
		return nil
	})
	if err != nil {
		return updateFailure("quota")
	}
	return nil
}

func updateDirectory(dataDir string) string { return filepath.Join(ExpandPath(dataDir), "updates") }

func prepareUpdateDirectory(dataDir string) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		return "", updateFailure("storage")
	}
	root, err := filepath.Abs(updateDirectory(dataDir))
	if err != nil || os.MkdirAll(filepath.Dir(root), 0o700) != nil {
		return "", updateFailure("storage")
	}
	if err := os.Mkdir(root, 0o700); err != nil && !os.IsExist(err) {
		return "", updateFailure("storage")
	}
	if secureUpdatePath(root, true) != nil {
		return "", updateFailure("storage")
	}
	return root, nil
}

// Only direct children of the private update directory are accepted. The
// platform may allocate a snapshot here, but cannot journal arbitrary paths.
func updateChildDirectory(root, directory, prefix string) bool {
	absolute, err := filepath.Abs(directory)
	if err != nil || filepath.Dir(absolute) != root || !strings.HasPrefix(filepath.Base(absolute), prefix) {
		return false
	}
	info, err := os.Lstat(absolute)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}
