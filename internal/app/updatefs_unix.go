//go:build darwin || linux || freebsd || openbsd || netbsd || dragonfly

package app

import (
	"os"
	"syscall"
)

func secureUpdatePath(filename string, directory bool) error {
	info, err := os.Lstat(filename)
	if err != nil || info.Mode()&os.ModeSymlink != 0 ||
		(directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		return updateFailure("storage")
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) {
		return updateFailure("storage")
	}
	mode := os.FileMode(0o600)
	if directory {
		mode = 0o700
	}
	if os.Chmod(filename, mode) != nil {
		return updateFailure("storage")
	}
	return nil
}

func lockUpdateFile(file *os.File) error {
	if syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return updateFailure("busy")
	}
	return nil
}

func unlockUpdateFile(file *os.File) { _ = syscall.Flock(int(file.Fd()), syscall.LOCK_UN) }

func replaceUpdateJournal(from, to string) error { return os.Rename(from, to) }

func syncUpdateDirectory(directory string) error {
	file, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer file.Close()
	return file.Sync()
}
