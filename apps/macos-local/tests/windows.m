#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>
#import <time.h>

// Called from the test runner so the observation does not depend on the
// application's run loop continuing to dispatch timers during termination.
bool boardOnScreen(int pid) {
    @autoreleasepool {
        NSArray *windows = CFBridgingRelease(CGWindowListCopyWindowInfo(
            kCGWindowListOptionOnScreenOnly, kCGNullWindowID));
        for (NSDictionary *window in windows) {
            if ([window[(id)kCGWindowOwnerPID] intValue] == pid &&
                [window[(id)kCGWindowLayer] intValue] == 0 &&
                [window[(id)kCGWindowBounds][@"Width"] doubleValue] > 100) return true;
        }
        return false;
    }
}

// A test-only event producer inside our own process. No global keyboard
// monitoring, Accessibility permission, or application-side test IPC.
static void shortcut(NSString *key, unsigned short code) {
    for (NSNumber *type in @[@(NSEventTypeKeyDown), @(NSEventTypeKeyUp)]) {
        NSEvent *event = [NSEvent keyEventWithType:type.unsignedIntegerValue
            location:NSZeroPoint modifierFlags:NSEventModifierFlagCommand
            timestamp:NSProcessInfo.processInfo.systemUptime
            windowNumber:NSApp.keyWindow.windowNumber context:nil characters:key
            charactersIgnoringModifiers:key isARepeat:NO keyCode:code];
        [NSApp postEvent:event atStart:NO];
    }
}

__attribute__((constructor)) static void driveWindow(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        if (![NSProcessInfo.processInfo.arguments containsObject:@"--verify-local"]) return;
        __block NSWindow *board;
        __block NSInteger step = 0;
        [NSTimer scheduledTimerWithTimeInterval:0.15 repeats:YES block:^(NSTimer *timer) {
            if (!board) {
                for (NSWindow *window in NSApp.windows) {
                    if ([window.title hasPrefix:@"Multica Local"]) { board = window; break; }
                }
            }
            if (!board) return;
            switch (step) {
            case 0: {
                if (![board.contentView isKindOfClass:WKWebView.class]) break;
                WKWebView *web = (WKWebView *)board.contentView;
                if (![web.URL.path hasSuffix:@"/issues"]) break;
                step = -1;
                [web evaluateJavaScript:@"!!document.querySelector('main') && document.body.innerText.trim().length > 20"
                    completionHandler:^(id value, NSError *error) {
                        if (![value isEqual:@YES]) { step = 0; return; }
                        puts("board-loaded"); fflush(stdout);
                        if ([NSProcessInfo.processInfo.arguments containsObject:@"--verify-quit-visible"]) {
                            [NSApp activateIgnoringOtherApps:YES];
                            [board makeKeyAndOrderFront:nil];
                            step = 9;
                            return;
                        }
                        NSURL *settings = [[web.URL URLByDeletingLastPathComponent] URLByAppendingPathComponent:@"settings"];
                        [web loadRequest:[NSURLRequest requestWithURL:settings]];
                        step = 7;
                    }];
                break;
            }
            case 9:
                if (!board.keyWindow || !boardOnScreen(NSProcessInfo.processInfo.processIdentifier)) break;
                printf("quit-visible %.6f\n", clock_gettime_nsec_np(CLOCK_MONOTONIC) / 1e9); fflush(stdout);
                [timer invalidate]; shortcut(@"q", 12); break;
            case 7: {
                WKWebView *web = (WKWebView *)board.contentView;
                step = -1;
                [web evaluateJavaScript:@"(() => { const a = document.querySelector('a[href*=\"tab=about\"]'); if (!a) return false; a.click(); return true })()"
                    completionHandler:^(id clicked, NSError *error) { step = [clicked isEqual:@YES] ? 8 : 7; }];
                break;
            }
            case 8: {
                WKWebView *web = (WKWebView *)board.contentView;
                step = -1;
                [web evaluateJavaScript:@"['version','build'].map(k => document.querySelector(`[data-settings-anchor=\"${k}\"]`)?.innerText.trim().split(/\\s+/).pop() ?? '').concat(document.body.innerText.includes('SQLite'))"
                    completionHandler:^(id values, NSError *error) {
                        NSBundle *bundle = NSBundle.mainBundle;
                        NSArray *expected = @[[bundle objectForInfoDictionaryKey:@"CFBundleShortVersionString"],
                                              [bundle objectForInfoDictionaryKey:@"CFBundleVersion"], @YES];
                        if (![values isEqual:expected]) { step = 8; return; }
                        printf("settings-version %s (%s) SQLite\n", [values[0] UTF8String], [values[1] UTF8String]);
                        fflush(stdout);
                        [NSApp activateIgnoringOtherApps:YES];
                        [board makeKeyAndOrderFront:nil];
                        step = 6;
                    }];
                break;
            }
            case 6:
                if (!board.keyWindow) break;
                shortcut(@"m", 46); step = 1; break;
            case 1:
                if (!board.miniaturized) break;
                puts("minimized"); fflush(stdout);
                [board deminiaturize:nil]; step = 2; break;
            case 2:
                if (board.miniaturized || !board.keyWindow) break;
                puts("restored"); fflush(stdout);
                shortcut(@"w", 13); step = 3; break;
            case 3:
                if (board.visible || NSApp.keyWindow) break;
                puts("closed"); fflush(stdout); step = 4; break;
            case 4:
                if (!board.keyWindow || !board.visible) break;
                puts("reopened"); fflush(stdout);
                shortcut(@"w", 13); step = 5; break;
            case 5:
                if (board.visible || NSApp.keyWindow) break;
                puts("quit-without-window"); fflush(stdout);
                [timer invalidate]; shortcut(@"q", 12); break;
            }
        }];
    });
}
