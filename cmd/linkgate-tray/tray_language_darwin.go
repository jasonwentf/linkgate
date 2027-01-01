//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework Cocoa
#include <stdint.h>
#include <stdlib.h>
char *linkgate_tray_language_load(void);
void linkgate_tray_language_save(const char *value);
char *linkgate_tray_preferred_languages(void);
void linkgate_enqueue_confirmation(uint64_t ticket, const char *title, const char *body, const char *cancel, const char *confirm);
*/
import "C"

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unsafe"
)

const darwinConfirmationLimit = 60 * time.Second

var errDarwinConfirmationBusy = errors.New("another macOS confirmation is still pending")

// A request owns the single native slot until AppKit acknowledges that its
// queued block or modal window is gone. Timing out a Go caller does not allow
// an unresponsive main thread to accumulate more windows or queued requests.
type darwinConfirmations struct {
	mu      sync.Mutex
	next    uint64
	pending *darwinConfirmation
}

type darwinConfirmation struct {
	ticket   uint64
	ctx      context.Context
	deadline time.Time
	done     chan darwinConfirmationResult
}

type darwinConfirmationResult struct {
	confirmed bool
	busy      bool
}

func (r *darwinConfirmation) err() error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	// Use the monotonic deadline even if the context timer hasn't fired yet.
	if !time.Now().Before(r.deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func (b *darwinConfirmations) confirm(ctx context.Context, enqueue func(uint64)) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, darwinConfirmationLimit)
	defer cancel()
	deadline, _ := ctx.Deadline()
	r := &darwinConfirmation{ctx: ctx, deadline: deadline, done: make(chan darwinConfirmationResult, 1)}
	b.mu.Lock()
	if err := r.err(); err != nil {
		b.mu.Unlock()
		return false, err
	}
	if b.pending != nil {
		b.mu.Unlock()
		return false, errDarwinConfirmationBusy
	}
	b.next++
	r.ticket = b.next
	b.pending = r
	b.mu.Unlock()

	enqueue(r.ticket) // Must queue work without waiting on AppKit.
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case result := <-r.done:
		if err := r.err(); err != nil {
			return false, err
		}
		if result.busy {
			return false, errDarwinConfirmationBusy
		}
		return result.confirmed, nil
	}
}

func (b *darwinConfirmations) active(ticket uint64) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pending != nil && b.pending.ticket == ticket && b.pending.err() == nil
}

func (b *darwinConfirmations) finish(ticket uint64, result darwinConfirmationResult) {
	b.mu.Lock()
	defer b.mu.Unlock()
	r := b.pending
	if r == nil || r.ticket != ticket {
		return
	}
	b.pending = nil
	if r.err() == nil {
		r.done <- result // Buffered: never wait on the tray or recovery goroutine.
	}
}

var darwinDialogs darwinConfirmations

//export linkgate_confirmation_active
func linkgate_confirmation_active(ticket C.uint64_t) C.int {
	if darwinDialogs.active(uint64(ticket)) {
		return 1
	}
	return 0
}

//export linkgate_confirmation_finished
func linkgate_confirmation_finished(ticket C.uint64_t, confirmed, busy C.int) {
	darwinDialogs.finish(uint64(ticket), darwinConfirmationResult{confirmed != 0, busy != 0})
}

// confirmDarwinDialog is shared by native tray confirmations. Invoke it on a
// Go worker, not the Cocoa main thread or the tray event loop. The deadline
// includes the dispatch queue; an explicit, timely affirmative click is the
// only success, and a dismissed or canceled window never grants permission.
func confirmDarwinDialog(ctx context.Context, text trayDialogCopy) (bool, error) {
	return darwinDialogs.confirm(ctx, func(ticket uint64) {
		title, body, cancel, confirm := C.CString(text.title), C.CString(text.body), C.CString(text.cancel), C.CString(text.confirm)
		defer C.free(unsafe.Pointer(title))
		defer C.free(unsafe.Pointer(body))
		defer C.free(unsafe.Pointer(cancel))
		defer C.free(unsafe.Pointer(confirm))
		C.linkgate_enqueue_confirmation(C.uint64_t(ticket), title, body, cancel, confirm)
	})
}

func takeTrayCString(value *C.char) string {
	defer C.free(unsafe.Pointer(value))
	return C.GoString(value)
}

func init() {
	loadTrayLanguage = func() trayLanguageStore {
		return trayLanguageStore{
			load: func() string { return takeTrayCString(C.linkgate_tray_language_load()) },
			save: func(value string) {
				text := C.CString(value)
				defer C.free(unsafe.Pointer(text))
				C.linkgate_tray_language_save(text)
			},
			preferred: func() []string {
				return strings.Split(takeTrayCString(C.linkgate_tray_preferred_languages()), "\n")
			},
		}
	}
	confirmDarwinStopDialog = func(ctx context.Context) (bool, error) {
		confirmed, err := confirmDarwinDialog(ctx, darwinStopCopy())
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			err = errors.New(trayCopy("停止确认已超时", "The stop confirmation timed out"))
		case errors.Is(err, errDarwinConfirmationBusy):
			err = errors.New(trayCopy("另一个 macOS 确认尚未关闭", "Another macOS confirmation is still pending"))
		}
		return confirmed, err
	}
}
