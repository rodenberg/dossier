//go:build unix

package atomicfile

import "golang.org/x/sys/unix"

// MayWrite asks the system whether the directory accepts new files,
// without creating anything.
func MayWrite(directory string) bool {
	return unix.Access(directory, unix.W_OK) == nil
}
