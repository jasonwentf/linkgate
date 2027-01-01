//go:build darwin && cgo

#import <Cocoa/Cocoa.h>
#import <ApplicationServices/ApplicationServices.h>
#import <libproc.h>
#import <os/log.h>
#import <unistd.h>

extern void linkgate_app_started(void);
extern void linkgate_finder_open(int trusted);

static os_log_t launchLog(void) {
    static os_log_t log;
    static dispatch_once_t once;
    dispatch_once(&once, ^{ log = os_log_create("dev.linkgate.app", "launch-intent"); });
    return log;
}

void linkgate_launch_panel_result(int result) {
    // Fixed stage codes only: 0 handed off, 1 opener failed, 2 backend unavailable, 3 update busy.
    os_log(launchLog(), "panel result=%{public}d", result);
}

static NSAppleEventDescriptor *eventValue(NSAppleEventDescriptor *event, AEKeyword key) {
    return [event paramDescriptorForKeyword:key] ?: [event attributeDescriptorForKeyword:key];
}

static BOOL backgroundEvent(NSAppleEventDescriptor *event) {
    NSAppleEventDescriptor *restore = eventValue(event, keyAERestoreAppState);
    return eventValue(event, keyAELaunchedAsLogInItem) != nil ||
           eventValue(event, keyAELaunchedAsServiceItem) != nil ||
           restore.enumCodeValue == kAEYes ||
           (restore.descriptorType == typeBoolean && restore.booleanValue);
}

static BOOL finderPID(pid_t pid) {
    if (pid <= 0) return NO;
    NSRunningApplication *app = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
    return [app.bundleIdentifier isEqualToString:@"com.apple.finder"] &&
           [app.bundleURL.path isEqualToString:@"/System/Library/CoreServices/Finder.app"];
}

static pid_t processAddressPID(NSAppleEventDescriptor *address) {
    NSData *data = address.data;
    pid_t pid = 0;
    if (address.descriptorType == typeKernelProcessID && data.length == sizeof(pid)) {
        [data getBytes:&pid length:sizeof(pid)];
    } else if (address.descriptorType == typeProcessSerialNumber && data.length == sizeof(ProcessSerialNumber)) {
        ProcessSerialNumber psn;
        [data getBytes:&psn length:sizeof(psn)];
        // The deprecated PSN conversion is only for this legacy address encoding.
#pragma clang diagnostic push
#pragma clang diagnostic ignored "-Wdeprecated-declarations"
        if (GetProcessPID(&psn, &pid) != noErr) return 0;
#pragma clang diagnostic pop
    }
    return pid;
}

static BOOL launchServicesPID(pid_t pid) {
    char path[PROC_PIDPATHINFO_MAXSIZE];
    return pid > 0 && proc_pidpath(pid, path, sizeof(path)) > 0 &&
           (strcmp(path, "/usr/libexec/lsd") == 0 ||
            strcmp(path, "/System/Library/CoreServices/launchservicesd") == 0);
}

typedef NS_ENUM(int, OpenIntent) {
    IntentNone, IntentBackground, IntentOtherSource, IntentFinder, IntentActivationExpected, IntentUnattributed
};

static OpenIntent openIntent(NSAppleEventDescriptor *event, pid_t sender, NSAppleEventDescriptor *originalAddress,
                             pid_t self, BOOL (*isFinder)(pid_t), BOOL (*isBroker)(pid_t)) {
    if (event.eventClass != kCoreEventClass ||
        (event.eventID != kAEOpenApplication && event.eventID != kAEReopenApplication)) return IntentNone;
    if (backgroundEvent(event)) return IntentBackground;
    pid_t original = processAddressPID(originalAddress);
    BOOL systemSender = sender <= 1 || sender == self || isBroker(sender);
    if (isFinder(sender) || (systemSender && isFinder(original))) return IntentFinder;
    if (!systemSender || (original > 1 && original != self && !isBroker(original))) return IntentOtherSource;

    // kAEApplicationActivationExpected ('aapd') is exposed in newer SDKs for
    // reopen. Read the optional protocol field even with a macOS 13 min target.
    NSAppleEventDescriptor *activation = eventValue(event, 'aapd');
    if (activation.descriptorType == typeBoolean) {
        return activation.booleanValue ? IntentActivationExpected : IntentBackground;
    }
    return IntentUnattributed;
}

