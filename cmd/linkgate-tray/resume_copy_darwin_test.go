//go:build darwin && cgo

package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestResumeDarwinDialogUsesCurrentLanguageAndDeadline(t *testing.T) {
	original := trayEnglish.Load()
	t.Cleanup(func() { trayEnglish.Store(original) })
	for _, english := range []bool{false, true} {
		trayEnglish.Store(english)
		var stages []string
		snapshot := new(darwinResumeSnapshot)
		result := resumeWithDarwinDialog(context.Background(), func(_ context.Context, confirmed *darwinResumeSnapshot) (*darwinResumeSnapshot, error) {
			if confirmed == nil {
				stages = append(stages, "inspect")
			} else if confirmed != snapshot {
				t.Fatal("start did not recheck the inspected snapshot")
			} else {
				stages = append(stages, "start")
			}
			return snapshot, nil
		}, func(decision context.Context, copy trayDialogCopy) (bool, error) {
			stages = append(stages, "confirm")
			if deadline, ok := decision.Deadline(); !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 30*time.Second {
				t.Fatalf("resume confirmation deadline = %v, present = %v", deadline, ok)
			}
			if english {
				if copy.title != "Start the Linkgate Service and Open the Panel?" || !strings.Contains(copy.body, "connection is verified") || copy.cancel != "Cancel" || copy.confirm != "Start" {
					t.Fatalf("English confirmation: %+v", copy)
				}
			} else if copy.title != "启动 Linkgate 后台并打开面板？" || !strings.Contains(copy.body, "连接核实") || copy.cancel != "取消" || copy.confirm != "启动" {
				t.Fatalf("Chinese confirmation: %+v", copy)
			}
			return true, nil
		})
		if !result.started || result.err != nil || !slices.Equal(stages, []string{"inspect", "confirm", "start"}) {
			t.Fatalf("resume sequence: %v, %+v", stages, result)
		}
	}
}

func TestResumeDarwinDialogFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name    string
		confirm func(context.CancelFunc) (bool, error)
	}{
		{"default cancel", func(context.CancelFunc) (bool, error) { return false, nil }},
		{"expired in queue", func(context.CancelFunc) (bool, error) { return false, context.DeadlineExceeded }},
		{"shared slot busy", func(context.CancelFunc) (bool, error) { return false, errDarwinConfirmationBusy }},
		{"late affirmative", func(cancel context.CancelFunc) (bool, error) { cancel(); return true, nil }},
		{"affirmative with an error", func(context.CancelFunc) (bool, error) { return true, errors.New("unexpected") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := resumeWithDarwinDialog(ctx, func(_ context.Context, confirmed *darwinResumeSnapshot) (*darwinResumeSnapshot, error) {
				if confirmed != nil {
					t.Fatal("dismissed or invalid confirmation attempted to start the service")
				}
				return new(darwinResumeSnapshot), nil
			}, func(context.Context, trayDialogCopy) (bool, error) { return tc.confirm(cancel) })
			if result.started || !result.canceled || result.err != nil {
				t.Fatalf("did not fail closed: %+v", result)
			}
		})
	}
}

func TestResumeDarwinWarningReasonsAreBilingualAndRedacted(t *testing.T) {
	original := trayEnglish.Load()
	t.Cleanup(func() { trayEnglish.Store(original) })
	reasons := []error{errDarwinResumeOwner, errDarwinResumeConfig, errDarwinResumeUninstall, errDarwinResumeDisabled, errDarwinResumeBusy, errDarwinResumeConflict, errDarwinResumeMissing, errDarwinResumeChanged, errDarwinResumeLaunch, errDarwinTrayInstallLock}
	for _, err := range reasons {
		wrapped := fmt.Errorf("fixture user value: %w", err)
		trayEnglish.Store(false)
		zh := darwinResumeWarningCopy(wrapped)
		trayEnglish.Store(true)
		en := darwinResumeWarningCopy(wrapped)
		if zh.title != "未能启动 Linkgate 后台" || zh.confirm != "好" || zh.body != err.Error() || en.title != "Couldn’t Start the Linkgate Service" || en.confirm != "OK" || en.body == "" || en.body == zh.body || strings.Contains(en.body, "fixture user value") {
			t.Fatalf("reason %v: zh=%+v en=%+v", err, zh, en)
		}
	}
	for _, english := range []bool{false, true} {
		trayEnglish.Store(english)
		copy := darwinResumeWarningCopy(errors.New("fixture user value"))
		if copy.body == "" || strings.Contains(copy.body, "fixture user value") {
			t.Fatalf("unexpected diagnostic was passed to AppKit: %+v", copy)
		}
	}
}
