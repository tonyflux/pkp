#import <Cocoa/Cocoa.h>
#import <QuartzCore/QuartzCore.h>
#import <OpenGL/OpenGL.h>
#import <OpenGL/gl3.h>

#include <dlfcn.h>
#include <pthread.h>
#include <stdatomic.h>
#include <stdio.h>
#include <string.h>
#include <unistd.h>

#include "surface_darwin.h"

// The video is a CAOpenGLLayer hosted by a plain NSView, not an NSOpenGLView.
// WKWebView forces the whole hierarchy into layer backing, and a GL view that
// is not itself a layer has no defined compositing order against its
// layer-backed siblings: it decodes and renders correctly and still never
// reaches the screen. As a layer it takes part in normal compositing, so the
// subview order below the webview is the order on screen.

static void *pkp_get_proc_address(void *ctx, const char *name) {
	(void)ctx;
	return dlsym(RTLD_DEFAULT, name);
}

@interface PkpVideoLayer : CAOpenGLLayer
@end

static NSView *gHost = nil;
static PkpVideoLayer *gLayer = nil;
static pkp_surface_lifetime *gOwner = NULL;
static _Atomic int gSurfacePresent = 0;
static mpv_handle *gMpv = NULL;
static mpv_render_context *gRender = NULL;
static CGLContextObj gContext = NULL;
static dispatch_source_t gUpdates = NULL;

// Serialize the layer's GL draws with main-queue updates and teardown.
// Capture and probe callers wait on the same lock, never on the UI queue.
static pthread_mutex_t gLock = PTHREAD_MUTEX_INITIALIZER;

// 0 = the render context has not been built yet, 1 = ready, -1 = failed.
static _Atomic int gCreateState = 0;
static char gCreateError[256];

static _Atomic unsigned long long gFrames = 0;
static _Atomic unsigned long long gSkipped = 0;
static _Atomic int gLastStatus = 0;
// Only diagnostics need a GPU readback. Coalesce concurrent requests under
// gLock; a visible paused picture can answer with a single redraw.
static pthread_cond_t gProbeCond = PTHREAD_COND_INITIALIZER;
static int gProbeWanted = 0;
static unsigned char gTopPixel[4] = {0, 0, 0, 0};
static unsigned char gBottomPixel[4] = {0, 0, 0, 0};

// The page can hide the stage independently of the window's visibility.
static _Atomic int gVisible = 0;

// Capture: one request at a time. The drawing thread answers it from the
// framebuffer it just rendered, so the picture is exactly what is on screen,
// whatever the decoder hands mpv. (mpv's own screenshot command fails on
// direct videotoolbox frames: they never reach system memory.)
static pthread_cond_t gCaptureCond = PTHREAD_COND_INITIALIZER;
static int gCaptureWanted = 0;
static unsigned char *gCaptureBuf = NULL;
static int gCaptureW = 0;
static int gCaptureH = 0;

static void pkp_main_sync(void (^block)(void)) {
	if ([NSThread isMainThread]) {
		block();
	} else {
		dispatch_sync(dispatch_get_main_queue(), block);
	}
}

// The window's content view is a plain NSView; Wails adds the WKWebView as a
// subview, and for translucent windows an NSVisualEffectView beneath it.
static NSView *pkp_find_webview(NSView *content) {
	for (NSView *sub in [content subviews]) {
		if ([sub isKindOfClass:NSClassFromString(@"WKWebView")]) {
			return sub;
		}
	}
	return nil;
}

// mpv may call back from any thread, including while gLock is held. Never
// call mpv or touch AppKit here. A burst of callbacks needs only one update.
static void pkp_request_update(void *source) {
	dispatch_source_merge_data(source, 1);
}

