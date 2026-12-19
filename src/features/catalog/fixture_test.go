package catalog

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"os"
	"sort"
	"strings"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/failures"
	"dossier/src/shared/frontmatter"
	"dossier/src/shared/journal"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/sessiontest"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

// homepageOf is the first page the app writes for a project name.
func homepageOf(name string) string {
	return "# " + name + "\n"
}

// openCatalog builds a temporary dossier and the catalog service over it.
// Every test dossier has the same workspace identifier, so the duplicates
// one test found are forgotten before the next one starts.
func openCatalog(t *testing.T, configure ...sessiontest.Option) (*sessiontest.Dossier, *Service) {
	t.Helper()
	dossier := sessiontest.New(t, configure...)
	forgetDuplicates(dossier.Session.WorkspaceID)
	t.Cleanup(func() { forgetDuplicates(dossier.Session.WorkspaceID) })
	return dossier, NewService(dossier.Holder, dossier.Events, nil)
}

func forgetDuplicates(workspaceID string) {
	duplicatesMutex.Lock()
	defer duplicatesMutex.Unlock()
	delete(duplicatesFound, workspaceID)
}

// change is the mutation of a request made for the open dossier.
func change(dossier *sessiontest.Dossier) domain.Mutation {
	return domain.Mutation{WorkspaceID: dossier.Session.WorkspaceID}
}

// requireKind fails the test unless err is a failure of the wanted kind.
func requireKind(t *testing.T, err error, wanted failures.Kind) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected a %s failure, got no error", wanted)
	}
	if !failures.Is(err, wanted) {
		t.Fatalf("expected a %s failure, got %v", wanted, err)
	}
}

func mustSaveCompany(t *testing.T, dossier *sessiontest.Dossier, service *Service, input CompanyInput) domain.Company {
	t.Helper()
	company, err := service.SaveCompany(change(dossier), input)
	if err != nil {
		t.Fatalf("saving company %q: %v", input.Name, err)
	}
	return company
}

func mustCreateProject(t *testing.T, dossier *sessiontest.Dossier, service *Service, input ProjectInput) ProjectCreated {
	t.Helper()
	created, err := service.CreateProject(change(dossier), input)
	if err != nil {
		t.Fatalf("creating project %q: %v", input.Name, err)
	}
	return created
}

func mustProject(t *testing.T, service *Service, projectID string) domain.Project {
	t.Helper()
	project, err := service.Project(projectID)
	if err != nil {
		t.Fatalf("loading project %s: %v", projectID, err)
	}
	return project
}

func mustSaveProperties(t *testing.T, dossier *sessiontest.Dossier, service *Service, projectID string, input ProjectInput) PropagationSummary {
	t.Helper()
	summary, err := service.SaveProperties(change(dossier), projectID, input)
	if err != nil {
		t.Fatalf("saving the properties of %s: %v", projectID, err)
	}
	return summary
}

// formOf returns the properties form that holds what a project has now, the
// way the window loads it before an edit.
func formOf(project domain.Project) ProjectInput {
	input := ProjectInput{
		Name: project.DisplayName, Personal: project.Personal, Color: project.ExplicitColor, IconID: project.IconID,
		Status: project.Status, Priority: project.Priority, Ticket: project.Ticket, Repo: project.Repo,
		Aliases: project.Aliases, Custom: project.Custom,
	}
	if project.Company != nil {
		input.CompanyID = project.Company.ID
	}
	for _, tag := range project.Tags {
		input.Tags = append(input.Tags, tag.Label)
	}
	return input
}

// sidecarOf is the path of the "_.md" of a folder.
func sidecarOf(folder string) string {
	return pathkeys.Join(folder, visibility.SidecarName)
}

// propertiesAt parses the sidecar of a folder, which must be valid.
func propertiesAt(t *testing.T, dossier *sessiontest.Dossier, folder string) sidecar.Properties {
	t.Helper()
	properties, _, err := sidecar.Parse([]byte(dossier.Read(sidecarOf(folder))))
	if err != nil {
		t.Fatalf("the sidecar of %s is not valid: %v", folder, err)
	}
	return properties
}

// documentAt parses the frontmatter of the sidecar of a folder.
func documentAt(t *testing.T, dossier *sessiontest.Dossier, folder string) *frontmatter.Document {
	t.Helper()
	document, err := frontmatter.Parse([]byte(dossier.Read(sidecarOf(folder))))
	if err != nil {
		t.Fatalf("the sidecar of %s is not valid YAML: %v", folder, err)
	}
	return document
}

