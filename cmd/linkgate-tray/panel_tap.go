//go:build darwin || windows

package main

import (
	"sync/atomic"
	"time"

	"fyne.io/systray"
)

const panelTapCooldown = 600 * time.Millisecond

// The tray loop publishes the enabled menu item; only the native callback
// touches last. A nil target means the item is not ready or the tray is exiting.
type panelTap struct {
	target atomic.Pointer[systray.MenuItem]
	last   time.Time
}

func (p *panelTap) click(now time.Time) {
	item := p.target.Load()
	if item == nil || (!p.last.IsZero() && now.Sub(p.last) < panelTapCooldown) {
		return
	}
	// Match systray's own nonblocking delivery, including dropping a click
	// when the menu listener cannot receive it.
	select {
	case item.ClickedCh <- struct{}{}:
		p.last = now
	default:
	}
}
