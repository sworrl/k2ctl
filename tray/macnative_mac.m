// Plain Objective-C (no C++), so it builds with the SDK's own headers only.
#import <AppKit/AppKit.h>

void k2_mac_set_activation_regular(int regular) {
    NSApplicationActivationPolicy want = regular ? NSApplicationActivationPolicyRegular : NSApplicationActivationPolicyAccessory;
    if ([NSApp activationPolicy] != want) [NSApp setActivationPolicy:want];
    if (regular) [NSApp activateIgnoringOtherApps:YES];
}

// A sidebar material behind the window's left strip, under the Qt view (which paints that strip
// transparent). It follows the window's active state and light or dark by itself.
void k2_mac_sidebar_material(void *nsview, double width) {
    NSView *view = (__bridge NSView *)nsview;
    NSWindow *win = view.window;
    if (!win) return;
    NSView *content = win.contentView;
    NSView *frame = content.superview;
    if (!frame) return;
    NSVisualEffectView *fx = nil;
    for (NSView *v in frame.subviews)
        if ([v isKindOfClass:[NSVisualEffectView class]] && [v.identifier isEqualToString:@"k2Sidebar"]) fx = (NSVisualEffectView *)v;
    if (!fx) {
        fx = [[NSVisualEffectView alloc] initWithFrame:NSZeroRect];
        fx.identifier = @"k2Sidebar";
        fx.material = NSVisualEffectMaterialSidebar;
        fx.blendingMode = NSVisualEffectBlendingModeBehindWindow;
        fx.state = NSVisualEffectStateFollowsWindowActiveState;
        fx.autoresizingMask = NSViewHeightSizable | NSViewMaxXMargin;
        [frame addSubview:fx positioned:NSWindowBelow relativeTo:content];
    }
    NSRect r = content.frame;
    r.size.width = width;
    fx.frame = r;
}
