#import <AppKit/AppKit.h>
#import <WebKit/WebKit.h>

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
            if (!board) board = NSApp.mainWindow;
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
                        step = 1; shortcut(@"m", 46);
                    }];
                break;
            }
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
