//go:build !unix

package sandbox

import "io/fs"

func identity(fs.FileInfo) int64 { return 0 }
