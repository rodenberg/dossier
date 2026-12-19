package session_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"dossier/src/shared/failures"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
	"dossier/src/shared/visibility"
)

// expectKind fails unless err is a failure of the kind.
func expectKind(t *testing.T, err error, kind failures.Kind, context string) {
	t.Helper()
	if !failures.Is(err, kind) {
		t.Errorf("%s: got %v, want a %s failure", context, err, kind)
	}
}

func TestLocateFindsItemsInsideTheRoot(t *testing.T) {
	dossier := sessiontest.New(t)
	current := dossier.Session
	dossier.Write("projects/Annual planning/Scope.md", "# Scope\n")

	cases := []struct {
		relativePath string
		isDirectory  bool
	}{
		{"projects/Annual planning/Scope.md", false},
		{"projects/Annual planning", true},
		{"projects", true},
		{"inbox/unknown", true},
		// The spellings a request can arrive in name the same item.
		{"projects//Annual planning/./Scope.md", false},
		{`projects\Annual planning\Scope.md`, false},
		{"projects/Annual planning/", true},
	}
	for _, testCase := range cases {
		absolute, information, err := current.Locate(testCase.relativePath)
		if err != nil {
			t.Errorf("Locate(%q): %v", testCase.relativePath, err)
			continue
		}
		if information == nil || information.IsDir() != testCase.isDirectory {
			t.Errorf("Locate(%q) found %v, want a directory: %v", testCase.relativePath, information, testCase.isDirectory)
		}
		relative, inside := current.Relative(absolute)
		if !inside || filepath.IsAbs(relative) {
			t.Errorf("Locate(%q) gave %q, which is not inside the root", testCase.relativePath, absolute)
		}
		if reported, err := current.Absolute(testCase.relativePath); err != nil || reported != absolute {
			t.Errorf("Absolute(%q) = %q, %v; Locate gave %q", testCase.relativePath, reported, err, absolute)
		}
	}

	for _, root := range []string{"", ".", "./"} {
		absolute, information, err := current.Locate(root)
		if err != nil || absolute != dossier.Root || information == nil || !information.IsDir() {
			t.Errorf("Locate(%q) = %q, %v, %v; want the root folder", root, absolute, information, err)
		}
	}
}

