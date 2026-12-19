//go:build darwin

package atomicfile

import "golang.org/x/sys/unix"

// renameExclusive renames without replacing, atomically: the kernel fails
// with EEXIST when the destination exists.
func renameExclusive(source string, destination string) error {
	return unix.RenamexNp(source, destination, unix.RENAME_EXCL)
}