// requireSameSidecar fails unless two folders hold byte-identical sidecars.
func requireSameSidecar(t *testing.T, dossier *sessiontest.Dossier, folder string, parent string) {
	t.Helper()
	if !dossier.Exists(sidecarOf(folder)) {
		t.Fatalf("%s has no sidecar", folder)
	}
	if dossier.Read(sidecarOf(folder)) != dossier.Read(sidecarOf(parent)) {
		t.Fatalf("the sidecar of %s is not a byte copy of the one of %s:\n%s", folder, parent, dossier.Read(sidecarOf(folder)))
	}
}

// requireConverged fails unless every folder carries the managed fields of
// the project root.
func requireConverged(t *testing.T, dossier *sessiontest.Dossier, root string, folders ...string) {
	t.Helper()
	wanted := propertiesAt(t, dossier, root)
	for _, folder := range folders {
		if differences := sidecar.Delta(propertiesAt(t, dossier, folder), wanted); len(differences) > 0 {
			t.Fatalf("%s differs from the project in %v", folder, differences)
		}
	}
}

// sidecarContents reads the sidecars of folders, by folder.
func sidecarContents(t *testing.T, dossier *sessiontest.Dossier, folders ...string) map[string]string {
	t.Helper()
	contents := make(map[string]string, len(folders))
	for _, folder := range folders {
		contents[folder] = dossier.Read(sidecarOf(folder))
	}
	return contents
}

func requireUnchanged(t *testing.T, dossier *sessiontest.Dossier, before map[string]string) {
	t.Helper()
	for folder, content := range before {
		if dossier.Read(sidecarOf(folder)) != content {
			t.Fatalf("the sidecar of %s was written again:\n%s", folder, dossier.Read(sidecarOf(folder)))
		}
	}
}

// withLocalContent adds a key, a comment and a body the app does not manage
// to the sidecar of a folder, as someone editing the file would.
func withLocalContent(t *testing.T, dossier *sessiontest.Dossier, folder string, yamlLines string, body string) string {
	t.Helper()
	content := dossier.Read(sidecarOf(folder))
	closing := strings.LastIndex(content, "\n---\n")
	if closing < 0 {
		t.Fatalf("the sidecar of %s has no closing delimiter:\n%s", folder, content)
	}
	edited := content[:closing+1] + yamlLines + "---\n" + body
	dossier.Write(sidecarOf(folder), edited)
	return edited
}

