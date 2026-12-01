//go:build darwin || windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const trayLogMaxSize = 1 << 20

func newWindowsTrayLogger() func(string, ...any) {
	root := os.Getenv("LOCALAPPDATA")
	if root == "" {
		return func(string, ...any) {}
	}
	return newTrayFileLogger(filepath.Join(root, "Linkgate", "logs", "tray.log"))
}

func newTrayFileLogger(path string) func(string, ...any) {
	var mu sync.Mutex
	return func(format string, args ...any) {
		line := fmt.Sprintf("%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
		mu.Lock()
		defer mu.Unlock()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
		if err != nil {
			return
		}
		defer f.Close()
		if info, err := f.Stat(); err == nil && info.Size()+int64(len(line)) > trayLogMaxSize {
			if os.Truncate(path, 0) != nil {
				return
			}
		}
		_, _ = f.WriteString(line)
	}
}
