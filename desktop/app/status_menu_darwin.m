//go:build wails && darwin

#import <Cocoa/Cocoa.h>
#import <dispatch/dispatch.h>
#include <string.h>

extern void linyanStatusMenuAction(char *action);

@interface LinyanStatusMenuController : NSObject <NSMenuDelegate>
@property(nonatomic, strong) NSStatusItem *statusItem;
@property(nonatomic, copy) NSArray<NSDictionary *> *items;
@property(nonatomic) BOOL tracking;
- (void)applySnapshot:(NSDictionary *)snapshot;
@end

@implementation LinyanStatusMenuController

- (instancetype)init {
    self = [super init];
    if (self) {
        self.statusItem = [NSStatusBar.systemStatusBar statusItemWithLength:NSVariableStatusItemLength];
        self.statusItem.button.title = @"灵衍";
        self.statusItem.button.accessibilityLabel = @"灵衍 · Linyan";

        NSMenu *menu = [[NSMenu alloc] initWithTitle:@"灵衍 · Linyan"];
        menu.autoenablesItems = NO;
        menu.delegate = self;
        self.statusItem.menu = menu;
    }
    return self;
}

- (void)applySnapshot:(NSDictionary *)snapshot {
    self.items = snapshot[@"menu_items"];
    self.statusItem.button.toolTip = snapshot[@"tooltip"];
    self.statusItem.button.accessibilityHelp = snapshot[@"tooltip"];
    if (!self.tracking) {
        [self menuNeedsUpdate:self.statusItem.menu];
    }
}

- (void)menuWillOpen:(NSMenu *)menu {
    self.tracking = YES;
}

- (void)menuDidClose:(NSMenu *)menu {
    self.tracking = NO;
}

- (void)menuNeedsUpdate:(NSMenu *)menu {
    [menu removeAllItems];
    for (NSDictionary *entry in self.items) {
        if ([entry[@"separator"] boolValue]) {
            [menu addItem:NSMenuItem.separatorItem];
            continue;
        }
        NSString *action = entry[@"action"];
        NSMenuItem *item = [[NSMenuItem alloc] initWithTitle:entry[@"label"]
                                                    action:action ? @selector(invoke:) : NULL
                                             keyEquivalent:@""];
        item.target = self;
        item.representedObject = action;
        item.enabled = [entry[@"enabled"] boolValue];
        item.state = [entry[@"checked"] boolValue] ? NSControlStateValueOn : NSControlStateValueOff;
        [menu addItem:item];
    }
}

- (void)invoke:(NSMenuItem *)item {
    NSString *action = item.representedObject;
    if (item.isEnabled && action.length > 0) {
        linyanStatusMenuAction((char *)action.UTF8String);
    }
}

@end

// AppKit objects and the shutdown flag are accessed only on the main thread.
static LinyanStatusMenuController *controller;
static BOOL statusMenuStopped;

void LinyanUpdateStatusMenu(const char *json) {
    @autoreleasepool {
        NSData *data = [NSData dataWithBytes:json length:strlen(json)];
        dispatch_async(dispatch_get_main_queue(), ^{
            if (statusMenuStopped) {
                return;
            }
            NSDictionary *snapshot = [NSJSONSerialization JSONObjectWithData:data options:0 error:NULL];
            if (snapshot) {
                if (!controller) {
                    controller = [LinyanStatusMenuController new];
                }
                [controller applySnapshot:snapshot];
            }
        });
    }
}

void LinyanRemoveStatusMenu(void) {
    dispatch_block_t remove = ^{
        statusMenuStopped = YES;
        if (controller) {
            [NSStatusBar.systemStatusBar removeStatusItem:controller.statusItem];
            controller = nil;
        }
    };
    if (NSThread.isMainThread) {
        remove();
    } else {
        dispatch_async(dispatch_get_main_queue(), remove);
    }
}
