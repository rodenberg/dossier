//go:build darwin && purego

package windowchrome

import (
	"unsafe"

	"github.com/ebitengine/purego/objc"
)

// lockToolbar removes the "Icon and Text" menu macOS opens on a right click
// of the toolbar, which here holds no item. Release builds use this one.
func lockToolbar(window unsafe.Pointer) {
	toolbar := objc.ID(uintptr(window)).Send(objc.RegisterName("toolbar"))
	setter := objc.RegisterName("setAllowsDisplayModeCustomization:")
	// The selector exists from macOS 15.
	if toolbar != 0 && objc.Send[bool](toolbar, objc.RegisterName("respondsToSelector:"), setter) {
		toolbar.Send(setter, false)
	}
}
