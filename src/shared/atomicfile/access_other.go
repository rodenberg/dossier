//go:build !unix

package atomicfile

// MayWrite cannot ask without writing on this system; setup finds out.
func MayWrite(string) bool {
	return true
}
