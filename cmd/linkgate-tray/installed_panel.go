//go:build darwin || windows

package main

import (
	"context"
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

type installedPanelResumeResult struct {
	started, alreadyLoaded, canceled bool
	err                              error
}

// The native callback only enqueues intent. The tray loop owns the deadline,
// connection and verification; only a fresh intent can start a new attempt.
type installedPanelRequest struct {
	wake       chan struct{}
	verify     func(*tray) (string, error)
	open       func(string) error
	warn       func(panelOpenFailure)
	warnResume func(error)
	resume     func(*tray) (func(context.Context) installedPanelResumeResult, error)
	now        func() time.Time

	mu          sync.Mutex
	pending     bool
	trusted     bool // a native foreground event can strengthen a queued fallback
	ignoreUntil time.Time
	deadline    time.Time // tray loop only
	resuming    bool      // tray loop only
	resumeTried bool      // tray loop only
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

func (r *installedPanelRequest) request(now time.Time) { r.requestForeground(now, false) }

func (r *installedPanelRequest) requestForeground(now time.Time, trusted bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if now.Before(r.ignoreUntil) {
		return
	}
	if r.pending {
		if !r.trusted && trusted {
			r.trusted = true
			select {
			case r.wake <- struct{}{}:
			default:
			}
		}
		return
	}
	r.pending, r.trusted = true, trusted
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *installedPanelRequest) begin(now time.Time) {
	if r.deadline.IsZero() {
		r.deadline = now.Add(installedPanelWait)
	}
}

// Called only on the tray loop. Capture settings before handing off; the
// confirmation worker never touches mutable tray state while the dialog is open.
func (r *installedPanelRequest) startResume(ctx context.Context, t *tray, result chan<- installedPanelResumeResult) bool {
	r.mu.Lock()
	trusted := r.pending && r.trusted
	r.mu.Unlock()
	if r.resuming {
		return true
	}
	if t.connected || !trusted || r.resumeTried || r.resume == nil {
		return false
	}
	r.resumeTried = true
	work, err := r.resume(t)
	if err != nil {
		r.finish(r.now())
		r.warnResume(err)
		return true
	}
	r.deadline = time.Time{}
	r.resuming = true
	go func() { result <- work(ctx) }()
	return true
}

func (r *installedPanelRequest) resumePending() bool {
	return r != nil && (r.resuming || r.resumeTried)
}

func (r *installedPanelRequest) completeResume(result installedPanelResumeResult) bool {
	r.resuming = false
	if result.started || result.alreadyLoaded {
		// The request remains pending; periodic refresh stays read-only until
		// verification, timeout, or an update ends it.
		r.begin(r.now())
		return true
	}
	r.finish(r.now())
	if !result.canceled && result.err != nil {
		r.warnResume(result.err)
	}
	return false
}

func (r *installedPanelRequest) finish(now time.Time) {
	r.deadline = time.Time{}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending, r.trusted = false, false
	r.resumeTried = false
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
