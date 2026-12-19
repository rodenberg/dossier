//go:build darwin

package indexing

import (
	"path/filepath"
	"time"

	"github.com/fsnotify/fsevents"
)

// streamLatency lets the system gather the events of a burst.
const streamLatency = 300 * time.Millisecond

// newWatcher subscribes to a folder tree with one FSEvents stream, which
// follows every folder below it without a file descriptor per folder. It
// returns the function that disposes the stream.
func newWatcher(root string, deliver func(paths []string, overflow bool)) (func(), error) {
	stream := &fsevents.EventStream{
		Paths:   []string{root},
		Latency: streamLatency,
		Flags:   fsevents.FileEvents | fsevents.WatchRoot | fsevents.NoDefer,
	}
	if err := stream.Start(); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case events, open := <-stream.Events:
				if !open {
					return
				}
				paths := make([]string, 0, len(events))
				overflow := false
				for _, event := range events {
					if event.Flags&(fsevents.MustScanSubDirs|fsevents.UserDropped|fsevents.KernelDropped|fsevents.RootChanged) != 0 {
						overflow = true
						continue
					}
					path := event.Path
					if !filepath.IsAbs(path) {
						path = "/" + path
					}
					paths = append(paths, filepath.Clean(path))
				}
				deliver(paths, overflow)
			}
		}
	}()
	return func() {
		close(done)
		stream.Stop()
	}, nil
}
