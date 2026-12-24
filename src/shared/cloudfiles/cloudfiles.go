// Package cloudfiles downloads the online-only files of a synced folder in the
// background, so nothing that needs one ever waits for the network.
package cloudfiles

import (
	"io"
	"log/slog"
	"os"
	"sync"
	"time"
)

const (
	// maximumDownloads run at the same time.
	maximumDownloads = 4
	// retryDelay is how long a file that failed is left alone.
	retryDelay = 5 * time.Minute
)

// Downloader reads files so that the sync client brings their content to this
// Mac. A download that hangs keeps only its own place.
type Downloader struct {
	mutex   sync.Mutex
	queue   []string
	pending map[string]bool
	retryAt map[string]time.Time
	running int

	// read and now are replaceable in tests.
	read func(path string) error
	now  func() time.Time
}

// NewDownloader returns a downloader with nothing to do.
func NewDownloader() *Downloader {
	return &Downloader{pending: map[string]bool{}, retryAt: map[string]time.Time{}, read: readWhole, now: time.Now}
}

// Request queues the files that are not queued yet and returns how many. The
// caller looks at the files again later: a downloaded one is no longer
// online-only.
func (downloader *Downloader) Request(paths []string) int {
	downloader.mutex.Lock()
	defer downloader.mutex.Unlock()
	added := 0
	for _, path := range paths {
		if downloader.pending[path] || downloader.now().Before(downloader.retryAt[path]) {
			continue
		}
		downloader.pending[path] = true
		downloader.queue = append(downloader.queue, path)
		added++
	}
	for range min(added, maximumDownloads-downloader.running) {
		downloader.running++
		go downloader.work()
	}
	return added
}

// Clear forgets the files that are not being downloaded yet.
func (downloader *Downloader) Clear() {
	downloader.mutex.Lock()
	defer downloader.mutex.Unlock()
	for _, path := range downloader.queue {
		delete(downloader.pending, path)
	}
	downloader.queue = nil
}

func (downloader *Downloader) work() {
	for {
		downloader.mutex.Lock()
		if len(downloader.queue) == 0 {
			downloader.running--
			downloader.mutex.Unlock()
			return
		}
		path := downloader.queue[0]
		downloader.queue = downloader.queue[1:]
		downloader.mutex.Unlock()

		err := downloader.read(path)

		downloader.mutex.Lock()
		delete(downloader.pending, path)
		delete(downloader.retryAt, path)
		if err != nil {
			downloader.retryAt[path] = downloader.now().Add(retryDelay)
		}
		downloader.mutex.Unlock()
		if err != nil {
			slog.Warn("downloading an online-only file", "error", err.Error())
		}
	}
}

func readWhole(path string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	_, err = io.Copy(io.Discard, file)
	return err
}
