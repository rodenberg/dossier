//go:build !darwin

package windowchrome

import "unsafe"

func lockToolbar(unsafe.Pointer) {}
