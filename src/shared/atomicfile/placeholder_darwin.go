//go:build darwin

package atomicfile

import (
	"io/fs"
	"syscall"
)

// datalessFlag is SF_DATALESS: the file is a cloud placeholder whose
// content is not on this disk.
const datalessFlag = 0x40000000

// Dataless reports whether a file is an online-only placeholder. Reading it
// would start a download, so previews and scans leave it alone.
func Dataless(information fs.FileInfo) bool {
	status, available := information.Sys().(*syscall.Stat_t)
	return available && status.Flags&datalessFlag != 0
}