static void pkp_update_main(void) {
	pthread_mutex_lock(&gLock);
	CGLContextObj previous = CGLGetCurrentContext();
	CGLSetCurrentContext(gContext);
	BOOL frame = mpv_render_context_update(gRender) & MPV_RENDER_UPDATE_FRAME;
	BOOL visible = atomic_load(&gVisible);
	BOOL draw = gCaptureWanted || (visible && (frame || gProbeWanted));
	if (frame && !visible) {
		// Even an ordered-out window must consume frames on time. Don't
		// wait for Core Animation, even when a capture is pending: it
		// can redraw mpv's current frame if a drawable is available.
		int skip = 1;
		mpv_render_param params[] = {{MPV_RENDER_PARAM_SKIP_RENDERING, &skip}, {0, NULL}};
		mpv_render_context_render(gRender, params);
	}
	CGLSetCurrentContext(previous);
	pthread_mutex_unlock(&gLock);
	if (draw) [gLayer setNeedsDisplay];
}

static void pkp_update_visibility(void) {
	BOOL visible = !gHost.hidden && (gHost.window.occlusionState & NSWindowOcclusionStateVisible);
	if (atomic_exchange(&gVisible, visible) == visible) return;
	if (visible) {
		// A seek while hidden may have replaced the paused picture.
		[gLayer setNeedsDisplay];
	} else if (atomic_load(&gCreateState) == 1) {
		// A queued CA draw might no longer run. Drain its frame instead.
		pkp_request_update(gUpdates);
	}
}

@implementation PkpVideoLayer

- (void)windowVisibilityChanged:(NSNotification *)notification {
	if (self == gLayer && notification.object == gHost.window) pkp_update_visibility();
}

- (CGLPixelFormatObj)copyCGLPixelFormatForDisplayMask:(uint32_t)mask {
	CGLPixelFormatAttribute attributes[] = {
	    kCGLPFAOpenGLProfile, (CGLPixelFormatAttribute)kCGLOGLPVersion_3_2_Core,
	    kCGLPFAAccelerated,
	    kCGLPFADoubleBuffer,
	    kCGLPFAColorSize, (CGLPixelFormatAttribute)24,
	    kCGLPFAAlphaSize, (CGLPixelFormatAttribute)8,
	    (CGLPixelFormatAttribute)0};

	CGLPixelFormatObj pixelFormat = NULL;
	GLint count = 0;
	if (CGLChoosePixelFormat(attributes, &pixelFormat, &count) == kCGLNoError && pixelFormat != NULL) {
		return pixelFormat;
	}
	return [super copyCGLPixelFormatForDisplayMask:mask];
}

// mpv needs the original context even if CA asks again after reparenting.
- (CGLContextObj)copyCGLContextForPixelFormat:(CGLPixelFormatObj)pixelFormat {
	pthread_mutex_lock(&gLock);
	CGLContextObj context = self == gLayer && gContext ? CGLRetainContext(gContext) : NULL;
	pthread_mutex_unlock(&gLock);
	return context ?: [super copyCGLContextForPixelFormat:pixelFormat];
}

- (BOOL)canDrawInCGLContext:(CGLContextObj)ctx
                pixelFormat:(CGLPixelFormatObj)pixelFormat
               forLayerTime:(CFTimeInterval)timeInterval
                displayTime:(const CVTimeStamp *)timeStamp {
	// The bootstrap draw creates the render context even before the page
	// has positioned the stage. All subsequent draws are on demand.
	pthread_mutex_lock(&gLock);
	BOOL draw = self == gLayer && gMpv != NULL &&
	            (atomic_load(&gCreateState) == 0 || (gRender && (atomic_load(&gVisible) || gCaptureWanted)));
	pthread_mutex_unlock(&gLock);
	return draw;
}

