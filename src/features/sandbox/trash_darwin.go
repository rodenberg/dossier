//go:build darwin && cgo

package sandbox

/*
#cgo CFLAGS: -x objective-c -fobjc-arc
#cgo LDFLAGS: -framework Foundation
#include <stdlib.h>
#import <Foundation/Foundation.h>

static int dossier_trash(const char *path) {
	@autoreleasepool {
		NSURL *url = [NSURL fileURLWithPath:[NSString stringWithUTF8String:path]];
		return [[NSFileManager defaultManager] trashItemAtURL:url resultingItemURL:nil error:nil] ? 1 : 0;
	}
}
*/
import "C"

import (
	"errors"
	"unsafe"
)

// moveToTrash moves a file or folder to the macOS Trash.
func moveToTrash(path string) error {
	name := C.CString(path)
	defer C.free(unsafe.Pointer(name))
	if C.dossier_trash(name) != 1 {
		return errors.New("it could not be moved to the Trash")
	}
	return nil
}