static BOOL coldLaunchEligible(pid_t parent, int argumentCount, BOOL terminal) {
    // LaunchServices starts the GUI app through launchd. Direct shell/CLI
    // launches and explicit app arguments cannot qualify for a cold open.
    return parent == 1 && argumentCount == 1 && !terminal;
}

static BOOL coldActivationIntent(BOOL eligible, BOOL defaultLaunch, BOOL activated, BOOL blocked) {
    return eligible && defaultLaunch && activated && !blocked;
}

@interface LinkgateAppDelegate : NSObject <NSApplicationDelegate>
- (void)installOpenHandlers;
- (void)considerColdActivation;
- (void)openApplication:(NSAppleEventDescriptor *)event reply:(NSAppleEventDescriptor *)reply;
@property BOOL coldEligible;
@end

static LinkgateAppDelegate *observedDelegate; // main thread; valid until [app run] returns

// Observe the launch event before AppKit handles it. Do not consume it or
// replace AppKit's own pre-dispatch handler if one is installed.
static OSErr observeOpenBeforeDispatch(const AppleEvent *event, AppleEvent *reply, SRefCon context) {
    @autoreleasepool {
        AEDesc copy = {typeNull, NULL};
        if (AEDuplicateDesc(event, &copy) == noErr) {
            NSAppleEventDescriptor *descriptor = [[NSAppleEventDescriptor alloc] initWithAEDescNoCopy:&copy];
            // Reopen remains with the normal handler; this hook is for oapp,
            // which can disappear before a delegate sees currentAppleEvent.
            if (descriptor.eventClass == kCoreEventClass && descriptor.eventID == kAEOpenApplication) {
                os_log(launchLog(), "pre-dispatch open");
                [observedDelegate openApplication:descriptor reply:nil];
            }
            [descriptor release];
        }
    }
    return errAEEventNotHandled;
}

static BOOL warningVisible;

@implementation LinkgateAppDelegate {
    BOOL launchFinished;
    BOOL defaultLaunch;
    BOOL activatedDuringLaunch;
    BOOL coldBlocked;
    BOOL coldDispatched;
    BOOL coldWindowClosed;
}
- (void)installOpenHandlers {
    NSAppleEventManager *manager = [NSAppleEventManager sharedAppleEventManager];
    [manager setEventHandler:self andSelector:@selector(openApplication:reply:)
               forEventClass:kCoreEventClass andEventID:kAEOpenApplication];
    [manager setEventHandler:self andSelector:@selector(openApplication:reply:)
               forEventClass:kCoreEventClass andEventID:kAEReopenApplication];
}

- (void)applicationWillFinishLaunching:(NSNotification *)note {
    // Install again after AppKit's default handlers are set up.
    [self installOpenHandlers];
    os_log(launchLog(), "will-finish cold-eligible=%{public}d", self.coldEligible);
    [self openApplication:[NSAppleEventManager sharedAppleEventManager].currentAppleEvent reply:nil];
}

- (void)applicationDidFinishLaunching:(NSNotification *)note {
    defaultLaunch = [note.userInfo[NSApplicationLaunchIsDefaultLaunchKey] boolValue];
    launchFinished = YES;
    activatedDuringLaunch |= NSApp.isActive;
    [self openApplication:[NSAppleEventManager sharedAppleEventManager].currentAppleEvent reply:nil];
    os_log(launchLog(), "did-finish default=%{public}d active=%{public}d blocked=%{public}d",
           defaultLaunch, activatedDuringLaunch, coldBlocked);
    linkgate_app_started();
    // Let already queued login/restore metadata veto the activation fallback.
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 300 * NSEC_PER_MSEC), dispatch_get_main_queue(), ^{
        [self considerColdActivation];
    });
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC), dispatch_get_main_queue(), ^{
        [self considerColdActivation];
        self->coldWindowClosed = YES;
        os_log(launchLog(), "cold-window closed dispatched=%{public}d active=%{public}d blocked=%{public}d",
               self->coldDispatched, self->activatedDuringLaunch, self->coldBlocked);
    });
}

- (void)applicationDidBecomeActive:(NSNotification *)note {
    if (!coldWindowClosed) {
        activatedDuringLaunch = YES;
        os_log(launchLog(), "launch-active finished=%{public}d", launchFinished);
    }
}