- (void)drawInCGLContext:(CGLContextObj)ctx
             pixelFormat:(CGLPixelFormatObj)pixelFormat
            forLayerTime:(CFTimeInterval)timeInterval
             displayTime:(const CVTimeStamp *)timeStamp {
	CGLSetCurrentContext(ctx);
	pthread_mutex_lock(&gLock);
	if (self != gLayer || gMpv == NULL) {
		pthread_mutex_unlock(&gLock);
		return;
	}

	if (gRender == NULL && atomic_load(&gCreateState) == 0 && gMpv != NULL) {
		mpv_opengl_init_params glInit = {.get_proc_address = pkp_get_proc_address,
		                                 .get_proc_address_ctx = NULL};
		int advanced = 0;
		mpv_render_param params[] = {
		    {MPV_RENDER_PARAM_API_TYPE, (void *)MPV_RENDER_API_TYPE_OPENGL},
		    {MPV_RENDER_PARAM_OPENGL_INIT_PARAMS, &glInit},
		    {MPV_RENDER_PARAM_ADVANCED_CONTROL, &advanced},
		    {0, NULL}};

		int status = mpv_render_context_create(&gRender, gMpv, params);
		if (status < 0) {
			gRender = NULL;
			snprintf(gCreateError, sizeof(gCreateError), "%s", mpv_error_string(status));
			atomic_store(&gCreateState, -1);
		} else {
			gContext = CGLRetainContext(ctx);
			gUpdates = dispatch_source_create(DISPATCH_SOURCE_TYPE_DATA_OR, 0, 0, dispatch_get_main_queue());
			dispatch_source_set_event_handler(gUpdates, ^{ pkp_update_main(); });
			dispatch_resume(gUpdates);
			mpv_render_context_set_update_callback(gRender, pkp_request_update, gUpdates);
			atomic_store(&gCreateState, 1);
		}
	}

	int width = (int)(self.bounds.size.width * self.contentsScale);
	int height = (int)(self.bounds.size.height * self.contentsScale);
	if (width < 1) width = 1;
	if (height < 1) height = 1;

	// A layer renders into a framebuffer it owns, not into 0. Before the
	// layer has a drawable — the bootstrap draw that exists only to build
	// the render context — that framebuffer is undefined, and touching it
	// raises a GL error mpv then reports as its own.
	GLint target = 0;
	glGetIntegerv(GL_FRAMEBUFFER_BINDING, &target);
	GLenum status = glCheckFramebufferStatus(GL_FRAMEBUFFER);
	BOOL drawable = status == GL_FRAMEBUFFER_COMPLETE;
	if (!drawable) {
		atomic_store(&gLastStatus, (int)status);
		atomic_fetch_add(&gSkipped, 1);
	}

	if (drawable && gRender != NULL) {
		mpv_opengl_fbo fbo = {.fbo = (int)target, .w = width, .h = height, .internal_format = 0};
		int flip = 1;
		mpv_render_param params[] = {
		    {MPV_RENDER_PARAM_OPENGL_FBO, &fbo},
		    {MPV_RENDER_PARAM_FLIP_Y, &flip},
		    {0, NULL}};
		mpv_render_context_render(gRender, params);
		atomic_fetch_add(&gFrames, 1);

		// mpv does not promise to leave its internal framebuffer unbound.
		// Restoring the layer's target matters for the flush below, and
		// sampling the wrong one reports a black picture that is fine.
		glBindFramebuffer(GL_FRAMEBUFFER, (GLuint)target);
		if (gProbeWanted) {
			glReadPixels(width / 2, (int)(height * 0.75), 1, 1, GL_RGBA, GL_UNSIGNED_BYTE, gTopPixel);
			glReadPixels(width / 2, (int)(height * 0.25), 1, 1, GL_RGBA, GL_UNSIGNED_BYTE, gBottomPixel);
			gProbeWanted = 0;
			pthread_cond_broadcast(&gProbeCond);
		}

		if (gCaptureWanted) {
			free(gCaptureBuf);
			gCaptureBuf = malloc((size_t)width * (size_t)height * 4);
			if (gCaptureBuf != NULL) {
				glPixelStorei(GL_PACK_ALIGNMENT, 1);
				glReadPixels(0, 0, width, height, GL_RGBA, GL_UNSIGNED_BYTE, gCaptureBuf);
			}
			gCaptureW = width;
			gCaptureH = height;
			gCaptureWanted = 0;
			pthread_cond_broadcast(&gCaptureCond);
		}
	} else if (drawable) {
		glViewport(0, 0, width, height);
		glClearColor(0.0f, 0.0f, 0.0f, 1.0f);
		glClear(GL_COLOR_BUFFER_BIT);
	}

	pthread_mutex_unlock(&gLock);
	[super drawInCGLContext:ctx pixelFormat:pixelFormat forLayerTime:timeInterval displayTime:timeStamp];
}

