package app

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"dossier/src/shared/preferences"
)

// Device preference keys of the window bounds.
const (
	windowBoundsKey = "window.bounds"
)

// The largest window the app restores; beyond it the saved value is taken
// for damaged and the default is used.
const maximumWindowSide = 10000

// windowBounds is the size and position of the main window on this device.
type windowBounds struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}

// valid reports whether saved bounds can be restored.
func (bounds windowBounds) valid() bool {
	return bounds.Width >= mainWindowMinWidth && bounds.Height >= mainWindowMinHeight &&
		bounds.Width <= maximumWindowSide && bounds.Height <= maximumWindowSide
}

// savedWindowBounds reads the bounds of the last session. The second value
// is false when nothing usable was saved.
func savedWindowBounds(store preferences.Store) (windowBounds, bool) {
	bounds := windowBounds{}
	preferences.JSON(store, windowBoundsKey, &bounds)
	return bounds, bounds.valid()
}

// rememberWindowBounds saves the bounds whenever the window is moved,
// resized or closed, so the next launch restores them.
func rememberWindowBounds(store preferences.Store, window *application.WebviewWindow) {
	save := func(*application.WindowEvent) {
		width, height := window.Size()
		x, y := window.Position()
		bounds := windowBounds{X: x, Y: y, Width: width, Height: height}
		if bounds.valid() && !window.IsFullscreen() && !window.IsMinimised() {
			_ = preferences.SetJSON(store, windowBoundsKey, bounds)
		}
	}
	window.OnWindowEvent(events.Common.WindowDidResize, save)
	window.OnWindowEvent(events.Common.WindowDidMove, save)
	window.OnWindowEvent(events.Common.WindowClosing, save)
}

// restoreWindowBounds puts the window back where it was, but only where it
// still fits inside a screen: a display that is gone must not leave the
// window out of reach.
func restoreWindowBounds(window *application.WebviewWindow, bounds windowBounds) {
	screen, err := window.GetScreen()
	if err != nil || screen == nil {
		return
	}
	area := screen.WorkArea
	inside := bounds.X >= area.X && bounds.Y >= area.Y &&
		bounds.X+bounds.Width <= area.X+area.Width && bounds.Y+bounds.Height <= area.Y+area.Height
	if inside {
		window.SetPosition(bounds.X, bounds.Y)
	}
}
