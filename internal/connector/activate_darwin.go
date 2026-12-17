//go:build darwin

package connector

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

// ibisShowWindow makes this process a regular app (Dock icon while the log
// window is open) and brings the window to the front. The bundle is an agent
// app (LSUIElement), so without this macOS never shows the window.
static void ibisShowWindow(void *win) {
	[NSApp setActivationPolicy:NSApplicationActivationPolicyRegular];
	[NSApp activateIgnoringOtherApps:YES];
	if (win) {
		NSWindow *w = (__bridge NSWindow *)win;
		[w center];
		[w makeKeyAndOrderFront:nil];
	}
}
*/
import "C"

import "unsafe"

func showWindow(win unsafe.Pointer) { C.ibisShowWindow(win) }
