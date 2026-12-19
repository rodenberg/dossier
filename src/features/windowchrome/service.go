// Package windowchrome tells the frontend where the native window controls
// sit, so the web title bar centers on the macOS traffic lights instead of
// guessing their position.
package windowchrome

import (
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Metrics locates the native window controls in the web page coordinates.
type Metrics struct {
	// Available is false where the window draws no native controls in the
	// page, such as Windows and Linux.
	Available bool `json:"available"`
	// ControlsCenter is the distance from the top of the page to the center
	// of the controls, in CSS pixels.
	ControlsCenter float64 `json:"controlsCenter"`
	// ControlsTrailingEdge is the distance from the left of the page to the
	// right edge of the last control, in CSS pixels.
	ControlsTrailingEdge float64 `json:"controlsTrailingEdge"`
}

// Service measures the native window controls.
type Service struct {
	nativeWindow func() unsafe.Pointer
}

// NewService returns a service reading the window given by nativeWindow,
// which is created after the services.
func NewService(nativeWindow func() unsafe.Pointer) *Service {
	return &Service{nativeWindow: nativeWindow}
}

// Metrics measures the controls on the main thread, as AppKit requires.
func (service *Service) Metrics() Metrics {
	window := service.nativeWindow()
	if window == nil {
		return Metrics{}
	}
	return application.InvokeSyncWithResult(func() Metrics { return measure(window) })
}

// LockToolbar disables the native menu of the window toolbar.
func LockToolbar(window unsafe.Pointer) {
	if window != nil {
		application.InvokeSync(func() { lockToolbar(window) })
	}
}