@end

static void pkp_surface_detach_main(pkp_surface_lifetime *lifetime);

int pkp_surface_attach(void *nsWindow, mpv_handle *mpv, pkp_surface_lifetime *lifetime, char **err) {
	__block int rc = 0;
	__block char *message = NULL;

    if (!pkp_surface_lifetime_active(lifetime)) return -1;
	pkp_main_sync(^{
      if (!pkp_surface_lifetime_enter(lifetime)) { rc = -1; return; }
      @try {
	  if (gLayer != nil) {
		  if (gOwner != lifetime) {
			  rc = -1;
			  message = strdup("video surface belongs to another client");
			  return;
		  }
		  if (atomic_load(&gCreateState) != 1) {
			  pkp_surface_detach_main(lifetime);
		  } else {
			  return;
		  }
	  }
	  NSWindow *window = (NSWindow *)nsWindow;
	  NSView *content = [window contentView];
	  if (content == nil) {
		  rc = -1;
		  message = strdup("window has no content view yet");
		  return;
	  }

	  // Wails only switches the webview's background off when built with
	  // -tags private_mac_apis; its default build leaves WKWebView painting
	  // the window colour over everything beneath it, which is exactly where
	  // this layer lives. The video would render perfectly and never be seen.
	  // WebKit has honoured this key since WebKit1; a refusal is reported
	  // before anything is built, so a later attach starts clean.
	  NSView *webview = pkp_find_webview(content);
	  if (webview != nil) {
		  @try {
			  [webview setValue:@NO forKey:@"drawsBackground"];
		  } @catch (NSException *exception) {
			  rc = -1;
			  message = strdup([[NSString stringWithFormat:@"webview stays opaque: %@", exception.reason] UTF8String]);
			  return;
		  }
	  }

      gOwner = lifetime;
      atomic_store(&gSurfacePresent, 1);
	  pthread_mutex_lock(&gLock);
	  gMpv = mpv;
	  gLayer = [[PkpVideoLayer alloc] init];
	  atomic_store(&gVisible, 0);
	  atomic_store(&gCreateState, 0);
	  gCreateError[0] = '\0';
	  pthread_mutex_unlock(&gLock);

	  gLayer.opaque = YES;
	  gLayer.needsDisplayOnBoundsChange = YES;
	  gLayer.contentsScale = window.backingScaleFactor;
	  // No zPosition override: sibling layers already composite in view
	  // order, and pushing this one back would also put it behind the
	  // backdrop effect view Wails inserts for translucent windows.
	  // Leave asynchronous off: it polls canDraw on every display refresh.
	  [[NSNotificationCenter defaultCenter] addObserver:gLayer selector:@selector(windowVisibilityChanged:)
	                                              name:NSWindowDidChangeOcclusionStateNotification object:nil];

	  // Layer-hosting, not layer-backed: assigning the layer before asking
	  // for wantsLayer is what makes AppKit leave it alone.
	  gHost = [[NSView alloc] initWithFrame:NSMakeRect(0, 0, 2, 2)];
	  [gHost setLayer:gLayer];
	  [gHost setWantsLayer:YES];

	  if (webview != nil) {
		  [content addSubview:gHost positioned:NSWindowBelow relativeTo:webview];
	  } else {
		  [content addSubview:gHost];
	  }
	  pkp_update_visibility();
	  [gLayer setNeedsDisplay];
      } @finally {
          pkp_surface_lifetime_leave(lifetime);
      }
	});

	if (rc != 0) {
		if (err != NULL) {
			*err = message != NULL ? message : strdup("surface attach failed");
		} else {
			free(message);
		}
		return rc;
	}
	if ([NSThread isMainThread]) return 0;
	return pkp_surface_wait_ready(lifetime, err);
}

