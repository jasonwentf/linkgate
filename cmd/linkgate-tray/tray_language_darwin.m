//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#include <stdint.h>
#include <string.h>

static NSString * const languageKey = @"TrayLanguage";

static NSUserDefaults *trayDefaults(void) {
    // One app-private domain for the DMG bundle and standalone tray. Do not
    // set AppleLanguages or affect any other application or the web panel.
    static NSUserDefaults *defaults;
    static dispatch_once_t once;
    dispatch_once(&once, ^{
        defaults = [[NSUserDefaults alloc] initWithSuiteName:@"dev.linkgate.tray.preferences"];
    });
    return defaults;
}

char *linkgate_tray_language_load(void) {
    @autoreleasepool {
        return strdup([trayDefaults() stringForKey:languageKey].UTF8String ?: "");
    }
}

void linkgate_tray_language_save(const char *value) {
    @autoreleasepool {
        [trayDefaults() setObject:[NSString stringWithUTF8String:value] forKey:languageKey];
    }
}

char *linkgate_tray_preferred_languages(void) {
    @autoreleasepool {
        return strdup([[NSLocale preferredLanguages] componentsJoinedByString:@"\n"].UTF8String ?: "");
    }
}

extern int linkgate_confirmation_active(uint64_t ticket);
extern void linkgate_confirmation_finished(uint64_t ticket, int confirmed, int busy);

void linkgate_enqueue_confirmation(uint64_t ticket, const char *title, const char *body, const char *cancel, const char *confirm) {
    @autoreleasepool {
        // Keep independent copies; the Go caller frees its buffers on return.
        NSString *message = [NSString stringWithUTF8String:title];
        NSString *detail = [NSString stringWithUTF8String:body];
        NSString *cancelTitle = [NSString stringWithUTF8String:cancel];
        NSString *confirmTitle = [NSString stringWithUTF8String:confirm];
        dispatch_async(dispatch_get_main_queue(), ^{
            @autoreleasepool {
                if (!linkgate_confirmation_active(ticket)) {
                    linkgate_confirmation_finished(ticket, 0, 0);
                    return;
                }
                if (NSApp.modalWindow != nil) {
                    linkgate_confirmation_finished(ticket, 0, 1);
                    return;
                }

                NSAlert *alert = [[NSAlert alloc] init];
                alert.alertStyle = NSAlertStyleWarning;
                alert.messageText = message;
                alert.informativeText = detail;
                NSButton *cancelButton = [alert addButtonWithTitle:cancelTitle];
                [alert addButtonWithTitle:confirmTitle].keyEquivalent = @"";
                // Return and Escape cancel; acceptance has no default key.
                cancelButton.keyEquivalent = @"\r";
                NSWindow *window = alert.window;
                [window setDefaultButtonCell:(NSButtonCell *)cancelButton.cell];
                id escape = [NSEvent addLocalMonitorForEventsMatchingMask:NSEventMaskKeyDown handler:^NSEvent *(NSEvent *event) {
                    if (NSApp.modalWindow == window && event.keyCode == 53) {
                        [NSApp abortModal];
                        return nil;
                    }
                    return event;
                }];
                if (@available(macOS 14.0, *)) {
                    [NSApp activate];
                } else {
                    [NSApp activateIgnoringOtherApps:YES];
                }
                // Also works inside AppKit's nested modal loop; no assumption
                // that another main-queue dispatch is serviced while it runs.
                NSTimer *cancellation = [NSTimer timerWithTimeInterval:0.05 repeats:YES block:^(NSTimer *timer) {
                    if (NSApp.modalWindow == window && !linkgate_confirmation_active(ticket)) [NSApp abortModal];
                }];
                [[NSRunLoop mainRunLoop] addTimer:cancellation forMode:NSModalPanelRunLoopMode];
                BOOL confirmed = linkgate_confirmation_active(ticket) && [alert runModal] == NSAlertSecondButtonReturn;
                [cancellation invalidate];
                [NSEvent removeMonitor:escape];
                [window orderOut:nil];
                [alert release];
                linkgate_confirmation_finished(ticket, confirmed, 0);
            }
        });
    }
}
