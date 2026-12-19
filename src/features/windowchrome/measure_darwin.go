//go:build darwin && !purego

package windowchrome

/*
#cgo CFLAGS: -x objective-c
#cgo LDFLAGS: -framework Cocoa
#import <Cocoa/Cocoa.h>

typedef struct {
	int available;
	double center;
	double trailingEdge;
} WindowControlsMetrics;

// measureWindowControls locates the traffic lights in the content view,
// which covers the whole window when the title bar is transparent. In full
// screen the controls move to a separate toolbar window that slides over the
// page, so they take no room in it.
static WindowControlsMetrics measureWindowControls(void *pointer) {
	WindowControlsMetrics metrics = {0, 0, 0};
	NSWindow *window = (__bridge NSWindow *)pointer;
	NSButton *closeButton = [window standardWindowButton:NSWindowCloseButton];
	NSButton *zoomButton = [window standardWindowButton:NSWindowZoomButton];
	NSView *content = window.contentView;
	if (closeButton == nil || zoomButton == nil || content == nil || closeButton.hidden ||
		(window.styleMask & NSWindowStyleMaskFullScreen) != 0 || closeButton.window != window) {
		return metrics;
	}
	NSRect closeFrame = [closeButton convertRect:closeButton.bounds toView:content];
	NSRect zoomFrame = [zoomButton convertRect:zoomButton.bounds toView:content];
	CGFloat height = content.bounds.size.height;
	CGFloat centerFromBottom = NSMidY(closeFrame);
	metrics.available = 1;
	metrics.center = content.isFlipped ? centerFromBottom : height - centerFromBottom;
	metrics.trailingEdge = NSMaxX(zoomFrame);
	return metrics;
}
*/
import "C"

import "unsafe"

func measure(window unsafe.Pointer) Metrics {
	metrics := C.measureWindowControls(window)
	if metrics.available == 0 {
		return Metrics{}
	}
	return Metrics{
		Available:            true,
		ControlsCenter:       float64(metrics.center),
		ControlsTrailingEdge: float64(metrics.trailingEdge),
	}
}
