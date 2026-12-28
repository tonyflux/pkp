//go:build darwin && !server

#import <Cocoa/Cocoa.h>

extern void pkpLaunchDocument(uintptr_t handle, char *url);

@interface PKPLaunchDocuments : NSObject
@property(nonatomic) uintptr_t handle;
@end

@implementation PKPLaunchDocuments
- (void)willLaunch:(NSNotification *)note {
	[[NSAppleEventManager sharedAppleEventManager] setEventHandler:self
	    andSelector:@selector(openDocuments:reply:) forEventClass:kCoreEventClass andEventID:kAEOpenDocuments];
}

- (void)openDocuments:(NSAppleEventDescriptor *)event reply:(NSAppleEventDescriptor *)reply {
	NSAppleEventDescriptor *files = [event paramDescriptorForKeyword:keyDirectObject];
	for (NSInteger i = 1; i <= files.numberOfItems; i++) {
		NSURL *url = [files descriptorAtIndex:i].fileURLValue;
		if (url.isFileReferenceURL) url = url.filePathURL;
		if (url.isFileURL) pkpLaunchDocument(self.handle, (char *)url.absoluteString.UTF8String);
	}
}
@end

void *pkp_watch_launch_documents(uintptr_t handle) {
	PKPLaunchDocuments *observer = [[PKPLaunchDocuments alloc] init];
	observer.handle = handle;
	[[NSNotificationCenter defaultCenter] addObserver:observer selector:@selector(willLaunch:)
	    name:NSApplicationWillFinishLaunchingNotification object:nil];
	return observer;
}

void pkp_unwatch_launch_documents(void *observer) {
	[[NSNotificationCenter defaultCenter] removeObserver:(id)observer];
	[(id)observer release];
}
