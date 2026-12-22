//go:build unix

package sandbox

import (
	"io/fs"
	"syscall"
)

// identity tells a file from another one later given its name.
func identity(information fs.FileInfo) int64 {
	if status, ok := information.Sys().(*syscall.Stat_t); ok {
		return int64(status.Ino)
	}
	return 0
}
