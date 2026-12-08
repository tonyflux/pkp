#import <Cocoa/Cocoa.h>
#import <QuartzCore/QuartzCore.h>
#import <math.h>
#import <objc/message.h>

#include "edgedock_darwin.h"

static void onMain(dispatch_block_t block) {
	if ([NSThread isMainThread]) {
		block();
	} else {
		dispatch_sync(dispatch_get_main_queue(), block);
	}
}

static void makeWebViewsTransparent(NSView *view) {
	if (view == nil) {
		return;
	}
	NSString *clsName = NSStringFromClass([view class]);
	if ([clsName containsString:@"WKWebView"] && [view respondsToSelector:@selector(setValue:forKey:)]) {
		@try {
			[view setValue:@NO forKey:@"drawsBackground"];
		} @catch (NSException *exception) {
			(void)exception;
		}
	}
	for (NSView *sub in view.subviews) {
		makeWebViewsTransparent(sub);
	}
}

static void applyPanelSettings(NSWindow *window) {
	if (window == nil) {
		return;
	}
	window.opaque = NO;
	window.backgroundColor = [NSColor clearColor];
	window.hasShadow = NO;
	window.movable = NO;
	window.hidesOnDeactivate = NO;
	window.canHide = NO;
	window.excludedFromWindowsMenu = YES;
	window.level = NSFloatingWindowLevel;

	NSWindowCollectionBehavior behavior = window.collectionBehavior;
	behavior &= ~(NSWindowCollectionBehaviorManaged | NSWindowCollectionBehaviorTransient);
	behavior |= NSWindowCollectionBehaviorCanJoinAllSpaces |
				NSWindowCollectionBehaviorFullScreenAuxiliary |
				NSWindowCollectionBehaviorStationary |
				NSWindowCollectionBehaviorIgnoresCycle;
	window.collectionBehavior = behavior;

	SEL preventsSel = NSSelectorFromString(@"_setPreventsActivation:");
	if ([window respondsToSelector:preventsSel]) {
		((void (*)(id, SEL, BOOL))objc_msgSend)(window, preventsSel, YES);
	}
	if ([window respondsToSelector:@selector(setAccessibilitySubrole:)]) {
		[window setAccessibilitySubrole:@"AXFloatingWindow"];
	}

	if ([window isKindOfClass:[NSPanel class]]) {
		NSPanel *panel = (NSPanel *)window;
		panel.floatingPanel = YES;
		panel.becomesKeyOnlyIfNeeded = YES;
	}

	makeWebViewsTransparent(window.contentView);
}


static NSView *findWebView(NSView *view) {
	if (view == nil) {
		return nil;
	}
	NSString *clsName = NSStringFromClass([view class]);
	if ([clsName containsString:@"WKWebView"]) {
		return view;
	}
	for (NSView *sub in view.subviews) {
		NSView *found = findWebView(sub);
		if (found != nil) {
			return found;
		}
	}
	return nil;
}

static void enableClipsToBounds(NSView *view) {
	if (view == nil) {
		return;
	}
	view.autoresizesSubviews = YES;
	SEL clipsSel = @selector(setClipsToBounds:);
	if ([view respondsToSelector:clipsSel]) {
		((void (*)(id, SEL, BOOL))objc_msgSend)(view, clipsSel, YES);
	}
}

static void pinWebViewEdge(NSWindow *window, CGFloat canvasW, CGFloat canvasH, BOOL isLeft) {
	NSView *contentView = window.contentView;
	NSView *webView = findWebView(contentView);
	if (contentView == nil || webView == nil || webView.superview == nil) {
		return;
	}
	enableClipsToBounds(contentView);
	enableClipsToBounds(webView.superview);

	NSAutoresizingMaskOptions desiredMask = (isLeft ? NSViewMaxXMargin : NSViewMinXMargin) | NSViewMinYMargin | NSViewMaxYMargin;
	if (webView.autoresizingMask != desiredMask) {
		webView.autoresizingMask = desiredMask;
	}

	NSRect bounds = webView.superview.bounds;
	CGFloat targetX = isLeft ? 0.0 : round(bounds.size.width - canvasW);
	NSRect target = NSMakeRect(
		targetX,
		round((bounds.size.height - canvasH) / 2.0),
		canvasW,
		canvasH);
	if (!NSEqualRects(webView.frame, target)) {
		webView.frame = target;
	}
}

void pkp_edgedock_place(void *nsWindow, int width, int height, int canvasWidth, int canvasHeight, int isLeft, double yRatio) {
	if (nsWindow == NULL || width <= 0 || height <= 0) {
		return;
	}
	NSWindow *window = (NSWindow *)nsWindow;
	BOOL left = isLeft != 0;
	double clampedRatio = (isnan(yRatio) || isinf(yRatio)) ? 0.5 : MIN(MAX(yRatio, 0.0), 1.0);
	onMain(^{
	  NSScreen *screen = window.screen ?: [NSScreen mainScreen] ?: NSScreen.screens.firstObject;
	  if (screen == nil) {
		  return;
	  }
	  NSRect work = screen.visibleFrame;
	  CGFloat w = (CGFloat)width;
	  CGFloat h = (CGFloat)height;
	  CGFloat cw = MAX(w, (CGFloat)(canvasWidth > 0 ? canvasWidth : width));
	  CGFloat ch = MAX(h, (CGFloat)(canvasHeight > 0 ? canvasHeight : height));
	  CGFloat x = left ? NSMinX(screen.frame) : (NSMaxX(screen.frame) - w);
	  CGFloat availH = MAX(work.size.height - h, 0.0);
	  CGFloat y = round(work.origin.y + availH * (1.0 - clampedRatio));
	  if (work.size.height >= h) {
		  if (y < work.origin.y) {
			  y = work.origin.y;
		  }
		  if (y + h > NSMaxY(work)) {
			  y = NSMaxY(work) - h;
		  }
	  } else {
		  y = work.origin.y;
	  }
	  NSRect frame = NSMakeRect(x, y, w, h);
	  [CATransaction begin];
	  [CATransaction setDisableActions:YES];
	  pinWebViewEdge(window, cw, ch, left);
	  if (!NSEqualRects(window.frame, frame)) {
		  [window setFrame:frame display:YES animate:NO];
	  }
	  pinWebViewEdge(window, cw, ch, left);
	  [CATransaction commit];
	});
}

void pkp_edgedock_screen_metrics(void *nsWindow, int *outScreenWidth, int *outWorkHeight) {
	if (outScreenWidth != NULL) {
		*outScreenWidth = 0;
	}
	if (outWorkHeight != NULL) {
		*outWorkHeight = 0;
	}
	if (nsWindow == NULL) {
		return;
	}
	NSWindow *window = (NSWindow *)nsWindow;
	onMain(^{
	  NSScreen *screen = window.screen ?: [NSScreen mainScreen] ?: NSScreen.screens.firstObject;
	  if (screen == nil) {
		  return;
	  }
	  if (outScreenWidth != NULL) {
		  *outScreenWidth = (int)round(screen.frame.size.width);
	  }
	  if (outWorkHeight != NULL) {
		  *outWorkHeight = (int)round(screen.visibleFrame.size.height);
	  }
	});
}

void pkp_edgedock_show(void *nsWindow) {
	if (nsWindow == NULL) {
		return;
	}
	NSWindow *window = (NSWindow *)nsWindow;
	onMain(^{
	  applyPanelSettings(window);
	  [window orderFrontRegardless];
	});
}