// entryNames lists the names inside a dossier folder, sorted.
func entryNames(t *testing.T, dossier *sessiontest.Dossier, folder string) []string {
	t.Helper()
	entries, err := os.ReadDir(dossier.Path(folder))
	if err != nil {
		t.Fatalf("listing %s: %v", folder, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func tagKeysOf(project domain.Project) []string {
	keys := []string{}
	for _, tag := range project.Tags {
		keys = append(keys, tag.Key)
	}
	return keys
}

func tagLabelsOf(project domain.Project) []string {
	labels := []string{}
	for _, tag := range project.Tags {
		labels = append(labels, tag.Label)
	}
	return labels
}

func sameStrings(first []string, second []string) bool {
	if len(first) != len(second) {
		return false
	}
	for index := range first {
		if first[index] != second[index] {
			return false
		}
	}
	return true
}

func requireStrings(t *testing.T, what string, got []string, wanted ...string) {
	t.Helper()
	if !sameStrings(got, wanted) {
		t.Fatalf("%s: got %q, wanted %q", what, got, wanted)
	}
}

// folderState reads the recorded sidecar state of a folder and the project
// it is recorded under; both are empty when the folder has no context.
func folderState(t *testing.T, dossier *sessiontest.Dossier, folder string) (string, string) {
	t.Helper()
	rows, err := dossier.Session.Catalog.Query(`SELECT fc.state, fc.project_id FROM folder_context fc
		JOIN folders fo ON fo.id = fc.folder_id WHERE fo.path_key = ?`, dossier.Session.Key(folder))
	if err != nil {
		t.Fatalf("reading the context of %s: %v", folder, err)
	}
	defer rows.Close()
	var state, projectID string
	if rows.Next() {
		if err := rows.Scan(&state, &projectID); err != nil {
			t.Fatalf("reading the context of %s: %v", folder, err)
		}
	}
	return state, projectID
}

func operationsOf(dossier *sessiontest.Dossier) *journal.Journal {
	return journal.New(dossier.Session.Local, dossier.Session.Files.PreimagesDirectory())
}

func operationState(t *testing.T, dossier *sessiontest.Dossier, operationID string) string {
	t.Helper()
	operation, err := operationsOf(dossier).Get(operationID)
	if err != nil {
		t.Fatalf("reading operation %s: %v", operationID, err)
	}
	return operation.State
}

// moveOnDisk renames a folder and moves its catalog rows, which is what the
// files feature does before it asks for the membership change.
func moveOnDisk(t *testing.T, dossier *sessiontest.Dossier, from string, to string) {
	t.Helper()
	if err := os.Rename(dossier.Path(from), dossier.Path(to)); err != nil {
		t.Fatalf("moving %s to %s: %v", from, to, err)
	}
	if err := catalogrows.MoveFolder(dossier.Session.Catalog, from, to, dossier.Session.CaseSensitive); err != nil {
		t.Fatalf("moving the rows of %s: %v", from, err)
	}
}

// copyTree copies a folder of the dossier the way the Finder duplicates it.
func copyTree(t *testing.T, dossier *sessiontest.Dossier, from string, to string) {
	t.Helper()
	if err := os.CopyFS(dossier.Path(to), os.DirFS(dossier.Path(from))); err != nil {
		t.Fatalf("copying %s to %s: %v", from, to, err)
	}
}

// Pictures for the icon tests.

var (
	red   = color.RGBA{R: 0xD0, G: 0x20, B: 0x20, A: 0xFF}
	green = color.RGBA{R: 0x00, G: 0xFF, B: 0x00, A: 0xFF}
	blue  = color.RGBA{R: 0x20, G: 0x20, B: 0xD0, A: 0xFF}
)

// stripes paints vertical bands of the given widths, left to right.
func stripes(height int, widths []int, colors []color.RGBA) *image.RGBA {
	total := 0
	for _, width := range widths {
		total += width
	}
	picture := image.NewRGBA(image.Rect(0, 0, total, height))
	left := 0
	for band, width := range widths {
		for column := left; column < left+width; column++ {
			for row := 0; row < height; row++ {
				picture.SetRGBA(column, row, colors[band])
			}
		}
		left += width
	}
	return picture
}

func solid(width int, height int, fill color.RGBA) *image.RGBA {
	return stripes(height, []int{width}, []color.RGBA{fill})
}

func pngOf(t *testing.T, picture image.Image) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, picture); err != nil {
		t.Fatalf("encoding a PNG: %v", err)
	}
	return buffer.Bytes()
}

func encoded(raw []byte) string {
	return base64.StdEncoding.EncodeToString(raw)
}

const (
	pngSignature = "\x89PNG\r\n\x1a\n"
	// pngHeaderEnd is where the first chunk after IHDR starts: the
	// signature, then a chunk of 13 bytes with its length, type and checksum.
	pngHeaderEnd = len(pngSignature) + 4 + 4 + 13 + 4
)

func pngChunk(kind string, data []byte) []byte {
	var chunk bytes.Buffer
	_ = binary.Write(&chunk, binary.BigEndian, uint32(len(data)))
	chunk.WriteString(kind)
	chunk.Write(data)
	checksum := crc32.NewIEEE()
	checksum.Write([]byte(kind))
	checksum.Write(data)
	_ = binary.Write(&chunk, binary.BigEndian, checksum.Sum32())
	return chunk.Bytes()
}

// pngWithText inserts a text chunk, the metadata an icon must lose.
func pngWithText(raw []byte, keyword string, text string) []byte {
	chunk := pngChunk("tEXt", []byte(keyword+"\x00"+text))
	withText := append([]byte{}, raw[:pngHeaderEnd]...)
	withText = append(withText, chunk...)
	return append(withText, raw[pngHeaderEnd:]...)
}

// pngHeaderOnly is a PNG that claims dimensions and holds no pixels: it can
// only be refused before decoding.
func pngHeaderOnly(width uint32, height uint32) []byte {
	const bitDepth, trueColor = 8, 2
	header := make([]byte, 13)
	binary.BigEndian.PutUint32(header[0:], width)
	binary.BigEndian.PutUint32(header[4:], height)
	header[8], header[9] = bitDepth, trueColor
	return append([]byte(pngSignature), pngChunk("IHDR", header)...)
}
