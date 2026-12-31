//go:build darwin || windows

package main

import (
	"context"
	"testing"
	"time"

	"fyne.io/systray"
)

func TestPanelTapUsesExistingMenuAction(t *testing.T) {
	menu := &systray.MenuItem{ClickedCh: make(chan struct{}, 2)}
	var tap panelTap
	start := time.Unix(1, 0)
	tap.click(start) // Not ready: do not enqueue a click for later.
	if len(menu.ClickedCh) != 0 || !tap.last.IsZero() {
		t.Fatal("tap accepted before the menu was enabled")
	}
	tap.target.Store(menu)
	tap.click(start)
	tap.click(start.Add(panelTapCooldown - time.Millisecond))
	if len(menu.ClickedCh) != 1 {
		t.Fatal("short repeat was not dropped")
	}
	tap.click(start.Add(panelTapCooldown))
	tap.target.Store(nil)
	tap.click(start.Add(2 * panelTapCooldown))
	if len(menu.ClickedCh) != 2 || tap.last != start.Add(panelTapCooldown) {
		t.Fatal("later tap did not dispatch or disabled tap did")
	}

	// The synthetic tap and the native click reach the same capture branch.
	v := tray{mPanel: &trayMenuRow{ClickedCh: menu.ClickedCh}, mRetry: &trayMenuRow{}, mReload: &trayMenuRow{},
		mConfig: &trayMenuRow{}, mUpdate: &trayMenuRow{}, mUpdateAction: &trayMenuRow{}, mRelease: &trayMenuRow{}, mQuit: &trayMenuRow{}}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	actions := v.captureClicks(ctx)
	for range 2 {
		select {
		case action := <-actions:
			if action != showPanel {
				t.Fatalf("unexpected menu action %v", action)
			}
		case <-ctx.Done():
			t.Fatal("tap did not reach the menu dispatcher")
		}
	}
}

func TestPanelTapDropsClickWhenMenuListenerBusy(t *testing.T) {
	menu := &systray.MenuItem{ClickedCh: make(chan struct{})}
	var tap panelTap
	tap.target.Store(menu)
	tap.click(time.Now()) // Like the real channel, unbuffered and without a receiver.
	if !tap.last.IsZero() {
		t.Fatal("an undelivered click started the cooldown")
	}
}
