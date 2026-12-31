//go:build darwin || windows

package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"time"
)

func (t *tray) clientSettingsChanged() bool {
	a, s := t.activeSettings, t.settings
	return a.adminAddr != s.adminAddr || a.dataDir != s.dataDir || a.tokenFile != s.tokenFile
}

// Saved settings and the last authenticated client have separate lifetimes.
// Try the established tuple first; only a successful authenticated status can
// promote a candidate. The verifier independently checks each request target.
func (t *tray) pollConnection() (*status, error) {
	if !t.keepAuthenticated {
		if t.settings.configErr != nil {
			return nil, t.settings.configErr
		}
		return t.cli.status()
	}
	var activeErr error
	if t.activeGeneration != "" {
		st, err := statusForConfig(t.cli, t.activeSettings.configPath)
		if err == nil {
			return st, nil
		}
		activeErr = err
		if t.migrateConnection != nil {
			if migrated, err := t.migrateConnection(t); err == nil {
				return migrated, nil
			} else {
				activeErr = errors.Join(activeErr, err)
			}
		}
	}
	if t.prepareCandidate == nil {
		return nil, errors.New("管理凭据来源未核实")
	}
	fresh, generation, transport, err := t.prepareCandidate(context.Background(), t.settings, t.activeGeneration)
	if err != nil {
		return nil, errors.Join(activeErr, err)
	}
	if generation == "" || generation == t.activeGeneration || transport == nil {
		return nil, errors.New("尚未核实新内核进程代")
	}
	candidate := *t.cli
	candidate.base, candidate.token, candidate.transport = "http://"+fresh.adminAddr, fresh.token, transport
	candidate.http = candidate.withTimeout(1500 * time.Millisecond)
	defer candidate.http.CloseIdleConnections()
	st, err := statusForConfig(&candidate, fresh.configPath)
	if err != nil {
		return nil, errors.Join(err, activeErr)
	}
	t.activeSettings, t.activeGeneration, *t.cli = fresh, generation, candidate
	return st, nil
}

func (t *tray) pollOnce() (*status, error) {
	if t.keepAuthenticated {
		return t.pollConnection()
	}
	return t.cli.status() // preserve Windows -once with explicit address/token even when YAML is unavailable
}

func statusForConfig(c *client, config string) (*status, error) {
	st, err := c.status()
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(config)
	if err != nil {
		return nil, err
	}
	want, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(st.ConfigPath) {
		return nil, fmt.Errorf("内核配置来源未核实")
	}
	got, err := filepath.EvalSymlinks(st.ConfigPath)
	if err != nil || got != want {
		return nil, fmt.Errorf("内核配置来源不匹配")
	}
	return st, nil
}