- (void)considerColdActivation {
    if (coldDispatched || warningVisible ||
        !coldActivationIntent(self.coldEligible, defaultLaunch, activatedDuringLaunch, coldBlocked)) return;
    coldDispatched = YES;
    os_log(launchLog(), "accepted cold activation fallback");
    linkgate_finder_open(0);
}

- (void)openApplication:(NSAppleEventDescriptor *)event reply:(NSAppleEventDescriptor *)reply {
    if (!event) return;
    pid_t sender = [event attributeDescriptorForKeyword:keySenderPIDAttr].int32Value;
    NSAppleEventDescriptor *original = [event attributeDescriptorForKeyword:keyOriginalAddressAttr];
    OpenIntent intent = openIntent(event, sender, original, getpid(), finderPID, launchServicesPID);
    BOOL reopen = event.eventID == kAEReopenApplication;
    os_log(launchLog(), "apple-event reopen=%{public}d intent=%{public}d", reopen, intent);
    if (!coldWindowClosed && (intent == IntentBackground || intent == IntentOtherSource || intent == IntentNone)) coldBlocked = YES;
    if (warningVisible || (intent != IntentFinder && intent != IntentActivationExpected)) return;
    if (!reopen && (coldDispatched || coldBlocked)) return;
    if (!coldWindowClosed) coldDispatched = YES;
    os_log(launchLog(), "accepted apple-event reopen=%{public}d", reopen);
    linkgate_finder_open(self.coldEligible && intent == IntentFinder);
}

// AppKit may consume the initial event itself during finishLaunching. The
// lifecycle fallback above also works when the current event is no longer set.
- (BOOL)applicationShouldOpenUntitledFile:(NSApplication *)app {
    [self openApplication:[NSAppleEventManager sharedAppleEventManager].currentAppleEvent reply:nil];
    return NO;
}

- (BOOL)applicationShouldHandleReopen:(NSApplication *)app hasVisibleWindows:(BOOL)visible {
    [self openApplication:[NSAppleEventManager sharedAppleEventManager].currentAppleEvent reply:nil];
    return NO;
}
@end

void linkgate_run_app(void) {
    @autoreleasepool {
        NSApplication *app = [NSApplication sharedApplication];
        LinkgateAppDelegate *delegate = [[LinkgateAppDelegate alloc] init];
        delegate.coldEligible = coldLaunchEligible(getppid(), (int)NSProcessInfo.processInfo.arguments.count,
                                                   isatty(STDIN_FILENO) || isatty(STDOUT_FILENO) || isatty(STDERR_FILENO));
        app.delegate = delegate;
        [delegate installOpenHandlers];
        AEEventHandlerUPP existing = NULL;
        observedDelegate = delegate;
        BOOL observeEarly = AEGetSpecialHandler(keyPreDispatch, &existing, false) == errAEHandlerNotFound &&
            AEInstallSpecialHandler(keyPreDispatch, observeOpenBeforeDispatch, false) == noErr;
        os_log(launchLog(), "pre-dispatch observer=%{public}d", observeEarly);
        [app run];
        if (observeEarly) AERemoveSpecialHandler(keyPreDispatch, observeOpenBeforeDispatch, false);
        observedDelegate = nil;
        NSAppleEventManager *manager = [NSAppleEventManager sharedAppleEventManager];
        [manager removeEventHandlerForEventClass:kCoreEventClass andEventID:kAEOpenApplication];
        [manager removeEventHandlerForEventClass:kCoreEventClass andEventID:kAEReopenApplication];
        app.delegate = nil;
        [delegate release];
    }
}

void linkgate_panel_warning(const char *title, const char *body, const char *dismiss) {
    @autoreleasepool {
        // Take copies before dispatch; Go frees the UTF-8 arguments on return.
        NSString *message = [NSString stringWithUTF8String:title];
        NSString *detail = [NSString stringWithUTF8String:body];
        NSString *button = [NSString stringWithUTF8String:dismiss];
        dispatch_async(dispatch_get_main_queue(), ^{
            if (warningVisible || NSApp.modalWindow != nil) return;
            warningVisible = YES;
            NSAlert *alert = [[NSAlert alloc] init];
            alert.messageText = message;
            alert.informativeText = detail;
            [alert addButtonWithTitle:button];
            if (@available(macOS 14.0, *)) {
                [NSApp activate];
            } else {
                [NSApp activateIgnoringOtherApps:YES];
            }
            [alert runModal];
            [alert release];
            warningVisible = NO;
        });
    }
}