int pkp_surface_wait_ready(pkp_surface_lifetime *lifetime, char **err) {
	if ([NSThread isMainThread] && atomic_load(&gCreateState) == 0) {
		if (err != NULL) *err = strdup("surface initialization must be awaited off the UI thread");
		return -1;
	}
	// A visible bootstrap draw creates the render context. The UI caller
	// returns before that draw; the worker waits here for its result.
    for (int i = 0; i < 300 && atomic_load(&gCreateState) == 0 && pkp_surface_lifetime_active(lifetime); i++) {
		usleep(10000);
	}
    pthread_mutex_lock(&gLock);
    int state = atomic_load(&gCreateState);
    int active = pkp_surface_lifetime_active(lifetime);
    if (!active || state != 1) {
        if (err != NULL) {
            *err = strdup(state == -1 ? gCreateError : "the video layer never drew a frame");
        }
        pthread_mutex_unlock(&gLock);
        if (![NSThread isMainThread] && active && state != 1) {
            pkp_surface_detach(lifetime);
        }
        return -1;
    }
    pthread_mutex_unlock(&gLock);
    return 0;
}

int pkp_surface_move(void *nsWindow, pkp_surface_lifetime *lifetime, char **err) {
	__block int rc = 0;
	__block char *message = NULL;

	pkp_main_sync(^{
      if (!pkp_surface_lifetime_enter(lifetime)) { rc = -1; return; }
      @try {
      if (gOwner != lifetime) { rc = -1; return; }
	  if (gHost == nil) {
		  rc = -1;
		  message = strdup("no video surface to move");
		  return;
	  }
	  NSWindow *window = (NSWindow *)nsWindow;
	  NSView *content = [window contentView];
	  if (content == nil) {
		  rc = -1;
		  message = strdup("window has no content view yet");
		  return;
	  }
	  // Same reason as attach: the target window's webview paints the window
	  // colour over everything beneath it until told not to.
	  NSView *webview = pkp_find_webview(content);
	  if (webview != nil) {
		  @try {
			  [webview setValue:@NO forKey:@"drawsBackground"];
		  } @catch (NSException *exception) {
			  rc = -1;
			  message = strdup([[NSString stringWithFormat:@"webview stays opaque: %@", exception.reason] UTF8String]);
			  return;
		  }
	  }

	  [gHost setHidden:YES];
	  pkp_update_visibility();
	  if ([gHost superview] != content) {
		  // removeFromSuperview drops the old window's reference; the one
		  // taken at attach keeps the view, its layer and the GL context alive.
		  [gHost removeFromSuperview];
		  if (webview != nil) {
			  [content addSubview:gHost positioned:NSWindowBelow relativeTo:webview];
		  } else {
			  [content addSubview:gHost];
		  }
	  }
	  gLayer.contentsScale = window.backingScaleFactor;
      } @finally {
          pkp_surface_lifetime_leave(lifetime);
      }
	});

	if (rc != 0) {
		if (err != NULL) {
			*err = message != NULL ? message : strdup("surface move failed");
		} else {
			free(message);
		}
	}
	return rc;
}

