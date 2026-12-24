package intake

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/journal"
	"dossier/src/shared/markdown"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

const (
	maximumSuggestions  = 3
	maximumPreviewBytes = 256 * 1024
	meetingsFolderName  = "meetings"
)

// ReviewItem is one file waiting for a destination.
type ReviewItem struct {
	ID string `json:"id"`
	// Name is the original name of the file.
	Name string         `json:"name"`
	Path string         `json:"path"`
	Type filetypes.Type `json:"type"`
	// Reason says in plain language why the file needs a decision.
	Reason     string    `json:"reason"`
	ReasonCode string    `json:"reasonCode"`
	FirstSeen  time.Time `json:"firstSeen"`
	// Manual tells the file came back through Undo: it is never filed
	// automatically again.
	Manual bool `json:"manual"`
}

// Clue is one piece of routing metadata found in a file.
type Clue struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// Suggestion is a destination proposed for a review item.
type Suggestion struct {
	FolderPath string `json:"folderPath"`
	// ProjectName and Subfolder show as "Data Warehouse / Meetings".
	ProjectName string `json:"projectName"`
	Subfolder   string `json:"subfolder"`
	Color       string `json:"color"`
	Initial     string `json:"initial"`
	IconAddress string `json:"iconAddress"`
	Entity      string `json:"entity"`
	Personal    bool   `json:"personal"`
}

// ReviewDetail is what the review workspace shows for a selected item.
type ReviewDetail struct {
	Item ReviewItem `json:"item"`
	// PreviewKind is markdown, text, media or none.
	PreviewKind string `json:"previewKind"`
	HTML        string `json:"html"`
	Text        string `json:"text"`
	// Address serves a PDF, image, audio or video preview.
	Address     string       `json:"address"`
	Clues       []Clue       `json:"clues"`
	Suggestions []Suggestion `json:"suggestions"`
	Size        int64        `json:"size"`
}

// FilingPreview shows exactly where a file would land.
type FilingPreview struct {
	FinalPath string `json:"finalPath"`
	Valid     bool   `json:"valid"`
	// Collision tells a file with that name is already there.
	Collision bool   `json:"collision"`
	Message   string `json:"message"`
}

// FilingRequest asks to file one review item into a folder.
type FilingRequest struct {
	ItemID     string `json:"itemId"`
	FolderPath string `json:"folderPath"`
	// Collision is "keepBoth" to file under a numbered name when the name
	// is taken, or empty to stop on a collision.
	Collision string `json:"collision"`
	// ExpectedPath pins the exact numbered destination of a reviewed move.
	ExpectedPath string `json:"expectedPath"`
}

// FilingOutcome is the result of filing one item.
type FilingOutcome struct {
	ItemID      string `json:"itemId"`
	Moved       bool   `json:"moved"`
	FinalPath   string `json:"finalPath"`
	OperationID string `json:"operationId"`
	Message     string `json:"message"`
	Code        string `json:"code"`
}

// MediaAddress builds the address a preview loads a file from.
type MediaAddress func(current *session.Session, relativePath string) string

// SetMediaAddress wires the address builder of the file route.
//
//wails:ignore
func (service *Service) SetMediaAddress(build MediaAddress) {
	mediaAddress = build
}

var mediaAddress MediaAddress

// ReviewCount returns the number of files waiting for a destination.
func (service *Service) ReviewCount() int {
	current := service.holder.Peek()
	if current == nil {
		return 0
	}
	return reviewCount(current)
}

