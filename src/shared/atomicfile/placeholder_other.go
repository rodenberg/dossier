//go:build !darwin

package atomicfile

import "io/fs"

// Dataless reports whether a file is an online-only placeholder; other
// systems have no such flag.
func Dataless(fs.FileInfo) bool {
	return false
}
