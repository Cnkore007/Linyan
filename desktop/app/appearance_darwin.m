//go:build wails && darwin

#import <Cocoa/Cocoa.h>
#include <string.h>

char *LinyanFontFamilies(void) {
    @autoreleasepool {
        __block char *names;
        void (^readFonts)(void) = ^{
            names = strdup([NSFontManager.sharedFontManager.availableFontFamilies componentsJoinedByString:@"\n"].UTF8String);
        };
        if (NSThread.isMainThread) readFonts();
        else dispatch_sync(dispatch_get_main_queue(), readFonts);
        return names;
    }
}

// The web layer supplies the soft backdrop. The empty margins should leave
// the desktop visible and clickable, including when the orb is collapsed.
void LinyanConfigureSurface(void) {
    dispatch_async(dispatch_get_main_queue(), ^{
        NSWindow *window = NSApp.mainWindow;
        if (!window) for (NSWindow *candidate in NSApp.windows) {
            if ([candidate.title isEqualToString:@"灵衍 · Linyan"]) { window = candidate; break; }
        }
        if (!window) return;
        window.opaque = NO;
        window.hasShadow = NO;
        window.backgroundColor = NSColor.clearColor;
        static id localMonitor, globalMonitor;
        if (localMonitor) [NSEvent removeMonitor:localMonitor];
        if (globalMonitor) [NSEvent removeMonitor:globalMonitor];
        void (^update)(void) = ^{
            if (NSEvent.pressedMouseButtons || !window.visible) return;
            NSPoint p = window.mouseLocationOutsideOfEventStream;
            NSSize size = window.frame.size;
            CGFloat x = p.x-size.width/2, y = size.height/2-p.y;
            BOOL compact = size.width <= 303 && size.height <= 303;
            CGFloat scale = MIN(1, MIN(size.width/1452, size.height/900));
            BOOL inside = compact ? hypot(x,y) <= 143 :
                (hypot(x/scale+436,y/scale+235)<=124 ||
                 NSPointInRect(NSMakePoint(x/scale,y/scale), NSMakeRect(-550,-121,250,470)) ||
                 NSPointInRect(NSMakePoint(x/scale,y/scale), NSMakeRect(-240,-340,790,670)));
            window.ignoresMouseEvents = !inside;
        };
        NSEventMask mask = NSEventMaskMouseMoved | NSEventMaskLeftMouseUp;
        localMonitor = [NSEvent addLocalMonitorForEventsMatchingMask:mask handler:^NSEvent *(NSEvent *event){ update(); return event; }];
        globalMonitor = [NSEvent addGlobalMonitorForEventsMatchingMask:mask handler:^(NSEvent *event){ update(); }];
        update();
    });
}