// ListReview lists the files waiting for a destination, oldest arrival
// first.
func (service *Service) ListReview() ([]ReviewItem, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	rows, err := current.Catalog.Query(`SELECT id, relative_path, original_name, first_seen, state, COALESCE(reason, ''), COALESCE(reason_code, '')
		FROM inbox_items ORDER BY first_seen, relative_path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []ReviewItem{}
	for rows.Next() {
		var item ReviewItem
		var firstSeen, state string
		if err := rows.Scan(&item.ID, &item.Path, &item.Name, &firstSeen, &state, &item.Reason, &item.ReasonCode); err != nil {
			return nil, err
		}
		if !current.Rules().Intake(item.Path) || current.Key(pathkeys.Parent(item.Path)) != current.Key(current.Paths().Unknown()) || pathkeys.Base(item.Name) != item.Name || pathkeys.Escapes(item.Name) {
			continue
		}
		item.FirstSeen, item.Manual = database.ParseTime(firstSeen), state == "manual"
		item.Type = filetypes.Detect(item.Name, false)
		items = append(items, item)
	}
	return items, rows.Err()
}

func (service *Service) item(current *session.Session, itemID string) (ReviewItem, error) {
	items, err := service.ListReview()
	if err != nil {
		return ReviewItem{}, err
	}
	for _, item := range items {
		if item.ID == itemID {
			return item, nil
		}
	}
	return ReviewItem{}, failures.New(failures.KindNotFound, "This file is no longer waiting for review.")
}

// Inspect returns the preview, the extracted clues and up to three
// suggested destinations of a review item. Suggestions are computed on
// demand; the file name, body terms and ordinary tags only order them.
func (service *Service) Inspect(itemID string) (ReviewDetail, error) {
	current, err := service.holder.Current()
	if err != nil {
		return ReviewDetail{}, err
	}
	item, err := service.item(current, itemID)
	if err != nil {
		return ReviewDetail{}, err
	}
	detail := ReviewDetail{Item: item, PreviewKind: "none", Clues: []Clue{}, Suggestions: []Suggestion{}}
	absolute, information, err := current.Locate(item.Path)
	if err != nil || !current.Rules().Intake(item.Path) {
		return detail, nil
	}
	detail.Size = information.Size()
	if atomicfile.Dataless(information) {
		return detail, nil
	}
	found := readHints(absolute, item.Name)
	detail.Clues = clues(found)
	service.fillPreview(current, &detail, absolute)
	projects, err := service.projects.ProjectsOf(current)
	if err != nil {
		return detail, nil
	}
	outcome := evaluate(current, projects, found, item.Name)
	detail.Suggestions = suggest(current, projects, outcome, found, item.Name, detail.Text)
	return detail, nil
}

func (service *Service) fillPreview(current *session.Session, detail *ReviewDetail, absolute string) {
	switch detail.Item.Type.Preview {
	case filetypes.PreviewMarkdown, filetypes.PreviewText, filetypes.PreviewTable:
		file, err := os.Open(absolute)
		if err != nil {
			return
		}
		defer file.Close()
		content, err := io.ReadAll(io.LimitReader(file, maximumPreviewBytes))
		if err != nil {
			return
		}
		for cut := 0; cut < utf8.UTFMax && len(content) > 0 && !utf8.Valid(content); cut++ {
			content = content[:len(content)-1]
		}
		if !utf8.Valid(content) {
			return
		}
		detail.Text = string(content)
		detail.PreviewKind = "text"
		if detail.Item.Type.Preview == filetypes.PreviewMarkdown {
			// Rendered without a resolver: no link of an unfiled note is
			// followed and no image is loaded.
			rendered := markdown.Render(content, nil)
			detail.PreviewKind = "markdown"
			detail.HTML = rendered.HTML
			if rendered.Title != "" {
				detail.HTML = "<h1>" + escape(rendered.Title) + "</h1>" + detail.HTML
			}
		}
	case filetypes.PreviewPDF, filetypes.PreviewImage, filetypes.PreviewAudio, filetypes.PreviewVideo:
		if mediaAddress != nil {
			detail.PreviewKind = string(detail.Item.Type.Preview)
			detail.Address = mediaAddress(current, detail.Item.Path)
		}
	}
}

func escape(text string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(text)
}

func clues(found hints) []Clue {
	list := []Clue{}
	add := func(label string, values ...string) {
		for _, value := range values {
			if value != "" {
				list = append(list, Clue{Label: label, Value: value})
			}
		}
	}
	add("Type", found.kind)
	add("Title", found.title)
	add("Project ID", found.projectIDs...)
	add("Project path", found.projectPaths...)
	add("Project", found.projectNames...)
	add("Project tag", found.projectTags...)
	add("Entity", found.orgs...)
	if found.personal != nil {
		value := "No"
		if *found.personal {
			value = "Yes"
		}
		add("Personal", value)
	}
	add("Date", found.date)
	add("Tag", found.topics...)
	return list
}

// suggest orders up to three destinations. Projects the explicit
// references point at come first; file name, body terms and ordinary tags
// order the rest. No external service is asked.
func suggest(current *session.Session, projects []domain.Project, outcome decision, found hints, name string, body string) []Suggestion {
	type scored struct {
		project domain.Project
		score   int
	}
	referenced := map[string]bool{}
	for _, identifier := range outcome.candidates {
		referenced[identifier] = true
	}
	haystack := pathkeys.NameKey(pathkeys.Stem(name) + " " + found.title + " " + body)
	topics := map[string]bool{}
	for _, topic := range found.topics {
		topics[pathkeys.NameKey(topic)] = true
	}
	var ranked []scored
	for _, project := range projects {
		if project.Detached || project.RootPath == "" || project.Status == domain.StatusArchived {
			continue
		}
		score := 0
		if referenced[project.ID] {
			score += 100
		}
		labels := append([]string{project.DisplayName}, project.Aliases...)
		for _, label := range labels {
			key := pathkeys.NameKey(label)
			if key != "" && strings.Contains(haystack, key) {
				score += 10
			}
		}
		for _, tag := range project.Tags {
			if topics[pathkeys.NameKey(tag.Key)] || topics[pathkeys.NameKey(tag.Label)] {
				score += 5
			}
		}
		if score > 0 {
			ranked = append(ranked, scored{project, score})
		}
	}
	sort.SliceStable(ranked, func(first, second int) bool {
		if ranked[first].score != ranked[second].score {
			return ranked[first].score > ranked[second].score
		}
		return pathkeys.Compare(ranked[first].project.DisplayName, ranked[second].project.DisplayName) < 0
	})
	suggestions := []Suggestion{}
	for _, candidate := range ranked {
		if len(suggestions) >= maximumSuggestions {
			break
		}
		project := candidate.project
		suggestion := Suggestion{FolderPath: project.RootPath, ProjectName: project.DisplayName, Color: project.Color,
			Initial: project.Initial, IconAddress: project.IconAddress, Personal: project.Personal}
		if project.Entity != nil {
			suggestion.Entity = project.Entity.Name
		}
		// A meeting goes to the meetings folder of the project when it
		// has one.
		if found.meeting() || strings.Contains(pathkeys.NameKey(name), "meeting") || found.date != "" {
			if subfolder := childNamed(current, project.RootPath, meetingsFolderName); subfolder != "" {
				suggestion.FolderPath = pathkeys.Join(project.RootPath, subfolder)
				suggestion.Subfolder = subfolder
			}
		}
		suggestions = append(suggestions, suggestion)
	}
	return suggestions
}

// childNamed returns the actual name of an eligible child folder that
// matches a name without regard to case.
func childNamed(current *session.Session, folder string, name string) string {
	absolute, err := current.Absolute(folder)
	if err != nil {
		return ""
	}
	entries, err := os.ReadDir(absolute)
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.EqualFold(entry.Name(), name) && current.Rules().Eligible(pathkeys.Join(folder, entry.Name()), true) {
			return entry.Name()
		}
	}
	return ""
}

// PreviewFiling shows the exact final path of a review item in a folder.
// The file keeps its original name.
func (service *Service) PreviewFiling(itemID string, folderPath string) (FilingPreview, error) {
	current, err := service.holder.Current()
	if err != nil {
		return FilingPreview{}, err
	}
	item, err := service.item(current, itemID)
	if err != nil {
		return FilingPreview{}, err
	}
	return previewItem(current, item, folderPath, map[string]bool{}), nil
}

// PreviewBatch reserves names in selection order without writing to disk.
// Each answer corresponds to the item at the same position.
func (service *Service) PreviewBatch(itemIDs []string, folderPath string) ([]FilingPreview, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	items, err := service.ListReview()
	if err != nil {
		return nil, err
	}
	byID := map[string]ReviewItem{}
	for _, item := range items {
		byID[item.ID] = item
	}
	reserved := map[string]bool{}
	previews := make([]FilingPreview, 0, len(itemIDs))
	for _, identifier := range itemIDs {
		item, ok := byID[identifier]
		if !ok {
			previews = append(previews, FilingPreview{Message: "No longer waiting for review."})
			continue
		}
		previews = append(previews, previewItem(current, item, folderPath, reserved))
	}
	return previews, nil
}

func previewItem(current *session.Session, item ReviewItem, folderPath string, reserved map[string]bool) FilingPreview {
	folder, absolute, problem := filingFolder(current, folderPath)
	preview := FilingPreview{FinalPath: pathkeys.Join(folder, item.Name), Message: problem}
	if problem != "" {
		return preview
	}
	if _, information, err := current.Locate(item.Path); err != nil || !information.Mode().IsRegular() || atomicfile.Dataless(information) {
		preview.Message = "The source file is unavailable."
		return preview
	}
	for number := 1; number <= maximumNumberedTry; number++ {
		name := item.Name
		if number > 1 {
			name = pathkeys.NumberedName(name, number)
		}
		preview.FinalPath = pathkeys.Join(folder, name)
		if !current.Rules().Eligible(preview.FinalPath, false) {
			preview.Message = "The destination filename is hidden by the dossier rules."
			return preview
		}
		key := pathkeys.NameKey(name)
		if reserved[key] || sameName(absolute, name) != "" {
			continue
		}
		reserved[key] = true
		preview.Valid = number == 1
		preview.Collision = !preview.Valid
		if preview.Collision {
			preview.Message = item.Name + " already exists. Keep both to use a numbered name."
		}
		return preview
	}
	preview.Message = "No free name was found for this file."
	return preview
}

// filingFolder validates a destination: an ordinary eligible folder,
// project or reference, that exists and can be written.
func filingFolder(current *session.Session, folderPath string) (string, string, string) {
	folder := pathkeys.Normalize(folderPath)
	if folder == "" && strings.TrimSpace(folderPath) == "" {
		return "", "", "Choose a destination folder."
	}
	if pathkeys.Escapes(folderPath) || !current.Rules().Eligible(folder, true) {
		return folder, "", "Files cannot be filed in this folder."
	}
	absolute, information, err := current.Locate(folder)
	if err != nil || information == nil || !information.IsDir() {
		return folder, "", "This folder is not available."
	}
	if !atomicfile.MayWrite(absolute) {
		return folder, "", "This folder is read-only."
	}
	return folder, absolute, ""
}

// FileItems files review items into the chosen folders, each after its own
// preflight. Only a successful move leaves the queue; a failed item stays,
// with its reason, for a retry. One correction never creates a routing
// rule.
func (service *Service) FileItems(mutation domain.Mutation, requests []FilingRequest) ([]FilingOutcome, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return nil, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() ([]FilingOutcome, error) {
		service.passing.Lock()
		defer service.passing.Unlock()
		outcomes := make([]FilingOutcome, 0, len(requests))
		for _, request := range requests {
			outcomes = append(outcomes, service.fileOne(current, request))
		}
		service.publishCount(current)
		return outcomes, nil
	})
}

func (service *Service) fileOne(current *session.Session, request FilingRequest) FilingOutcome {
	outcome := FilingOutcome{ItemID: request.ItemID}
	item, err := service.item(current, request.ItemID)
	if err != nil {
		outcome.Message, outcome.Code = failures.MessageOf(err), string(failures.KindNotFound)
		return outcome
	}
	folder, absoluteFolder, problem := filingFolder(current, request.FolderPath)
	if problem != "" {
		outcome.Message, outcome.Code = problem, string(failures.KindTargetProtected)
		return outcome
	}
	if !current.Rules().Eligible(pathkeys.Join(folder, item.Name), false) {
		outcome.Message, outcome.Code = "The destination filename is hidden by the dossier rules.", string(failures.KindTargetProtected)
		return outcome
	}
	sourceAbsolute, information, err := current.Locate(item.Path)
	if failures.Is(err, failures.KindNotFound) {
		// Another editor moved it: the queue follows the disk.
		_, _ = current.Catalog.Exec(`DELETE FROM inbox_items WHERE id = ?`, item.ID)
		outcome.Message, outcome.Code = "This file is no longer in the inbox.", string(failures.KindNotFound)
		return outcome
	}
	if err != nil || !information.Mode().IsRegular() || atomicfile.Dataless(information) {
		outcome.Message, outcome.Code = "This file is unavailable.", string(failures.KindUnavailable)
		return outcome
	}
	name := item.Name
	if sameName(absoluteFolder, name) != "" {
		if request.Collision != "keepBoth" {
			outcome.Message = "\"" + name + "\" already exists there. Nothing was replaced."
			outcome.Code = string(failures.KindNameTaken)
			return outcome
		}
		// The first free numbered suffix before the extension.
		if name = freeName(absoluteFolder, item.Name); name == "" {
			outcome.Message, outcome.Code = "No free name was found for this file.", string(failures.KindNameTaken)
			return outcome
		}
	}
	if request.ExpectedPath != "" && request.ExpectedPath != pathkeys.Join(folder, name) {
		outcome.Message, outcome.Code = "The destination changed. Review this file again.", string(failures.KindPlanExpired)
		return outcome
	}
	digest, err := atomicfile.SHA256File(sourceAbsolute)
	if err != nil {
		outcome.Message, outcome.Code = "This file cannot be read right now.", string(failures.KindUnavailable)
		return outcome
	}
	destination := pathkeys.Join(folder, name)
	operationID, err := service.move(current, item.Path, destination, item.Name, digest, false)
	if err != nil {
		outcome.Message, outcome.Code = "The file could not be moved. It is still in the inbox.", string(failures.KindUnavailable)
		return outcome
	}
	_, _ = current.Catalog.Exec(`DELETE FROM inbox_items WHERE id = ?`, item.ID)
	service.afterFiling(current, destination, decision{})
	outcome.Moved, outcome.FinalPath, outcome.OperationID = true, destination, operationID
	projects, _ := service.projects.ProjectsOf(current)
	outcome.Message = "Moved " + name + " to " + placeOf(current, projects, folder)
	journal.New(current.Local, current.Files.PreimagesDirectory()).Note("intake", outcome.Message)
	service.recordFiled(current, item, destination, digest, information.Size(), outcome.Message)
	service.linkRuns(current)
	return outcome
}

// placeOf names a folder the way the user knows it: the display name of
// the project it belongs to, then the folders below the project folder,
// as in "Data Warehouse / Meetings". A folder outside every project is
// named by its path.
func placeOf(current *session.Session, projects []domain.Project, folder string) string {
	elements := strings.Split(folder, "/")
	owner, depth := "", 0
	for _, project := range projects {
		if project.RootPath == "" || !pathkeys.Within(current.Key(folder), current.Key(project.RootPath)) {
			continue
		}
		if rootDepth := pathkeys.Depth(project.RootPath); rootDepth > depth {
			owner, depth = project.DisplayName, rootDepth
		}
	}
	if depth > 0 {
		elements = append([]string{owner}, elements[depth:]...)
	}
	return strings.Join(elements, " / ")
}

// UndoFiling returns a filed item to the unknown folder with a manual
// review marker, so automation cannot move it again at once.
func (service *Service) UndoFiling(mutation domain.Mutation, operationID string) (ReviewItem, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return ReviewItem{}, err
	}
	service.passing.Lock()
	defer service.passing.Unlock()
	operations := journal.New(current.Local, current.Files.PreimagesDirectory())
	operation, err := operations.Get(operationID)
	if err != nil || operation.Kind != operationFiling || operation.State != journal.StateComplete ||
		time.Since(operation.CreatedAt) > journal.UndoRetention {
		return ReviewItem{}, failures.New(failures.KindConflict, "This filing can no longer be undone.")
	}
	var payload filingPayload
	if err := json.Unmarshal(operation.Payload, &payload); err != nil {
		return ReviewItem{}, failures.New(failures.KindConflict, "This filing can no longer be undone.")
	}
	if !current.Rules().Eligible(payload.Destination, false) || !current.Rules().Intake(pathkeys.Join(current.Paths().Unknown(), payload.OriginalName)) {
		return ReviewItem{}, failures.New(failures.KindTargetProtected, "This filing is now hidden.")
	}
	filedAbsolute, _, err := current.Locate(payload.Destination)
	if err != nil {
		return ReviewItem{}, failures.New(failures.KindNotFound, "\""+payload.Destination+"\" is no longer there.")
	}
	if moved, err := atomicfile.SHA256File(filedAbsolute); err != nil || moved != payload.Digest {
		return ReviewItem{}, failures.New(failures.KindSourceChanged, "The filed file was edited since, so it is left where it is.")
	}
	unknown := current.Paths().Unknown()
	unknownAbsolute, err := ensureDirectory(current, unknown)
	if err != nil {
		return ReviewItem{}, failures.Wrap(failures.KindUnavailable, "The inbox is not available right now.", err)
	}
	name := freeName(unknownAbsolute, payload.OriginalName)
	if name == "" {
		return ReviewItem{}, failures.New(failures.KindNameTaken, "No free name was found in the inbox.")
	}
	if !current.Rules().Intake(pathkeys.Join(unknown, name)) {
		return ReviewItem{}, failures.New(failures.KindTargetProtected, "This filename is now hidden.")
	}
	if err := atomicfile.MoveNoReplace(filedAbsolute, filepath.Join(unknownAbsolute, name)); err != nil {
		return ReviewItem{}, failures.Wrap(failures.KindUnavailable, "The file could not be moved back.", err)
	}
	_ = operations.SetState(operationID, journal.StateUndone)
	returned := pathkeys.Join(unknown, name)
	service.recordUndone(current, payload.Destination, returned)
	service.addReviewRow(current, returned, payload.OriginalName, payload.Digest, "manual", ReasonManual, "Returned by Undo. Choose a destination.")
	if service.index != nil {
		service.index.Changed(current, []string{payload.Destination})
	}
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: []string{pathkeys.Parent(payload.Destination)}})
	service.publishCount(current)
	items, err := service.ListReview()
	if err != nil {
		return ReviewItem{}, err
	}
	for _, item := range items {
		if current.Key(item.Path) == current.Key(returned) {
			return item, nil
		}
	}
	return ReviewItem{}, nil
}
