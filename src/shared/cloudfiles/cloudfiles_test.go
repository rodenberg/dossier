package cloudfiles

import (
	"errors"
	"sync"
	"testing"
	"time"
)

func TestFilesAreReadOnceAndFailuresWait(t *testing.T) {
	var mutex sync.Mutex
	reads := map[string]int{}
	clock := time.Now()
	downloader := NewDownloader()
	downloader.now = func() time.Time { return clock }
	release := make(chan struct{})
	downloader.read = func(path string) error {
		<-release
		mutex.Lock()
		defer mutex.Unlock()
		reads[path]++
		if path == "broken" {
			return errors.New("offline")
		}
		return nil
	}
	paths := []string{"one", "two", "three", "four", "five", "broken"}
	if added := downloader.Request(paths); added != len(paths) {
		t.Fatalf("queued %d", added)
	}
	if added := downloader.Request(paths); added != 0 {
		t.Fatalf("queued %d again", added)
	}
	close(release)
	settle(t, downloader)

	if added := downloader.Request([]string{"broken"}); added != 0 {
		t.Fatal("a file that failed must wait")
	}
	clock = clock.Add(retryDelay)
	if added := downloader.Request([]string{"broken"}); added != 1 {
		t.Fatal("a file that failed must be tried again later")
	}
	settle(t, downloader)
	for _, path := range paths {
		wanted := 1
		if path == "broken" {
			wanted = 2
		}
		if reads[path] != wanted {
			t.Errorf("%s was read %d times", path, reads[path])
		}
	}
}

func settle(t *testing.T, downloader *Downloader) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		downloader.mutex.Lock()
		idle := downloader.running == 0
		downloader.mutex.Unlock()
		if idle {
			return
		}
	}
	t.Fatal("the downloads did not end")
}
