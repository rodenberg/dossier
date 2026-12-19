//go:build darwin && purego

package windowchrome

import (
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// NSWindowButton values of AppKit.
const (
	closeButtonKind = 0
	zoomButtonKind  = 2
)

// fullScreenStyle is NSWindowStyleMaskFullScreen.
const fullScreenStyle = 1 << 14

type point struct{ X, Y float64 }

type size struct{ Width, Height float64 }

type rectangle struct {
	Origin point
	Size   size
}

// measure locates the traffic lights in the content view, which covers the
// whole window when the title bar is transparent. In full screen the controls
// move to a separate toolbar window that slides over the page, so they take
// no room in it. Release builds use this one.
func measure(pointer unsafe.Pointer) Metrics {
	window := objc.ID(uintptr(pointer))
	standardButton := objc.RegisterName("standardWindowButton:")
	closeButton := window.Send(standardButton, closeButtonKind)
	zoomButton := window.Send(standardButton, zoomButtonKind)
	content := window.Send(objc.RegisterName("contentView"))
	if closeButton == 0 || zoomButton == 0 || content == 0 ||
		objc.Send[bool](closeButton, objc.RegisterName("isHidden")) ||
		objc.Send[uint](window, objc.RegisterName("styleMask"))&fullScreenStyle != 0 ||
		closeButton.Send(objc.RegisterName("window")) != window {
		return Metrics{}
	}

	closeFrame := frameIn(closeButton, content)
	zoomFrame := frameIn(zoomButton, content)
	center := closeFrame.Origin.Y + closeFrame.Size.Height/2
	if !objc.Send[bool](content, objc.RegisterName("isFlipped")) {
		center = boundsOf(content).Size.Height - center
	}
	return Metrics{
		Available:            true,
		ControlsCenter:       center,
		ControlsTrailingEdge: zoomFrame.Origin.X + zoomFrame.Size.Width,
	}
}

func boundsOf(view objc.ID) rectangle {
	return objc.Send[rectangle](view, objc.RegisterName("bounds"))
}

// frameIn returns the bounds of view in the coordinates of target.
func frameIn(view, target objc.ID) rectangle {
	return objc.Send[rectangle](view, objc.RegisterName("convertRect:toView:"), boundsOf(view), target)
}
