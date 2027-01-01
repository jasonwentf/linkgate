#include "../installed_app_darwin.m"
#include <assert.h>

// Stub the Go callback. No AppKit application, jobs, or browser are started.
void linkgate_finder_open(int trusted) { abort(); }

@interface LifecycleProbe : LinkgateLaunchObserver {
    @public unsigned stages;
}
@end
@implementation LifecycleProbe
- (void)applicationWillFinishLaunching:(NSNotification *)note { stages |= 1; }
- (void)applicationDidFinishLaunching:(NSNotification *)note { stages |= 2; }
- (void)applicationDidBecomeActive:(NSNotification *)note { stages |= 4; }
@end

static BOOL finder(pid_t pid) { return pid == 101; }
static BOOL broker(pid_t pid) { return pid == 102; }

static NSAppleEventDescriptor *event(AEEventClass eventClass, AEEventID eventID) {
    return [NSAppleEventDescriptor appleEventWithEventClass:eventClass eventID:eventID
        targetDescriptor:nil returnID:kAutoGenerateReturnID transactionID:kAnyTransactionID];
}

static OpenIntent classify(NSAppleEventDescriptor *e, pid_t sender, NSAppleEventDescriptor *original) {
    return openIntent(e, sender, original, 104, finder, broker);
}

int main(void) {
    @autoreleasepool {
        // Observe only the installed application's lifecycle, without becoming
        // its delegate or claiming AppKit's status-button action.
        NSNotificationCenter *center = [[NSNotificationCenter alloc] init];
        LifecycleProbe *probe = [[LifecycleProbe alloc] init];
        NSObject *app = [[NSObject alloc] init];
        [probe observeLifecycle:center application:app];
        [center postNotificationName:NSApplicationWillFinishLaunchingNotification object:nil];
        assert(probe->stages == 0);
        [center postNotificationName:NSApplicationWillFinishLaunchingNotification object:app];
        [center postNotificationName:NSApplicationDidFinishLaunchingNotification object:app];
        [center postNotificationName:NSApplicationDidBecomeActiveNotification object:app];
        assert(probe->stages == 7);
        assert(![probe respondsToSelector:NSSelectorFromString(@"leftMouseClicked")]);
        assert(![probe respondsToSelector:@selector(menuHandler:)]);
        [center removeObserver:probe];
        [app release];
        [probe release];
        [center release];

        for (int i = 0; i < 2; i++) {
            NSAppleEventDescriptor *e = event(kCoreEventClass, i ? kAEReopenApplication : kAEOpenApplication);
            assert(classify(e, 101, nil) == IntentFinder);
            assert(classify(e, 0, nil) == IntentUnattributed);
            assert(classify(e, 102, nil) == IntentUnattributed);
            assert(classify(e, 103, nil) == IntentOtherSource);
            pid_t pid = 101;
            NSAppleEventDescriptor *original = [NSAppleEventDescriptor descriptorWithDescriptorType:typeKernelProcessID
                                                                                              bytes:&pid length:sizeof(pid)];
            assert(classify(e, 102, original) == IntentFinder);
            assert(classify(e, 103, original) == IntentOtherSource);
            [e setParamDescriptor:[NSAppleEventDescriptor descriptorWithBoolean:YES] forKeyword:'aapd'];
            assert(classify(e, 0, nil) == IntentActivationExpected);
            assert(classify(e, 102, nil) == IntentActivationExpected);
            assert(classify(e, 103, nil) == IntentOtherSource);
            [e setParamDescriptor:[NSAppleEventDescriptor descriptorWithBoolean:NO] forKeyword:'aapd'];
            assert(classify(e, 102, nil) == IntentBackground);
            [e removeParamDescriptorWithKeyword:'aapd'];
            [e setParamDescriptor:[NSAppleEventDescriptor descriptorWithEnumCode:kAENo] forKeyword:keyAERestoreAppState];
            assert(classify(e, 101, nil) == IntentFinder);
            [e setParamDescriptor:[NSAppleEventDescriptor descriptorWithEnumCode:kAEYes] forKeyword:keyAERestoreAppState];
            assert(classify(e, 101, nil) == IntentBackground);
        }
        NSAppleEventDescriptor *login = event(kCoreEventClass, kAEOpenApplication);
        [login setParamDescriptor:[NSAppleEventDescriptor nullDescriptor] forKeyword:keyAELaunchedAsLogInItem];
        [login setParamDescriptor:[NSAppleEventDescriptor descriptorWithBoolean:YES] forKeyword:'aapd'];
        assert(classify(login, 101, nil) == IntentBackground);
        NSAppleEventDescriptor *service = event(kCoreEventClass, kAEOpenApplication);
        [service setParamDescriptor:[NSAppleEventDescriptor descriptorWithBoolean:YES] forKeyword:keyAELaunchedAsServiceItem];
        assert(classify(service, 101, nil) == IntentBackground);
        assert(classify(event(kCoreEventClass, kAEOpenDocuments), 101, nil) == IntentNone);
        assert(classify(nil, 101, nil) == IntentNone);

        // AppKit has consumed the initial event: only a launchd-started,
        // default GUI launch that really became active can use the fallback.
        assert(coldActivationIntent(coldLaunchEligible(1, 1, NO), YES, YES, NO));
        assert(!coldActivationIntent(coldLaunchEligible(1, 1, NO), YES, NO, NO));
        assert(!coldActivationIntent(coldLaunchEligible(1, 1, NO), NO, YES, NO));
        assert(!coldActivationIntent(coldLaunchEligible(1, 1, NO), YES, YES, YES));
        assert(!coldActivationIntent(coldLaunchEligible(25, 1, NO), YES, YES, NO));
        assert(!coldActivationIntent(coldLaunchEligible(1, 2, NO), YES, YES, NO));
        assert(!coldActivationIntent(coldLaunchEligible(1, 1, YES), YES, YES, NO));
    }
    return 0;
}
