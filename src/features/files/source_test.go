package files

import (
	"os"
	"path/filepath"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/failures"
)

func TestSourceIsEditedInPlaceWithoutOverwritingOtherChanges(t *testing.T) {
	built := open(t)
	dossier, service := built.dossier, built.service
	dossier.Write("projects/Alpha/Plan.md", "# Plan\n\nFirst draft.\n")

	source, err := service.ReadSource("projects/Alpha/Plan.md")
	if err != nil || source.Text != "# Plan\n\nFirst draft.\n" || source.Digest == "" {
		t.Fatalf("reading the source gave %+v (%v)", source, err)
	}

	dossier.Events.Reset()
	saved, err := service.SaveSource(built.change(), source.Path, "# Plan\n\nSecond draft.\n", source.Digest)
	if err != nil || saved.Path != source.Path || saved.Digest == source.Digest {
		t.Fatalf("saving gave %+v (%v)", saved, err)
	}
	if dossier.Read(source.Path) != "# Plan\n\nSecond draft.\n" {
		t.Fatalf("the file holds %q", dossier.Read(source.Path))
	}
	requireStrings(t, "the indexed paths", built.index.last(), source.Path)
	if len(dossier.Events.Named(domain.EventTreeChanged)) != 1 {
		t.Fatalf("the folder must be refreshed once")
	}

	t.Run("a stale digest writes nothing", func(t *testing.T) {
		_, err := service.SaveSource(built.change(), source.Path, "# Plan\n\nLost.\n", source.Digest)
		requireKind(t, err, failures.KindSourceChanged)
		if dossier.Read(source.Path) != "# Plan\n\nSecond draft.\n" {
			t.Fatalf("a stale save changed the file to %q", dossier.Read(source.Path))
		}
	})

	t.Run("a change made elsewhere is kept", func(t *testing.T) {
		reread, err := service.ReadSource(source.Path)
		if err != nil {
			t.Fatalf("reading again: %v", err)
		}
		dossier.Write(source.Path, "# Plan\n\nEdited in Obsidian.\n")
		_, err = service.SaveSource(built.change(), source.Path, "# Plan\n\nMine.\n", reread.Digest)
		requireKind(t, err, failures.KindSourceChanged)
		if dossier.Read(source.Path) != "# Plan\n\nEdited in Obsidian.\n" {
			t.Fatalf("the other edit was overwritten with %q", dossier.Read(source.Path))
		}
	})

	t.Run("windows line endings are kept", func(t *testing.T) {
		dossier.Write("notes.txt", "one\r\ntwo\r\n")
		read, err := service.ReadSource("notes.txt")
		if err != nil {
			t.Fatalf("reading: %v", err)
		}
		if _, err := service.SaveSource(built.change(), "notes.txt", "one\ntwo\nthree\n", read.Digest); err != nil {
			t.Fatalf("saving: %v", err)
		}
		if got := dossier.Read("notes.txt"); got != "one\r\ntwo\r\nthree\r\n" {
			t.Fatalf("the file holds %q", got)
		}
	})

	t.Run("only listed text files are edited", func(t *testing.T) {
		dossier.Write("scan.pdf", "%PDF-1.4")
		dossier.Write("projects/Alpha/_.md", "---\nproject_id: x\n---\n")
		dossier.Write("binary.md", string([]byte{0xff, 0xfe, 0x00}))
		for _, path := range []string{"scan.pdf", "projects/Alpha/_.md", "binary.md", "../outside.md", "missing.md", "projects"} {
			if _, err := service.ReadSource(path); err == nil {
				t.Errorf("%q was opened for editing", path)
			}
		}
	})

	t.Run("a link is never followed", func(t *testing.T) {
		target := dossier.Write("real.md", "# Real\n")
		link := filepath.Join(filepath.Dir(target), "link.md")
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symlinks are not available: %v", err)
		}
		if _, err := service.ReadSource("link.md"); err == nil {
			t.Errorf("a symbolic link was opened for editing")
		}
	})
}