void pkp_surface_set_rect(pkp_surface_lifetime *lifetime, double x, double y, double w, double h, int visible) {
	if (!atomic_load(&gSurfacePresent)) {
		return;
	}
	pkp_main_sync(^{
	  if (!pkp_surface_lifetime_enter(lifetime)) return;
      @try {
      if (gOwner != lifetime) return;
	  if (gHost == nil) {
		  return;
	  }
	  NSView *content = [gHost superview];
	  if (content == nil) {
		  return;
	  }
	  // Web coordinates grow downward from the top-left; AppKit's unflipped
	  // content view grows upward from the bottom-left.
	  CGFloat contentHeight = content.bounds.size.height;
	  [gHost setFrame:NSMakeRect(x, contentHeight - (y + h), w, h)];
	  [gHost setHidden:visible ? NO : YES];
	  pkp_update_visibility();

	  NSWindow *window = [gHost window];
	  if (window != nil && gLayer.contentsScale != window.backingScaleFactor) {
		  gLayer.contentsScale = window.backingScaleFactor;
		  [gLayer setNeedsDisplay];
	  }
      } @finally {
          pkp_surface_lifetime_leave(lifetime);
      }
	});
}

static void pkp_surface_detach_main(pkp_surface_lifetime *lifetime) {
      if (gOwner != lifetime) return;
      [[NSNotificationCenter defaultCenter] removeObserver:gLayer];
      pthread_mutex_lock(&gLock);
      if (gRender != NULL) {
          CGLContextObj previous = CGLGetCurrentContext();
          CGLSetCurrentContext(gContext);
          mpv_render_context_set_update_callback(gRender, NULL, NULL);
          mpv_render_context_free(gRender);
          gRender = NULL;
          CGLSetCurrentContext(previous == gContext ? NULL : previous);
          CGLReleaseContext(gContext);
          gContext = NULL;
          // Cancel on the source's serial queue after unregistering mpv:
          // no pending wake can touch a later surface.
          dispatch_source_cancel(gUpdates);
          dispatch_release(gUpdates);
          gUpdates = NULL;
      }
      atomic_store(&gCreateState, 0);
      gMpv = NULL;
      gProbeWanted = 0;
      memset(gTopPixel, 0, sizeof(gTopPixel));
      memset(gBottomPixel, 0, sizeof(gBottomPixel));
      pthread_cond_broadcast(&gProbeCond);
      gCaptureWanted = 0;
      pthread_cond_broadcast(&gCaptureCond);
      pthread_mutex_unlock(&gLock);
      if (gHost != nil) {
          [gHost removeFromSuperview];
          [gHost release];
          gHost = nil;
      }
      pthread_mutex_lock(&gLock);
      PkpVideoLayer *layer = gLayer;
      gLayer = nil;
      pthread_mutex_unlock(&gLock);
      [layer release];
      gOwner = NULL;
      atomic_store(&gSurfacePresent, 0);
}

void pkp_surface_detach(pkp_surface_lifetime *lifetime) {
    if (!atomic_load(&gSurfacePresent)) return;
    pkp_main_sync(^{
      pkp_surface_detach_main(lifetime);
    });
}

static struct timespec pkp_deadline(int timeout_ms) {
	struct timespec deadline;
	clock_gettime(CLOCK_REALTIME, &deadline);
	deadline.tv_sec += timeout_ms / 1000;
	deadline.tv_nsec += (long)(timeout_ms % 1000) * 1000000L;
	if (deadline.tv_nsec >= 1000000000L) {
		deadline.tv_sec += 1;
		deadline.tv_nsec -= 1000000000L;
	}
	return deadline;
}

int pkp_surface_capture(int timeout_ms, unsigned char **rgba, int *width, int *height) {
	*rgba = NULL;
	*width = 0;
	*height = 0;
	struct timespec deadline = pkp_deadline(timeout_ms);
	pthread_mutex_lock(&gLock);
	if (gRender == NULL) {
		pthread_mutex_unlock(&gLock);
		return -1;
	}
	free(gCaptureBuf);
	gCaptureBuf = NULL;
	gCaptureWanted = 1;
	pkp_request_update(gUpdates);
	int rc = 0;
	while (gCaptureWanted && rc == 0) {
		rc = pthread_cond_timedwait(&gCaptureCond, &gLock, &deadline);
	}
	if (gCaptureWanted || gCaptureBuf == NULL) {
		// Timed out: the layer is not drawing (hidden, or no window on
		// screen). Withdraw the request so a later draw does not spend
		// time on it.
		gCaptureWanted = 0;
		pthread_mutex_unlock(&gLock);
		return -2;
	}
	*rgba = gCaptureBuf;
	*width = gCaptureW;
	*height = gCaptureH;
	gCaptureBuf = NULL;
	pthread_mutex_unlock(&gLock);
	return 0;
}

