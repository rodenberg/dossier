package indexing

import (
	"path/filepath"
	"testing"
	"time"
)

// attachLoop gives the service a watcher loop without a system watcher
// behind it, so a test delivers the events itself. Stopping the service
// disposes it like a real one.
func (fixture *scanFixture) attachLoop() *watchLoop {
	loop := &watchLoop{current: fixture.dossier.Session, pending: map[string]bool{}}
	fixture.service.mutex.Lock()
	fixture.service.watch = loop
	fixture.service.mutex.Unlock()
	return loop
}

func TestWatcherCoalescesABurstIntoOnePass(t *testing.T) {
	fixture := newScanFixture(t)
	dossier := fixture.dossier
	dossier.Write("projects/alpha/index.md", "# Alpha\n")
	fixture.expectComplete(fixture.fullScan())
	dossier.Events.Reset()
	loop := fixture.attachLoop()

	// A temporary save followed by its rename, then a second file: three
	// deliveries inside the window.
	temporary := dossier.Write("projects/alpha/notes.md.saving", "# Notes\n")
	fixture.service.enqueue(loop, []string{temporary}, false)
	fixture.rename("projects/alpha/notes.md.saving", "projects/alpha/notes.md")
	fixture.service.enqueue(loop, []string{temporary, dossier.Path("projects/alpha/notes.md")}, false)
	fixture.service.enqueue(loop, []string{dossier.Write("projects/alpha/second.md", "# Second\n")}, false)
	if fixture.dossier.Count(`SELECT count(*) FROM files`) != 1 {
		t.Fatal("the events must wait for the end of the burst")
	}

	// The pass tells the window last, once everything is written.
	fixture.eventually("the pass of the burst is over", func() bool {
		return len(fixture.treeEvents()) > 0
	})
	fixture.expectIndexedPaths("projects/alpha/index.md", "projects/alpha/notes.md", "projects/alpha/second.md")
	if events := fixture.treeEvents(); len(events) != 1 {
		t.Fatalf("a burst is one pass and one change of the tree, found %+v", events)
	}
	if runs := dossier.Count(`SELECT count(*) FROM scan_runs`); runs != 1 {
		t.Fatalf("a burst without lost events needs no scan, found %d runs", runs)
	}
}

func TestWatcherQueuesAScanWhenEventsWereLost(t *testing.T) {
	cases := []struct {
		name    string
		deliver func(fixture *scanFixture, loop *watchLoop)
	}{
		{name: "the system dropped events", deliver: func(fixture *scanFixture, loop *watchLoop) {
			fixture.service.enqueue(loop, nil, true)
		}},
		{name: "an event names a path outside the dossier", deliver: func(fixture *scanFixture, loop *watchLoop) {
			fixture.service.enqueue(loop, []string{filepath.Join(filepath.Dir(fixture.dossier.Root), "elsewhere", "file.md")}, false)
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fixture := newScanFixture(t)
			dossier := fixture.dossier
			dossier.Write("projects/alpha/index.md", "# Alpha\n")
			dossier.Write("projects/alpha/gone.md", "# Gone\n")
			fixture.expectComplete(fixture.fullScan())
			loop := fixture.attachLoop()

			// Changes nobody reported.
			fixture.remove("projects/alpha/gone.md")
			dossier.Write("projects/beta/new.md", "# New\n")
			testCase.deliver(fixture, loop)

			fixture.eventually("the scan that catches up has run", func() bool {
				return dossier.Count(`SELECT count(*) FROM scan_runs WHERE scope = 'quick' AND state = 'complete'`) == 1
			})
			fixture.expectIndexedPaths("projects/alpha/index.md", "projects/beta/new.md")
		})
	}
}

func TestStoppedWatcherIgnoresLateEvents(t *testing.T) {
	fixture := newScanFixture(t)
	dossier := fixture.dossier
	dossier.Write("projects/alpha/index.md", "# Alpha\n")
	fixture.expectComplete(fixture.fullScan())
	loop := fixture.attachLoop()

	// Events are waiting when the dossier closes.
	fixture.service.enqueue(loop, []string{dossier.Write("projects/alpha/late.md", "# Late\n")}, false)
	fixture.service.Stop(dossier.Session)
	fixture.service.enqueue(loop, []string{dossier.Write("projects/alpha/later.md", "# Later\n")}, false)

	time.Sleep(coalesceWindow + 200*time.Millisecond)
	fixture.expectIndexedPaths("projects/alpha/index.md")
	loop.mutex.Lock()
	queued := len(loop.pending)
	loop.mutex.Unlock()
	if queued > 1 {
		t.Fatalf("a stopped watcher queued %d more paths", queued-1)
	}
}

// TestWatcherReportsExternalChanges runs the real watcher of the system:
// it is subscribed before the baseline scan and follows what another
// program does to the folder afterwards.
func TestWatcherReportsExternalChanges(t *testing.T) {
	if testing.Short() {
		t.Skip("the system watcher takes about a second per change")
	}
	fixture := newScanFixture(t)
	dossier := fixture.dossier
	dossier.Write("projects/alpha/index.md", "# Alpha\n")

	fixture.service.Start(dossier.Session)
	fixture.service.mutex.Lock()
	watching := fixture.service.watch != nil
	fixture.service.mutex.Unlock()
	if !watching {
		t.Skip("this system cannot watch the temporary folder")
	}
	baseline := fixture.waitForScan(fixture.service.Status().RunID)
	if baseline.Scope != ScopeQuick {
		t.Fatalf("the baseline scan of a dossier that opens has scope %q", baseline.Scope)
	}
	fixture.indexed("projects/alpha/index.md")

	dossier.Write("projects/alpha/created.md", "# Created\n\nAbout pangolins.\n")
	fixture.eventually("the created file is indexed", func() bool {
		return len(fixture.matches("pangolins")) == 1
	})

	dossier.Write("projects/alpha/created.md", "# Created\n\nNow about armadillos.\n")
	fixture.eventually("the saved file is read again", func() bool {
		return len(fixture.matches("armadillos")) == 1 && len(fixture.matches("pangolins")) == 0
	})

	dossier.Write("projects/gamma/deep/nested.md", "# Nested\n")
	fixture.eventually("the new folders are indexed", func() bool {
		_, found := fixture.find("projects/gamma/deep/nested.md")
		return found
	})

	fixture.remove("projects/alpha/created.md")
	fixture.eventually("the removed file left the index", func() bool {
		_, found := fixture.find("projects/alpha/created.md")
		return !found
	})

	// A disposed watcher delivers nothing more.
	fixture.service.Stop(dossier.Session)
	dossier.Write("projects/alpha/after-stop.md", "# After\n")
	time.Sleep(coalesceWindow + streamSettleTime)
	fixture.expectNotIndexed("projects/alpha/after-stop.md")
}

// streamSettleTime is longer than the latency of the system event stream.
const streamSettleTime = 700 * time.Millisecond