func TestLocateRejectsLinksAndTraversal(t *testing.T) {
	// The dossier sits inside a temporary folder that also holds files it
	// must never reach.
	outer := t.TempDir()
	root := filepath.Join(outer, "dossier")
	outsideFile := filepath.Join(outer, "outside.md")
	outsideFolder := filepath.Join(outer, "outside-folder")
	if err := os.MkdirAll(outsideFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{outsideFile, filepath.Join(outsideFolder, "secret.md")} {
		if err := os.WriteFile(path, []byte("outside the dossier"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	dossier := sessiontest.New(t, sessiontest.AtRoot(root))
	current := dossier.Session
	dossier.Write("projects/a/note.md", "# Note\n")

	t.Run("traversal", func(t *testing.T) {
		for _, relativePath := range []string{
			"..",
			"../outside.md",
			"../outside-folder/secret.md",
			"projects/../../outside.md",
			"projects/a/../../../outside.md",
			"projects/a/..",
			"projects/../projects/a/note.md",
			`..\outside.md`,
			`projects\..\..\outside.md`,
			outsideFile,
			"/etc/passwd",
			"projects/a/note.md\x00/../../outside.md",
		} {
			absolute, information, err := current.Locate(relativePath)
			expectKind(t, err, failures.KindTargetProtected, "Locate("+strconv.Quote(relativePath)+")")
			if absolute != "" || information != nil {
				t.Errorf("Locate(%q) still gave %q and %v", relativePath, absolute, information)
			}
			reported, err := current.Absolute(relativePath)
			expectKind(t, err, failures.KindTargetProtected, "Absolute("+strconv.Quote(relativePath)+")")
			if reported != "" {
				t.Errorf("Absolute(%q) still gave %q", relativePath, reported)
			}
		}
	})

	t.Run("symbolic links", func(t *testing.T) {
		links := map[string]string{
			"projects/a/link-outside.md":  outsideFile,
			"projects/a/link-inside.md":   dossier.Path("projects/a/note.md"),
			"projects/a/relative-link.md": "note.md",
			"projects/link-folder":        outsideFolder,
			"projects/link-inside-folder": dossier.Path("projects/a"),
			"projects/a/dangling.md":      filepath.Join(outer, "missing.md"),
		}
		for relativePath, target := range links {
			if err := os.Symlink(target, dossier.Path(relativePath)); err != nil {
				t.Skipf("this volume does not support symbolic links: %v", err)
			}
		}
		for _, relativePath := range []string{
			"projects/a/link-outside.md",
			"projects/a/link-inside.md",
			"projects/a/relative-link.md",
			"projects/a/dangling.md",
			"projects/link-folder",
			// A link in the middle of the path is refused as well.
			"projects/link-folder/secret.md",
			"projects/link-inside-folder/note.md",
			"projects/link-folder/missing.md",
		} {
			_, information, err := current.Locate(relativePath)
			expectKind(t, err, failures.KindTargetProtected, "Locate("+strconv.Quote(relativePath)+")")
			if information != nil {
				t.Errorf("Locate(%q) still described what the link points at", relativePath)
			}
		}
		// The real file beside the links is still found.
		if _, _, err := current.Locate("projects/a/note.md"); err != nil {
			t.Errorf("the real file is no longer found: %v", err)
		}
	})

	t.Run("special files", func(t *testing.T) {
		pipe := dossier.Path("projects/a/pipe")
		if err := syscall.Mkfifo(pipe, 0o644); err != nil {
			t.Skipf("this volume does not support named pipes: %v", err)
		}
		_, information, err := current.Locate("projects/a/pipe")
		expectKind(t, err, failures.KindTargetProtected, "Locate of a named pipe")
		if information != nil {
			t.Error("Locate described a named pipe")
		}
	})

	t.Run("missing items", func(t *testing.T) {
		for _, relativePath := range []string{
			"projects/a/missing.md",
			"projects/missing/note.md",
			"missing",
			// A file is not a folder to look into.
			"projects/a/note.md/child.md",
		} {
			absolute, information, err := current.Locate(relativePath)
			expectKind(t, err, failures.KindNotFound, "Locate("+strconv.Quote(relativePath)+")")
			if information != nil {
				t.Errorf("Locate(%q) described a missing item", relativePath)
			}
			// The path is still given, to create the item or report it.
			if relative, inside := current.Relative(absolute); !inside || relative != relativePath {
				t.Errorf("Locate(%q) gave the path %q", relativePath, absolute)
			}
		}
	})

	t.Run("the root is unreachable", func(t *testing.T) {
		offline := &session.Session{Root: filepath.Join(outer, "unmounted"), Mode: session.ModeReadWrite}
		_, _, err := offline.Locate("")
		expectKind(t, err, failures.KindRootOffline, "Locate of the root of an unmounted dossier")
		expectKind(t, offline.Online(), failures.KindRootOffline, "Online on an unmounted dossier")
		// A file where the folder should be is not a dossier either.
		notFolder := &session.Session{Root: outsideFile}
		expectKind(t, notFolder.Online(), failures.KindRootOffline, "Online on a file")
		if err := current.Online(); err != nil {
			t.Errorf("Online on a reachable dossier: %v", err)
		}
	})
}

func TestRelativeKeepsToTheRoot(t *testing.T) {
	dossier := sessiontest.New(t)
	current := dossier.Session
	inside := map[string]string{
		dossier.Root: "",
		dossier.Root + string(filepath.Separator):            "",
		filepath.Join(dossier.Root, "projects"):              "projects",
		filepath.Join(dossier.Root, "projects", "a", "n.md"): "projects/a/n.md",
		filepath.Join(dossier.Root, "..data", "n.md"):        "..data/n.md",
	}
	for absolute, expected := range inside {
		relative, found := current.Relative(absolute)
		if !found || relative != expected {
			t.Errorf("Relative(%q) = %q, %v; want %q", absolute, relative, found, expected)
		}
	}
	outside := []string{
		filepath.Dir(dossier.Root),
		filepath.Join(filepath.Dir(dossier.Root), "other", "n.md"),
		// A sibling that only shares the beginning of the name.
		dossier.Root + "-backup",
		filepath.Join(dossier.Root+"-backup", "n.md"),
		filepath.Join(dossier.Root, "..", "n.md"),
		"/etc/passwd",
	}
	for _, absolute := range outside {
		if relative, found := current.Relative(absolute); found {
			t.Errorf("Relative(%q) = %q, want outside the dossier", absolute, relative)
		}
	}
}

func TestOnceReturnsFirstResult(t *testing.T) {
	type created struct {
		Path string
		Run  int
	}

	t.Run("a repeated key returns the first result without running", func(t *testing.T) {
		current := sessiontest.New(t).Session
		runs := 0
		create := func() (created, error) {
			runs++
			return created{Path: "projects/New", Run: runs}, nil
		}
		first, err := session.Once(current, "key-1", create)
		if err != nil || first.Run != 1 {
			t.Fatalf("first call = %+v, %v", first, err)
		}
		for attempt := 0; attempt < 3; attempt++ {
			repeated, err := session.Once(current, "key-1", create)
			if err != nil || repeated != first {
				t.Errorf("repeat %d = %+v, %v; want the first result %+v", attempt, repeated, err, first)
			}
		}
		if runs != 1 {
			t.Errorf("the mutation ran %d times, want once", runs)
		}
		// Another key is another request.
		other, err := session.Once(current, "key-2", create)
		if err != nil || other.Run != 2 || runs != 2 {
			t.Errorf("another key = %+v, %v after %d runs", other, err, runs)
		}
	})

	t.Run("without a key every call runs", func(t *testing.T) {
		current := sessiontest.New(t).Session
		runs := 0
		for attempt := 1; attempt <= 3; attempt++ {
			result, err := session.Once(current, "", func() (int, error) {
				runs++
				return runs, nil
			})
			if err != nil || result != attempt {
				t.Errorf("call %d = %d, %v", attempt, result, err)
			}
		}
	})

	t.Run("a failure is not kept", func(t *testing.T) {
		current := sessiontest.New(t).Session
		runs := 0
		failure := failures.New(failures.KindNameTaken, "Another item has this name.")
		attempt := func() (created, error) {
			runs++
			if runs == 1 {
				return created{}, failure
			}
			return created{Path: "projects/New", Run: runs}, nil
		}
		if _, err := session.Once(current, "key-1", attempt); !errors.Is(err, failure) {
			t.Fatalf("first call = %v, want the failure of the mutation", err)
		}
		retried, err := session.Once(current, "key-1", attempt)
		if err != nil || retried.Run != 2 {
			t.Errorf("the retry = %+v, %v; want it to run again", retried, err)
		}
		again, err := session.Once(current, "key-1", attempt)
		if err != nil || again != retried || runs != 2 {
			t.Errorf("after the retry = %+v, %v with %d runs; want the kept result", again, err, runs)
		}
	})

	t.Run("a key used for something else is a conflict", func(t *testing.T) {
		current := sessiontest.New(t).Session
		if _, err := session.Once(current, "key-1", func() (created, error) { return created{Path: "a"}, nil }); err != nil {
			t.Fatal(err)
		}
		ran := false
		result, err := session.Once(current, "key-1", func() (string, error) {
			ran = true
			return "moved", nil
		})
		expectKind(t, err, failures.KindConflict, "the same key with another kind of result")
		if ran || result != "" {
			t.Errorf("the second mutation ran (%v) or returned %q", ran, result)
		}
	})

	t.Run("each dossier has its own keys", func(t *testing.T) {
		first, second := sessiontest.New(t).Session, sessiontest.New(t).Session
		run := func(value string) func() (string, error) {
			return func() (string, error) { return value, nil }
		}
		if result, _ := session.Once(first, "key-1", run("first")); result != "first" {
			t.Errorf("first dossier = %q", result)
		}
		if result, _ := session.Once(second, "key-1", run("second")); result != "second" {
			t.Errorf("the second dossier got the result of the first: %q", result)
		}
	})

	t.Run("old keys are forgotten, recent ones are kept", func(t *testing.T) {
		current := sessiontest.New(t).Session
		const requests = 300
		runs := 0
		run := func() (int, error) {
			runs++
			return runs, nil
		}
		for index := 0; index < requests; index++ {
			if _, err := session.Once(current, "key-"+strconv.Itoa(index), run); err != nil {
				t.Fatal(err)
			}
		}
		// The latest request is still answered from memory.
		if result, _ := session.Once(current, "key-"+strconv.Itoa(requests-1), run); result != requests || runs != requests {
			t.Errorf("the latest key ran again: result %d after %d runs", result, runs)
		}
		// So is one made 200 requests ago.
		if result, _ := session.Once(current, "key-"+strconv.Itoa(requests-200), run); result != requests-199 || runs != requests {
			t.Errorf("a recent key ran again: result %d after %d runs", result, runs)
		}
		// The very first one was dropped: memory is bounded.
		if result, _ := session.Once(current, "key-0", run); result != requests+1 {
			t.Errorf("the oldest key was kept forever: result %d", result)
		}
	})
}

func TestOnceRunsARepeatedRequestOnceEvenWhenConcurrent(t *testing.T) {
	current := sessiontest.New(t).Session
	const callers = 8
	var runs atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	mutation := func() (int, error) {
		if runs.Add(1) == 1 {
			close(started)
		}
		<-release
		return 42, nil
	}

	results := make([]int, callers)
	failed := make([]error, callers)
	var group sync.WaitGroup
	launch := func(index int) {
		group.Add(1)
		go func() {
			defer group.Done()
			results[index], failed[index] = session.Once(current, "double-click", mutation)
		}()
	}
	launch(0)
	<-started
	// The first request is running: the repeats arrive now.
	for index := 1; index < callers; index++ {
		launch(index)
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	group.Wait()

	if count := runs.Load(); count != 1 {
		t.Errorf("the mutation ran %d times for one idempotency key, want once", count)
	}
	for index := range results {
		if failed[index] != nil || results[index] != 42 {
			t.Errorf("caller %d got %d, %v; want the first result", index, results[index], failed[index])
		}
	}
}

func TestOnceLetsARepeatRunAfterAFailureInFlight(t *testing.T) {
	current := sessiontest.New(t).Session
	var runs atomic.Int32
	started := make(chan struct{})
	release := make(chan struct{})
	failure := errors.New("the disk was full")
	mutation := func() (string, error) {
		if runs.Add(1) == 1 {
			close(started)
			<-release
			return "", failure
		}
		return "created", nil
	}

	var firstError error
	var group sync.WaitGroup
	group.Add(1)
	go func() {
		defer group.Done()
		_, firstError = session.Once(current, "retry", mutation)
	}()
	<-started
	repeats := make([]string, 3)
	repeatErrors := make([]error, 3)
	for index := range repeats {
		group.Add(1)
		go func() {
			defer group.Done()
			repeats[index], repeatErrors[index] = session.Once(current, "retry", mutation)
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	group.Wait()

	if !errors.Is(firstError, failure) {
		t.Errorf("the first request got %v, want its own failure", firstError)
	}
	for index := range repeats {
		if repeatErrors[index] != nil || repeats[index] != "created" {
			t.Errorf("repeat %d got %q, %v; want the result of the retry", index, repeats[index], repeatErrors[index])
		}
	}
	// One failed run, then one retry whose result the other repeats share.
	if count := runs.Load(); count != 2 {
		t.Errorf("the mutation ran %d times, want 2", count)
	}
}

func TestOnceReleasesItsKeyWhenTheMutationPanics(t *testing.T) {
	current := sessiontest.New(t).Session
	func() {
		defer func() { _ = recover() }()
		_, _ = session.Once(current, "panic", func() (int, error) { panic("unexpected") })
	}()
	finished := make(chan int, 1)
	go func() {
		result, _ := session.Once(current, "panic", func() (int, error) { return 7, nil })
		finished <- result
	}()
	select {
	case result := <-finished:
		if result != 7 {
			t.Errorf("the retry got %d, want 7", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a request with the key of a panicked one waits forever")
	}
}

func TestHolderRejectsStaleWorkspace(t *testing.T) {
	t.Run("no dossier is open", func(t *testing.T) {
		holder := session.NewHolder()
		if holder.Peek() != nil {
			t.Error("a new holder has a dossier")
		}
		current, err := holder.Current()
		expectKind(t, err, failures.KindNoDossier, "Current")
		if current != nil {
			t.Error("Current gave a session without a dossier")
		}
		_, err = holder.For("test-workspace")
		expectKind(t, err, failures.KindNoDossier, "For")
		_, err = holder.Writable("test-workspace")
		expectKind(t, err, failures.KindNoDossier, "Writable")
	})

	t.Run("requests for the open dossier pass", func(t *testing.T) {
		dossier := sessiontest.New(t)
		for _, workspaceID := range []string{"test-workspace", ""} {
			current, err := dossier.Holder.For(workspaceID)
			if err != nil || current != dossier.Session {
				t.Errorf("For(%q) = %v, %v", workspaceID, current, err)
			}
			writable, err := dossier.Holder.Writable(workspaceID)
			if err != nil || writable != dossier.Session {
				t.Errorf("Writable(%q) = %v, %v", workspaceID, writable, err)
			}
		}
		if current, err := dossier.Holder.Current(); err != nil || current != dossier.Session || dossier.Holder.Peek() != dossier.Session {
			t.Errorf("Current = %v, %v", current, err)
		}
	})

	t.Run("a request for another dossier is stale", func(t *testing.T) {
		dossier := sessiontest.New(t)
		for _, workspaceID := range []string{"previous-workspace", "TEST-WORKSPACE", " test-workspace"} {
			current, err := dossier.Holder.For(workspaceID)
			expectKind(t, err, failures.KindStaleSession, "For("+strconv.Quote(workspaceID)+")")
			if current != nil {
				t.Errorf("For(%q) still gave the open dossier", workspaceID)
			}
			writable, err := dossier.Holder.Writable(workspaceID)
			expectKind(t, err, failures.KindStaleSession, "Writable("+strconv.Quote(workspaceID)+")")
			if writable != nil {
				t.Errorf("Writable(%q) still gave the open dossier", workspaceID)
			}
		}
	})

	t.Run("switching dossiers makes the previous one stale", func(t *testing.T) {
		first := sessiontest.New(t)
		holder := first.Holder
		firstSequence := first.Session.Sequence
		if firstSequence == 0 {
			t.Error("the first dossier has no sequence number")
		}

		second := sessiontest.New(t)
		next := &session.Session{WorkspaceID: "second-workspace", Root: second.Root, Mode: session.ModeReadWrite}
		previous := holder.Swap(next)
		if previous != first.Session {
			t.Error("Swap did not return the previous dossier to close")
		}
		if next.Sequence <= firstSequence {
			t.Errorf("the sequence went from %d to %d, want it to grow", firstSequence, next.Sequence)
		}
		_, err := holder.For("test-workspace")
		expectKind(t, err, failures.KindStaleSession, "a request made for the previous dossier")
		_, err = holder.Writable("test-workspace")
		expectKind(t, err, failures.KindStaleSession, "a mutation made for the previous dossier")
		if current, err := holder.For("second-workspace"); err != nil || current != next {
			t.Errorf("For the new dossier = %v, %v", current, err)
		}

		// Closing the dossier leaves none open.
		if closed := holder.Swap(nil); closed != next {
			t.Error("Swap(nil) did not return the dossier that was open")
		}
		if holder.Peek() != nil {
			t.Error("a dossier is still open after closing")
		}
		_, err = holder.For("second-workspace")
		expectKind(t, err, failures.KindNoDossier, "For after closing")
	})

	t.Run("a read-only dossier refuses mutations only", func(t *testing.T) {
		dossier := sessiontest.New(t, sessiontest.ReadOnly())
		if current, err := dossier.Holder.For("test-workspace"); err != nil || current != dossier.Session {
			t.Errorf("reading a read-only dossier = %v, %v", current, err)
		}
		writable, err := dossier.Holder.Writable("test-workspace")
		expectKind(t, err, failures.KindReadOnly, "Writable on a read-only dossier")
		if writable != nil {
			t.Error("Writable gave a read-only dossier")
		}
		if failures.MessageOf(err) != dossier.Session.ReadOnlyReason {
			t.Errorf("the message is %q, want the reason %q", failures.MessageOf(err), dossier.Session.ReadOnlyReason)
		}
		if dossier.Session.Writable() {
			t.Error("a read-only session reports itself writable")
		}

		// Without a recorded reason there is still a message to show.
		plain := &session.Session{Mode: session.ModeReadOnly}
		err = plain.RequireWritable()
		expectKind(t, err, failures.KindReadOnly, "RequireWritable")
		if failures.MessageOf(err) == "" {
			t.Error("a read-only failure has no message")
		}
		// A session without a mode is not writable.
		expectKind(t, (&session.Session{}).RequireWritable(), failures.KindReadOnly, "a session without a mode")
	})

	t.Run("an unreachable folder refuses mutations", func(t *testing.T) {
		dossier := sessiontest.New(t)
		if err := os.RemoveAll(dossier.Root); err != nil {
			t.Fatal(err)
		}
		writable, err := dossier.Holder.Writable("test-workspace")
		expectKind(t, err, failures.KindRootOffline, "Writable on an unmounted dossier")
		if writable != nil {
			t.Error("Writable gave an unreachable dossier")
		}
		// Reading the catalog is still allowed.
		if _, err := dossier.Holder.For("test-workspace"); err != nil {
			t.Errorf("For on an unmounted dossier: %v", err)
		}
	})

	t.Run("closing nothing is safe", func(t *testing.T) {
		var none *session.Session
		none.Close()
		(&session.Session{}).Close()
	})
}

func TestReloadReadsRulesAndPaths(t *testing.T) {
	t.Run("a new dossier has the defaults", func(t *testing.T) {
		dossier := sessiontest.New(t)
		current := dossier.Session
		expected := session.Paths{Projects: "projects", Inbox: "inbox"}
		if paths := current.Paths(); paths != expected {
			t.Errorf("Paths = %+v, want %+v", paths, expected)
		}
		if unknown := current.Paths().Unknown(); unknown != "inbox/unknown" {
			t.Errorf("Unknown = %q, want inbox/unknown", unknown)
		}
		rules := current.Rules()
		classes := map[string]visibility.Class{
			"projects/a/note.md":      visibility.ClassVisible,
			"projects/a/_index.md":    visibility.ClassVisible,
			"projects/a/_.md":         visibility.ClassInternal,
			"index.db":                visibility.ClassInternal,
			"projects/a/.env":         visibility.ClassProtected,
			"projects/a/.git/config":  visibility.ClassIgnored,
			"projects/a/node_modules": visibility.ClassIgnored,
			"inbox/unknown/scan.pdf":  visibility.ClassInbox,
		}
		for relativePath, class := range classes {
			if actual := rules.Classify(relativePath, false); actual != class {
				t.Errorf("Classify(%q) = %s, want %s", relativePath, actual, class)
			}
		}
		if rules.Listed("inbox/unknown/scan.pdf", false) {
			t.Error("the inbox is listed by default")
		}
		if !current.AutoFile() || !current.PDFMarkdown() {
			t.Errorf("AutoFile = %v and PDFMarkdown = %v, want both on by default", current.AutoFile(), current.PDFMarkdown())
		}
		if rules.Configuration().CaseSensitive != current.CaseSensitive {
			t.Error("the rules do not follow the case rules of the volume")
		}
	})

	t.Run("saved settings take effect on reload, not before", func(t *testing.T) {
		dossier := sessiontest.New(t)
		current := dossier.Session
		before := current.Rules()
		settings := map[string]any{
			session.SettingProjectsPath:   "Work/Projects/",
			session.SettingInboxPath:      "/Intake",
			session.SettingMeetingsPath:   `Work\Meetings`,
			session.SettingIgnorePatterns: []string{"drafts", "", "*.bak", "../outside", "archive/"},
			session.SettingShowInbox:      true,
			session.SettingAutoFile:       false,
			session.SettingPDFMarkdown:    false,
		}
		for key, value := range settings {
			if err := preferences.SetJSON(current.Settings, key, value); err != nil {
				t.Fatal(err)
			}
		}
		// The rules in force are a snapshot: nothing changes mid-request.
		if current.Rules() != before || current.Paths().Projects != "projects" {
			t.Error("saving a setting changed the rules or the paths before a reload")
		}
		if class := current.Rules().Classify("projects/a/drafts/x.md", false); class != visibility.ClassVisible {
			t.Errorf("a saved pattern applies before the reload: %s", class)
		}

		current.Reload()

		expected := session.Paths{Projects: "Work/Projects", Inbox: "Intake", Meetings: "Work/Meetings"}
		if paths := current.Paths(); paths != expected {
			t.Errorf("Paths = %+v, want %+v", paths, expected)
		}
		if unknown := current.Paths().Unknown(); unknown != "Intake/unknown" {
			t.Errorf("Unknown = %q, want Intake/unknown", unknown)
		}
		rules := current.Rules()
		if rules == before {
			t.Error("Reload kept the previous rules")
		}
		classes := map[string]visibility.Class{
			"Work/Projects/a/drafts/x.md": visibility.ClassIgnored,
			"Work/Projects/a/note.bak":    visibility.ClassIgnored,
			"Work/Projects/a/note.md":     visibility.ClassVisible,
			// The saved list replaces the defaults: dot folders show again.
			"Work/Projects/a/.obsidian/app.json": visibility.ClassVisible,
			// The built-in protections do not depend on the list.
			"Work/Projects/a/.env": visibility.ClassProtected,
			"Work/Projects/a/_.md": visibility.ClassInternal,
			"Intake/scan.pdf":      visibility.ClassInbox,
			// The previous inbox is an ordinary folder now.
			"inbox/unknown/scan.pdf": visibility.ClassVisible,
		}
		for relativePath, class := range classes {
			if actual := rules.Classify(relativePath, false); actual != class {
				t.Errorf("Classify(%q) = %s, want %s", relativePath, actual, class)
			}
		}
		if class := rules.Classify("Work/archive", true); class != visibility.ClassIgnored {
			t.Errorf("the pattern after an invalid one is not applied: %s", class)
		}
		if !rules.Listed("Intake/scan.pdf", false) {
			t.Error("the inbox is not listed although it is shown")
		}
		if current.AutoFile() || current.PDFMarkdown() {
			t.Errorf("AutoFile = %v and PDFMarkdown = %v, want both off", current.AutoFile(), current.PDFMarkdown())
		}
	})

	t.Run("an empty saved list is not the defaults", func(t *testing.T) {
		dossier := sessiontest.New(t, sessiontest.WithSetting(session.SettingIgnorePatterns, []string{}))
		rules := dossier.Session.Rules()
		if class := rules.Classify("projects/a/.git/config", false); class != visibility.ClassVisible {
			t.Errorf("a dossier that saved no pattern still ignores dot folders: %s", class)
		}
		if class := rules.Classify("projects/a/.env", false); class != visibility.ClassProtected {
			t.Errorf("credentials lost their protection: %s", class)
		}
		if patterns := session.LoadPatterns(dossier.Session.Settings); len(patterns) != 0 {
			t.Errorf("LoadPatterns = %q, want none", patterns)
		}
	})

	t.Run("a dossier that never saved patterns gets the defaults", func(t *testing.T) {
		if patterns := session.LoadPatterns(preferences.Memory{}); !reflect.DeepEqual(patterns, visibility.DefaultPatterns()) {
			t.Errorf("LoadPatterns = %q, want the defaults", patterns)
		}
	})

	t.Run("the chosen database name is internal", func(t *testing.T) {
		dossier := sessiontest.New(t)
		current := dossier.Session
		if class := current.Rules().Classify("projects/catalog.db", false); class != visibility.ClassVisible {
			t.Fatalf("catalog.db is %s before it is the chosen name", class)
		}
		current.DatabaseName = "catalog.db"
		current.Reload()
		for _, relativePath := range []string{"catalog.db", "projects/catalog.db-wal", "index.db"} {
			if class := current.Rules().Classify(relativePath, false); class != visibility.ClassInternal {
				t.Errorf("Classify(%q) = %s, want %s", relativePath, class, visibility.ClassInternal)
			}
		}
	})

	t.Run("no inbox and no meetings folder", func(t *testing.T) {
		dossier := sessiontest.New(t, sessiontest.WithSetting(session.SettingInboxPath, ""))
		paths := dossier.Session.Paths()
		if paths.Inbox != "" || paths.Meetings != "" || paths.Unknown() != "" {
			t.Errorf("Paths = %+v with Unknown %q, want no inbox", paths, paths.Unknown())
		}
		if dossier.Session.Rules().InInbox("inbox/scan.pdf") {
			t.Error("a dossier without an inbox has something in it")
		}
	})

	t.Run("a mapped folder never points outside the dossier", func(t *testing.T) {
		store := preferences.Memory{}
		for key, value := range map[string]string{
			session.SettingProjectsPath: "../outside",
			session.SettingInboxPath:    "inbox/../../outside",
			session.SettingMeetingsPath: "..",
		} {
			if err := preferences.SetString(store, key, value); err != nil {
				t.Fatal(err)
			}
		}
		if paths := session.LoadPaths(store); paths != (session.Paths{}) {
			t.Errorf("LoadPaths = %+v, want every escaping path dropped", paths)
		}
		// A value of the wrong type is not a path either.
		if err := store.Set(session.SettingProjectsPath, `{"path": "projects"}`); err != nil {
			t.Fatal(err)
		}
		if paths := session.LoadPaths(store); paths.Projects != "" {
			t.Errorf("a setting of the wrong type gave the path %q", paths.Projects)
		}
	})

	t.Run("path keys follow the volume", func(t *testing.T) {
		insensitive := &session.Session{CaseSensitive: false}
		sensitive := &session.Session{CaseSensitive: true}
		if key := insensitive.Key("Projects/Annual Planning/"); key != "projects/annual planning" {
			t.Errorf("Key on an insensitive volume = %q", key)
		}
		if key := sensitive.Key("Projects/Annual Planning/"); key != "Projects/Annual Planning" {
			t.Errorf("Key on a sensitive volume = %q", key)
		}
	})
}