char *pkp_surface_describe(void) {
	// Same reason as detach: with no surface there is nothing to ask the
	// main thread, and hopping there would hang in a process that is not
	// draining the main queue.
	if (!atomic_load(&gSurfacePresent)) {
		return strdup("surface=none");
	}

	// Built and copied inside the block: an autoreleased NSString created on
	// the main thread can be drained before the calling thread reads it.
	__block char *copy = NULL;
	pkp_main_sync(^{
	  NSString *text = nil;
	  if (gHost == nil) {
		  text = @"surface=none";
	  } else {
		  NSView *content = [gHost superview];
		  NSInteger index = content != nil ? [[content subviews] indexOfObject:gHost] : -1;
		  NSInteger total = content != nil ? (NSInteger)[[content subviews] count] : 0;
		  NSRect frame = [gHost frame];
		  NSString *webview = @"missing";
		  NSView *sibling = pkp_find_webview(content);
		  if (sibling != nil) {
			  @try {
				  webview = [[sibling valueForKey:@"drawsBackground"] boolValue] ? @"opaque" : @"clear";
			  } @catch (NSException *exception) {
				  webview = @"unknown";
			  }
		  }
		  text = [NSString
		      stringWithFormat:
		          @"surface=live render=%d state=%d hidden=%d frame=%.0f,%.0f %.0fx%.0f "
		          @"window=%ld subview=%ld/%ld hosted=%d scale=%.1f async=%d frames=%llu "
		          @"skipped=%llu laststatus=0x%x webview=%@",
		          atomic_load(&gCreateState) == 1, atomic_load(&gCreateState), [gHost isHidden],
		          frame.origin.x, frame.origin.y, frame.size.width, frame.size.height,
		          [gHost window] != nil ? (long)[[gHost window] windowNumber] : 0L, (long)index, (long)total,
		          [gHost layer] == gLayer, gLayer != nil ? gLayer.contentsScale : 0.0,
		          gLayer != nil ? gLayer.asynchronous : 0, atomic_load(&gFrames),
		          atomic_load(&gSkipped), atomic_load(&gLastStatus), webview];
	  }
	  copy = strdup([text UTF8String]);
	});
	return copy;
}

int pkp_surface_attached(void) { return atomic_load(&gCreateState) == 1; }

unsigned long long pkp_surface_frames(void) { return atomic_load(&gFrames); }

void pkp_surface_probe(unsigned char *top_rgba, unsigned char *bottom_rgba) {
	pthread_mutex_lock(&gLock);
	// The attach log runs on the drawing thread itself; never make it
	// wait for a draw or request a readback. Hidden layers keep skipping.
	if (gRender != NULL && atomic_load(&gVisible) && ![NSThread isMainThread]) {
		struct timespec deadline = pkp_deadline(250);
		unsigned long long after = atomic_load(&gFrames);
		gProbeWanted = 1;
		pkp_request_update(gUpdates);
		while (gProbeWanted && atomic_load(&gFrames) == after) {
			if (pthread_cond_timedwait(&gProbeCond, &gLock, &deadline) != 0 && atomic_load(&gFrames) == after) {
				gProbeWanted = 0;
				pthread_cond_broadcast(&gProbeCond);
				break;
			}
		}
	}
	if (top_rgba != NULL) {
		memcpy(top_rgba, gTopPixel, 4);
	}
	if (bottom_rgba != NULL) {
		memcpy(bottom_rgba, gBottomPixel, 4);
	}
	pthread_mutex_unlock(&gLock);
}
