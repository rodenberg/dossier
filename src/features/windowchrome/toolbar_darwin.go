//go:build darwin && !purego

package windowchrome

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

// lockToolbar removes the "Icon and Text" menu macOS opens on a right click
// of the toolbar, which here holds no item.
static void lockToolbar(void *pointer) {
#if __MAC_OS_X_VERSION_MAX_ALLOWED >= 150000
	if (@available(macOS 15.0, *)) {
		NSWindow *window = (__bridge NSWindow *)pointer;
		window.toolbar.allowsDisplayModeCustomization = NO;
	}
#endif
}
*/
import "C"

import "unsafe"

func lockToolbar(window unsafe.Pointer) {
	C.lockToolbar(window)
}
