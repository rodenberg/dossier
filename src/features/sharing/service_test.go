package sharing

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
)

// fakePart shares a set of words; words it cannot take yet are waiting.
type fakePart struct {
	words   map[string]bool
	refused string
	merges  int
}

func (part *fakePart) ExportShared(*session.Session) (any, error) {
	return slices.Sorted(maps.Keys(part.words)), nil
}

func (part *fakePart) MergeShared(_ *session.Session, records json.RawMessage) (int, error) {
	part.merges++
	var words []string
	if err := json.Unmarshal(records, &words); err != nil {
		return 0, err
	}
	waiting := 0
	for _, word := range words {
		if word == part.refused {
			waiting++
			continue
		}
		part.words[word] = true
	}
	return waiting, nil
}

type mac struct {
	*Service
	dossier *sessiontest.Dossier
	part    *fakePart
}

// newMac opens the folder as another Mac does, without its background work.
func newMac(t *testing.T, device string, root string, words ...string) *mac {
	t.Helper()
	dossier := sessiontest.New(t, sessiontest.AtRoot(root))
	if _, err := dossier.Session.Catalog.Exec(`INSERT INTO workspace (id, schema_version, created_at, writer_id) VALUES (?, 1, '', ?)`,
		"workspace-"+device, device); err != nil {
		t.Fatal(err)
	}
	part := &fakePart{words: map[string]bool{}}
	for _, word := range words {
		part.words[word] = true
	}
	service := NewService(dossier.Holder, map[string]Part{"words": part})
	service.open = dossier.Session
	return &mac{Service: service, dossier: dossier, part: part}
}

func (mac *mac) sync() { mac.Sync(mac.dossier.Session) }

func (mac *mac) expect(t *testing.T, words string) {
	t.Helper()
	if found := strings.Join(slices.Sorted(maps.Keys(mac.part.words)), " "); found != words {
		t.Fatalf("holds %q, want %q", found, words)
	}
}

func TestMacsExchangeTheirRecordsThenRest(t *testing.T) {
	root := t.TempDir()
	first, second := newMac(t, "first", root, "a", "b"), newMac(t, "second", root, "c")
	first.sync()
	second.sync()
	first.sync()
	first.expect(t, "a b c")
	second.expect(t, "a b c")

	first.sync()
	second.sync()
	written, merges := first.dossier.Read(Folder+"/first.json"), first.part.merges+second.part.merges
	information, err := os.Stat(first.dossier.Path(Folder + "/first.json"))
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		first.sync()
		second.sync()
	}
	after, err := os.Stat(first.dossier.Path(Folder + "/first.json"))
	if err != nil || !after.ModTime().Equal(information.ModTime()) || first.dossier.Read(Folder+"/first.json") != written {
		t.Fatal("a file with nothing new was written again")
	}
	if first.part.merges+second.part.merges != merges {
		t.Fatal("files that did not change were merged again")
	}
}

func TestWaitingRecordsAreMergedAgain(t *testing.T) {
	root := t.TempDir()
	first, second := newMac(t, "first", root, "a", "later"), newMac(t, "second", root)
	first.sync()
	second.part.refused = "later"
	second.sync()
	second.expect(t, "a")
	second.part.refused = ""
	second.sync()
	second.expect(t, "a later")
}

func TestOwnRecordsAreReadBeforeTheyAreReplaced(t *testing.T) {
	root := t.TempDir()
	newMac(t, "first", root, "a", "b").sync()

	// The same Mac with a rebuilt catalog, while its file is online-only.
	rebuilt := newMac(t, "first", root)
	rebuilt.dataless = func(fs.FileInfo) bool { return true }
	rebuilt.sync()
	if content := rebuilt.dossier.Read(Folder + "/first.json"); !strings.Contains(content, `"b"`) {
		t.Fatalf("the unread file was replaced: %s", content)
	}
	rebuilt.dataless = func(fs.FileInfo) bool { return false }
	rebuilt.sync()
	rebuilt.expect(t, "a b")
}

func TestUnusableFilesAreLeftAlone(t *testing.T) {
	mac := newMac(t, "first", t.TempDir(), "a")
	mac.dossier.Write(Folder+"/broken.json", "{")
	mac.dossier.Write(Folder+"/newer.json", `{"version":2,"parts":{"words":["z"]}}`)
	mac.sync()
	mac.expect(t, "a")
	if !mac.dossier.Exists(Folder + "/first.json") {
		t.Fatal("this Mac must still write its file")
	}
}

func TestStopWritesTheLastChange(t *testing.T) {
	mac := newMac(t, "first", t.TempDir(), "a")
	mac.sync()
	mac.part.words["last"] = true
	mac.Stop(mac.dossier.Session)
	if !strings.Contains(mac.dossier.Read(Folder+"/first.json"), `"last"`) {
		t.Fatal("the last change was not written")
	}
	mac.part.words["after"] = true
	mac.sync()
	if strings.Contains(mac.dossier.Read(Folder+"/first.json"), `"after"`) {
		t.Fatal("a closed dossier was written to")
	}
}
