//go:build darwin || windows

package main

import (
	"sync"
	"time"
)

const installedPanelWait = 10 * time.Second

type panelOpenFailure int

const (
	panelBackendUnavailable panelOpenFailure = iota
	panelBrowserUnavailable
	panelUpdateInProgress
)

// The native callback only enqueues intent. The tray loop owns the deadline,
// connection and verification; only a fresh intent can start a new attempt.
type installedPanelRequest struct {
	wake   chan struct{}
	verify func(*tray) (string, error)
	open   func(string) error
	warn   func(panelOpenFailure)
	now    func() time.Time

	mu          sync.Mutex
	pending     bool
	ignoreUntil time.Time
	deadline    time.Time // tray loop only
}

func (r *installedPanelRequest) claim(now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.pending || now.Before(r.ignoreUntil) {
		return false
	}
	r.pending = true
	return true
}

func (r *installedPanelRequest) request(now time.Time) {
	if r.claim(now) {
		r.wake <- struct{}{} // capacity one; pending prevents a second producer
	}
}

func (r *installedPanelRequest) begin(now time.Time) { r.deadline = now.Add(installedPanelWait) }

func (r *installedPanelRequest) finish(now time.Time) {
	r.deadline = time.Time{}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = false
	r.ignoreUntil = now.Add(panelTapCooldown)
}

func (r *installedPanelRequest) advance(t *tray, updating bool) {
	if r.deadline.IsZero() {
		return
	}
	if updating {
		r.finish(r.now())
		r.warn(panelUpdateInProgress)
		return
	}
	if !r.now().Before(r.deadline) {
		r.finish(r.now())
		r.warn(panelBackendUnavailable)
		return
	}
	if !t.connected {
		return
	}
	target, err := r.verify(t)
	if err != nil {
		return // Retry ownership/readiness only; never retry dispatch to the browser.
	}
	if !r.now().Before(r.deadline) {
		r.finish(r.now())
		r.warn(panelBackendUnavailable)
		return
	}
	err = r.open(target)
	// Keep the gate closed throughout a slow Launch Services handoff.
	r.finish(r.now())
	if err != nil {
		r.warn(panelBrowserUnavailable)
	}
}
