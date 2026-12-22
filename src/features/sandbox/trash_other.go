//go:build !darwin || !cgo

package sandbox

import "errors"

// moveToTrash has no Trash to use here: nothing is removed.
func moveToTrash(string) error {
	return errors.New("there is no Trash on this system")
}
