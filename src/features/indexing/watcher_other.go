//go:build !darwin

package indexing

import (
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/fsnotify/fsnotify"
)

// newWatcher subscribes to a folder tree by watching each folder, adding
// the folders created later. It returns the function that disposes it.
func newWatcher(root string, deliver func(paths []string, overflow bool)) (func(), error) {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	add := func(directory string) {
		_ = filepath.WalkDir(directory, func(path string, entry fs.DirEntry, err error) error {
			if err != nil || !entry.IsDir() {
				return nil
			}
			if strings.HasPrefix(entry.Name(), ".") && path != root {
				return filepath.SkipDir
			}
			_ = watcher.Add(path)
			return nil
		})
	}
	add(root)
	go func() {
		for {
			select {
			case event, open := <-watcher.Events:
				if !open {
					return
				}
				if event.Has(fsnotify.Create) {
					add(event.Name)
				}
				deliver([]string{event.Name}, false)
			case _, open := <-watcher.Errors:
				if !open {
					return
				}
				deliver(nil, true)
			}
		}
	}()
	return func() { _ = watcher.Close() }, nil
}
