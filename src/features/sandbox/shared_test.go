package sandbox

import (
	"encoding/json"
	"testing"
	"time"

	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

func mergeNames(t *testing.T, from *Service, fromDossier *sessiontest.Dossier, into *Service, intoDossier *sessiontest.Dossier) {
	t.Helper()
	records, err := from.ExportShared(fromDossier.Session)
	if err != nil {
		t.Fatal(err)
	}
	content, err := json.Marshal(records)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := into.MergeShared(intoDossier.Session, content); err != nil {
		t.Fatal(err)
	}
}

func TestAFolderAllowedOnOneMacStaysOnTheOther(t *testing.T) {
	root := t.TempDir()
	firstDossier, secondDossier := sessiontest.New(t, sessiontest.AtRoot(root)), sessiontest.New(t, sessiontest.AtRoot(root))
	first, second := NewService(firstDossier.Holder), NewService(secondDossier.Holder)
	now := time.Now()
	settled := false
	second.now = func() time.Time { return now }
	second.SetShared(func(*session.Session) (bool, bool) { return true, settled })
	first.Tidy(firstDossier.Session)
	second.Tidy(secondDossier.Session)

	firstDossier.Write("research/a.md", "made on the first Mac")
	first.Allow(firstDossier.Session, []string{"research"})
	firstDossier.Write("stray.md", "allowed nowhere")

	// Nothing moves at first, nor before the other Mac was heard.
	second.Tidy(secondDossier.Session)
	now = now.Add(2 * sharedDelay)
	second.Tidy(secondDossier.Session)
	if !secondDossier.Exists("research/a.md") || !secondDossier.Exists("stray.md") {
		t.Fatal("an item moved before the other Mac was heard")
	}
	mergeNames(t, first, firstDossier, second, secondDossier)
	settled = true
	second.Tidy(secondDossier.Session)
	if !secondDossier.Exists("research/a.md") || secondDossier.Exists("stray.md") || !secondDossier.Exists("sandbox/stray.md") {
		t.Fatal("the wrong items moved")
	}

	// Removing a name counts on both, whichever merges first.
	if err := second.SetAllowed("", []string{"projects"}); err != nil {
		t.Fatal(err)
	}
	mergeNames(t, first, firstDossier, second, secondDossier)
	mergeNames(t, second, secondDossier, first, firstDossier)
	for _, service := range []*Service{first, second} {
		names, err := service.Allowed()
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range names {
			if name == "research" {
				t.Fatalf("a removed name is still allowed: %v", names)
			}
		}
	}
}

func TestSharedNamesNeverStartTheList(t *testing.T) {
	dossier := sessiontest.New(t)
	service := NewService(dossier.Holder)
	waiting, err := service.MergeShared(dossier.Session, json.RawMessage(`[{"name":"projects","allowed":true,"at":""}]`))
	if err != nil || waiting != 1 || dossier.Count(`SELECT COUNT(*) FROM settings WHERE key = 'sandbox.allowed'`) != 0 {
		t.Fatalf("waiting %d, %v", waiting, err)
	}
}
