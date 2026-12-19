//go:build !darwin

package windowchrome

import "unsafe"

func measure(unsafe.Pointer) Metrics {
	return Metrics{}
}
