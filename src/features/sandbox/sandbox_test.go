package sandbox

import (
	"os"
	"testing"
	"time"

	"dossier/src/shared/sessiontest"
)

func TestOnlyNewStraysMoveAndOldSandboxItemsAreTrashed(t *testing.T) {
	dossier := sessiontest.New(t)
	dossier.Write("reference/old.md", "kept")
	service := NewService(dossier.Holder)
	now := time.Now()
	service.now = func() time.Time { return now }
	var trashed []string
	service.trash = func(path string) error {
		trashed = append(trashed, path)
		return os.RemoveAll(path)
	}

	service.Tidy(dossier.Session)
	if !dossier.Exists("reference/old.md") || !dossier.Exists("sandbox") {
		t.Fatal("the first run moved what was there")
	}

	old := dossier.Write("report.md", "stray")
	before := now.Add(-400 * 24 * time.Hour)
	if err := os.Chtimes(old, before, before); err != nil {
		t.Fatal(err)
	}
	dossier.Write("research/a.txt", "stray")
	dossier.Write("agents.md", "kept")
	dossier.Write(".env", "kept")
	dossier.Write("my-service-account.json", "kept")
	service.Tidy(dossier.Session)
	for _, path := range []string{"sandbox/report.md", "sandbox/research/a.txt", "reference/old.md", "agents.md", ".env",
		"my-service-account.json"} {
		if !dossier.Exists(path) {
			t.Error("not where it belongs:", path)
		}
	}
	if len(trashed) != 0 {
		t.Fatal("a file was trashed as soon as it arrived", trashed)
	}

	// A newer file keeps its folder while the older one goes.
	now = now.Add(60 * 24 * time.Hour)
	dossier.Write("sandbox/research/b.txt", "newer")
	service.Tidy(dossier.Session)
	now = now.Add(31 * 24 * time.Hour)
	service.Tidy(dossier.Session)
	if dossier.Exists("sandbox/report.md") || dossier.Exists("sandbox/research/a.txt") || !dossier.Exists("sandbox/research/b.txt") {
		t.Fatal("the wrong items expired", trashed)
	}
	now = now.Add(90 * 24 * time.Hour)
	service.Tidy(dossier.Session)
	if dossier.Exists("sandbox/research") || !dossier.Exists("sandbox") {
		t.Fatal("the expired folder stayed, or the sandbox went", trashed)
	}
	if dossier.Count(`SELECT COUNT(*) FROM settings WHERE key = 'sandbox.allowed'`) != 1 {
		t.Fatal("no list was kept")
	}
}

func TestTheSandboxIsNotIndexed(t *testing.T) {
	dossier := sessiontest.New(t)
	rules := dossier.Session.Rules()
	for path, indexed := range map[string]bool{"sandbox": false, "sandbox/a.md": false, "Sandbox/a.md": false, "notes/sandbox/a.md": true, "AGENTS.md": false, "notes/agents.md": true} {
		if rules.Indexed(path, false) != indexed || !rules.Eligible(path, false) {
			t.Error(path)
		}
	}
}
