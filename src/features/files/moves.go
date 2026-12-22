package files

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/failures"
	"dossier/src/shared/filetypes"
	"dossier/src/shared/journal"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/visibility"
)

const (
	operationMove = "move"
	// planLifetime is how long a previewed move can be committed.
	planLifetime = 5 * time.Minute
	stepMove     = "move"
	stepPartner  = "movePartner"
	stepRewrite  = "rewrite"
)

// MoveRequest asks to move or rename one file or folder. A rename keeps
// the folder and changes the name; a move may do both.
type MoveRequest struct {
	SourcePath        string `json:"sourcePath"`
	DestinationFolder string `json:"destinationFolder"`
	// NewName is empty to keep the current name.
	NewName string `json:"newName"`
}

// LinkUpdate is a note whose links the move can update.
type LinkUpdate struct {
	NotePath string `json:"notePath"`
	Count    int    `json:"count"`
}

// PartnerMove is the other half of a PDF and its note.
type PartnerMove struct {
	SourcePath      string `json:"sourcePath"`
	DestinationPath string `json:"destinationPath"`
	// Collision tells the partner cannot land: the pair is refused until
	// it is resolved.
	Collision bool `json:"collision"`
}

// MovePlan is the preview of a move: where it lands and what it touches.
type MovePlan struct {
	ID              string `json:"id"`
	SourcePath      string `json:"sourcePath"`
	DestinationPath string `json:"destinationPath"`
	Folder          bool   `json:"folder"`
	// Rename tells the item stays in its folder.
	Rename bool `json:"rename"`
	// Inheritance is the change of project membership.
	Inheritance domain.MoveImpact `json:"inheritance"`
	// LinkUpdates are the notes with links that resolve without ambiguity
	// and whose content matches the index.
	LinkUpdates []LinkUpdate `json:"linkUpdates"`
	LinkCount   int          `json:"linkCount"`
	// Unresolved are notes with links to the moved item that cannot be
	// updated safely; they are reported, never guessed.
	Unresolved []string `json:"unresolved"`
	// Partner is set when a PDF and its note would move together.
	Partner *PartnerMove `json:"partner"`
	// Blocked explains why the move is refused.
	Blocked string `json:"blocked"`
	// NeedsConfirmation tells inherited project fields would be replaced
	// or removed.
	NeedsConfirmation bool `json:"needsConfirmation"`
}

// MoveOptions are the choices made on the preview.
type MoveOptions struct {
	UpdateLinks bool `json:"updateLinks"`
	MovePartner bool `json:"movePartner"`
	// ConfirmInheritance accepts the replacement or removal of inherited
	// project fields.
	ConfirmInheritance bool `json:"confirmInheritance"`
}

// MoveResult reports a committed move.
type MoveResult struct {
	OperationID  string   `json:"operationId"`
	Path         string   `json:"path"`
	PartnerPath  string   `json:"partnerPath"`
	LinksUpdated int      `json:"linksUpdated"`
	Unresolved   []string `json:"unresolved"`
	// Message reads like "Moved Planning.md to Data Warehouse / Meetings".
	Message string `json:"message"`
}

// noteEdit holds the link rewrites of one note, by the offset of each link
// in the content that was planned on.
type noteEdit struct {
	notePath     string
	expectedMD5  string
	replacements map[int]string
}

type storedPlan struct {
	plan        MovePlan
	edits       []noteEdit
	workspaceID string
	sequence    uint64
	created     time.Time
	caseOnly    bool
}

type movePayload struct {
	Folder             bool   `json:"folder"`
	Source             string `json:"source"`
	Destination        string `json:"destination"`
	PartnerSource      string `json:"partnerSource"`
	PartnerDestination string `json:"partnerDestination"`
}

// PlanMove previews a move or a rename: the destination, the impact on
// links and on project membership, and the partner of a PDF or its note.
// It rejects a move onto itself or into its own descendant, reserved and
// hidden paths, links, read-only targets and a same-folder move that
// changes nothing. Nothing is written.
func (service *Service) PlanMove(request MoveRequest) (MovePlan, error) {
	current, err := service.holder.Current()
	if err != nil {
		return MovePlan{}, err
	}
	if err := current.RequireWritable(); err != nil {
		return MovePlan{}, err
	}
	stored, err := service.buildPlan(current, request)
	if err != nil {
		return MovePlan{}, err
	}
	service.plansMutex.Lock()
	for identifier, previous := range service.plans {
		if time.Since(previous.created) > planLifetime {
			delete(service.plans, identifier)
		}
	}
	service.plans[stored.plan.ID] = stored
	service.plansMutex.Unlock()
	return stored.plan, nil
}

func (service *Service) buildPlan(current *session.Session, request MoveRequest) (*storedPlan, error) {
	source := pathkeys.Normalize(request.SourcePath)
	if source == "" || pathkeys.Escapes(request.SourcePath) {
		return nil, failures.New(failures.KindTargetProtected, "The dossier folder itself cannot be moved.")
	}
	sourceAbsolute, sourceInformation, err := current.Locate(source)
	if err != nil {
		return nil, err
	}
	isFolder := sourceInformation.IsDir()
	if !current.Rules().Eligible(source, isFolder) {
		return nil, failures.New(failures.KindTargetProtected, "This item cannot be moved from here.")
	}
	name := strings.TrimSpace(request.NewName)
	if name == "" {
		name = pathkeys.Base(source)
	}
	destinationFolderPath := pathkeys.Normalize(request.DestinationFolder)
	plan := MovePlan{ID: domain.NewIdentifier(), SourcePath: source, Folder: isFolder, LinkUpdates: []LinkUpdate{}, Unresolved: []string{}}
	plan.DestinationPath = pathkeys.Join(destinationFolderPath, name)
	plan.Rename = current.Key(pathkeys.Parent(source)) == current.Key(destinationFolderPath)
	stored := &storedPlan{plan: plan, workspaceID: current.WorkspaceID, sequence: current.Sequence, created: time.Now()}
	block := func(reason string) (*storedPlan, error) {
		stored.plan.Blocked = reason
		return stored, nil
	}

	folder, absoluteFolder, err := destinationFolder(current, request.DestinationFolder)
	if err != nil {
		return block(failures.MessageOf(err))
	}
	sourceKey := current.Key(source)
	stored.caseOnly = caseRename(current, source, plan.DestinationPath)
	switch {
	case source == plan.DestinationPath:
		return block("It is already there.")
	case isFolder && pathkeys.Within(current.Key(folder), sourceKey):
		return block("A folder cannot be moved into itself.")
	}
	if name != pathkeys.Base(source) {
		if err := pathkeys.ValidateName(name); err != nil {
			return block(failures.MessageOf(err))
		}
	}
	if !current.Rules().Eligible(plan.DestinationPath, isFolder) {
		return block("This name is reserved or hidden by the dossier rules.")
	}
	if err := pathkeys.ValidateDestination(filepath.Join(absoluteFolder, name)); err != nil {
		return block(failures.MessageOf(err))
	}
	if existing := existingName(absoluteFolder, name); existing != "" && !stored.caseOnly {
		// Both paths are shown; nothing is ever overwritten.
		return block("\"" + pathkeys.Join(folder, existing) + "\" already exists. \"" + source + "\" was not moved.")
	}
	if !atomicfile.MayWrite(filepath.Dir(sourceAbsolute)) {
		return block("The folder that holds this item is read-only.")
	}
	if isFolder && hasHiddenContent(current, source) {
		// Hidden names are not listed.
		return block("This folder contains hidden files, so the app cannot move it as a whole. Reveal it in Finder to move it there.")
	}

	impact, err := service.projects.MoveImpact(current, source, isFolder, folder, name)
	if err != nil {
		return nil, err
	}
	stored.plan.Inheritance = impact
	if impact.Blocked != "" {
		return block(impact.Blocked)
	}
	stored.plan.NeedsConfirmation = impact.ReplacesInherited || impact.RemovesInherited

	if !isFolder {
		stored.plan.Partner = partnerOf(current, source, folder, name)
	}
	relocate := relocation(current, stored.plan)
	stored.edits, stored.plan.Unresolved = service.planLinks(current, stored.plan, relocate)
	for _, edit := range stored.edits {
		stored.plan.LinkUpdates = append(stored.plan.LinkUpdates, LinkUpdate{NotePath: edit.notePath, Count: len(edit.replacements)})
		stored.plan.LinkCount += len(edit.replacements)
	}
	return stored, nil
}

// benignHidden are files the system leaves in folders; they travel with a
// folder without notice.
var benignHidden = map[string]bool{".ds_store": true, "thumbs.db": true, "desktop.ini": true, ".localized": true, "icon\r": true}

// hasHiddenContent reports whether a folder holds user data the dossier
// does not show, which a move would carry along unseen.
func hasHiddenContent(current *session.Session, folder string) bool {
	rules := current.Rules()
	found := false
	var visit func(relative string)
	visit = func(relative string) {
		if found {
			return
		}
		absolute, err := current.Absolute(relative)
		if err != nil {
			return
		}
		entries, err := os.ReadDir(absolute)
		if err != nil {
			found = true
			return
		}
		for _, entry := range entries {
			lowered := strings.ToLower(entry.Name())
			if lowered == visibility.SidecarName || benignHidden[lowered] {
				continue
			}
			information, err := entry.Info()
			child := pathkeys.Join(relative, entry.Name())
			if err != nil || !visibility.AllowedEntry(entry.Name(), information.Mode()) || !rules.Eligible(child, entry.IsDir()) {
				found = true
				return
			}
			if entry.IsDir() {
				visit(child)
			}
		}
	}
	visit(folder)
	return found
}

// partnerOf finds the other half of a PDF and note pair that sits beside
// the moved file, and where it would land.
func partnerOf(current *session.Session, source string, destinationFolder string, newName string) *PartnerMove {
	name := pathkeys.Base(source)
	var partnerName, movedPartnerName string
	switch {
	case filetypes.IsPDF(name):
		partnerName, movedPartnerName = pathkeys.Stem(name)+".md", pathkeys.Stem(newName)+".md"
	case filetypes.IsMarkdown(name):
		partnerName, movedPartnerName = pathkeys.Stem(name)+".pdf", pathkeys.Stem(newName)+".pdf"
	default:
		return nil
	}
	sourceFolder := pathkeys.Parent(source)
	absoluteFolder, err := current.Absolute(sourceFolder)
	if err != nil {
		return nil
	}
	existing := existingName(absoluteFolder, partnerName)
	if existing == "" || !current.Rules().Eligible(pathkeys.Join(sourceFolder, existing), false) {
		return nil
	}
	partner := &PartnerMove{SourcePath: pathkeys.Join(sourceFolder, existing), DestinationPath: pathkeys.Join(destinationFolder, movedPartnerName)}
	if _, information, err := current.Locate(partner.SourcePath); err != nil || !information.Mode().IsRegular() || !current.Rules().Eligible(partner.DestinationPath, false) {
		return nil
	}
	if absoluteDestination, err := current.Absolute(destinationFolder); err == nil {
		if taken := existingName(absoluteDestination, movedPartnerName); taken != "" && !caseRename(current, partner.SourcePath, partner.DestinationPath) {
			partner.Collision = true
		}
	}
	return partner
}

// relocation maps a path before the move to its path after it.
func relocation(current *session.Session, plan MovePlan) func(string) string {
	sourceKey := current.Key(plan.SourcePath)
	return func(before string) string {
		key := current.Key(before)
		switch {
		case key == sourceKey:
			return plan.DestinationPath
		case plan.Folder && pathkeys.Within(key, sourceKey):
			return plan.DestinationPath + before[len(plan.SourcePath):]
		case plan.Partner != nil && !plan.Partner.Collision && key == current.Key(plan.Partner.SourcePath):
			return plan.Partner.DestinationPath
		}
		return before
	}
}

// CommitMove performs a previewed move. The preview expires when the
// paths, the permissions or the inherited context changed since: the move
// is planned again and compared before anything is renamed.
func (service *Service) CommitMove(mutation domain.Mutation, planID string, options MoveOptions) (MoveResult, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return MoveResult{}, err
	}
	return session.Once(current, mutation.IdempotencyKey, func() (MoveResult, error) {
		service.plansMutex.Lock()
		stored, found := service.plans[planID]
		delete(service.plans, planID)
		service.plansMutex.Unlock()
		if !found || stored.sequence != current.Sequence || time.Since(stored.created) > planLifetime {
			return MoveResult{}, failures.New(failures.KindPlanExpired, "This preview expired. Review the move again.")
		}
		if stored.plan.Blocked != "" {
			return MoveResult{}, failures.New(failures.KindConflict, stored.plan.Blocked)
		}
		fresh, err := service.buildPlan(current, MoveRequest{SourcePath: stored.plan.SourcePath,
			DestinationFolder: pathkeys.Parent(stored.plan.DestinationPath), NewName: pathkeys.Base(stored.plan.DestinationPath)})
		if err != nil {
			return MoveResult{}, err
		}
		if !samePlan(stored.plan, fresh.plan) {
			return MoveResult{}, failures.New(failures.KindPlanExpired, "The files or their project changed since the preview. Review the move again.")
		}
		if fresh.plan.Blocked != "" {
			return MoveResult{}, failures.New(failures.KindConflict, fresh.plan.Blocked)
		}
		if fresh.plan.NeedsConfirmation && !options.ConfirmInheritance {
			return MoveResult{}, failures.New(failures.KindConflict, "Confirm the change of project properties first.")
		}
		if fresh.plan.Partner != nil && options.MovePartner && fresh.plan.Partner.Collision {
			return MoveResult{}, failures.New(failures.KindConflict,
				"\""+fresh.plan.Partner.DestinationPath+"\" already exists, so the PDF and its note cannot move together yet.")
		}
		return service.commit(current, fresh, options)
	})
}

func samePlan(previewed MovePlan, fresh MovePlan) bool {
	return previewed.DestinationPath == fresh.DestinationPath && previewed.Blocked == fresh.Blocked &&
		previewed.Folder == fresh.Folder && reflect.DeepEqual(previewed.Inheritance, fresh.Inheritance) &&
		reflect.DeepEqual(previewed.Partner, fresh.Partner)
}

func (service *Service) commit(current *session.Session, stored *storedPlan, options MoveOptions) (MoveResult, error) {
	plan := stored.plan
	partner := plan.Partner
	if partner != nil && !options.MovePartner {
		partner = nil
		plan.Partner = nil
		// The links are planned again without the partner moving.
		stored.edits, plan.Unresolved = service.planLinks(current, plan, relocation(current, plan))
	}
	if !options.UpdateLinks {
		stored.edits = nil
	}
	sourceAbsolute, _ := current.Absolute(plan.SourcePath)
	destinationAbsolute, _ := current.Absolute(plan.DestinationPath)
	operations := journal.New(current.Local, current.Files.PreimagesDirectory())
	steps := []journal.Step{{Action: stepMove, Source: plan.SourcePath, Destination: plan.DestinationPath, BeforeHash: fileHash(sourceAbsolute, plan.Folder)}}
	payload := movePayload{Folder: plan.Folder, Source: plan.SourcePath, Destination: plan.DestinationPath}
	if partner != nil {
		partnerAbsolute, _ := current.Absolute(partner.SourcePath)
		steps = append(steps, journal.Step{Action: stepPartner, Source: partner.SourcePath, Destination: partner.DestinationPath, BeforeHash: fileHash(partnerAbsolute, false)})
		payload.PartnerSource, payload.PartnerDestination = partner.SourcePath, partner.DestinationPath
	}
	relocate := relocation(current, plan)
	for _, edit := range stored.edits {
		steps = append(steps, journal.Step{Action: stepRewrite, Source: edit.notePath, Destination: relocate(edit.notePath)})
	}
	operationID, err := operations.Begin(operationMove, current.WorkspaceID, "Move "+pathkeys.Base(plan.SourcePath), payload, steps)
	if err != nil {
		return MoveResult{}, err
	}

	// The parent is checked again right before the rename.
	if _, _, err := current.Locate(pathkeys.Parent(plan.DestinationPath)); err != nil {
		_ = operations.SetState(operationID, journal.StateFailed)
		return MoveResult{}, err
	}
	if err := rename(sourceAbsolute, destinationAbsolute, stored.caseOnly); err != nil {
		_ = operations.SetState(operationID, journal.StateFailed)
		return MoveResult{}, moveFailure(err, plan.SourcePath, plan.DestinationPath)
	}
	_ = operations.Mark(operationID, 1, journal.OutcomeDone, steps[0].BeforeHash)
	result := MoveResult{OperationID: operationID, Path: plan.DestinationPath, Unresolved: plan.Unresolved}

	if partner != nil {
		partnerSource, _ := current.Absolute(partner.SourcePath)
		partnerDestination, _ := current.Absolute(partner.DestinationPath)
		if err := rename(partnerSource, partnerDestination, caseRename(current, partner.SourcePath, partner.DestinationPath)); err != nil {
			_ = operations.Mark(operationID, 2, journal.OutcomeFailed, "")
			result.Unresolved = append(result.Unresolved, partner.SourcePath)
			partner = nil
		} else {
			_ = operations.Mark(operationID, 2, journal.OutcomeDone, steps[1].BeforeHash)
			result.PartnerPath = partner.DestinationPath
		}
	}
	_ = operations.SetState(operationID, journal.StatePublished)

	if err := service.moveRows(current, plan, partner); err != nil {
		return result, err
	}
	if plan.Folder {
		if err := service.projects.AfterMove(current, plan.DestinationPath); err != nil {
			result.Unresolved = append(result.Unresolved, "project properties of "+plan.DestinationPath)
		}
		if err := service.projects.AfterRename(current, plan.SourcePath, plan.DestinationPath); err != nil {
			result.Unresolved = append(result.Unresolved, "project name of "+plan.DestinationPath)
		}
	}
	firstRewrite := len(steps) - len(stored.edits) + 1
	changed := []string{plan.SourcePath, plan.DestinationPath}
	for index, edit := range stored.edits {
		notePath := relocate(edit.notePath)
		count, before, after, reference := service.rewriteNote(current, operations, notePath, edit)
		if count == 0 {
			_ = operations.Mark(operationID, firstRewrite+index, journal.OutcomeSkipped, "")
			result.Unresolved = append(result.Unresolved, notePath)
			continue
		}
		_, _ = current.Local.Exec(`UPDATE operation_steps SET before_hash = ?, after_hash = ?, backup_ref = ?, outcome = ? WHERE operation_id = ? AND sequence = ?`,
			before, after, reference, journal.OutcomeDone, operationID, firstRewrite+index)
		result.LinksUpdated += count
		changed = append(changed, notePath)
	}
	if partner != nil {
		changed = append(changed, partner.SourcePath, partner.DestinationPath)
	}
	_ = operations.SetState(operationID, journal.StateComplete)

	result.Message = moveMessage(plan)
	operations.Note("files", result.Message)
	if service.index != nil {
		service.index.Changed(current, changed)
	}
	service.allow(current, changed)
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{
		Folders: []string{pathkeys.Parent(plan.SourcePath), pathkeys.Parent(plan.DestinationPath)}, Files: changed})
	service.requestPublish(true)
	return result, nil
}

// Compare basenames independently of the volume's lookup rules.
func caseRename(current *session.Session, from, to string) bool {
	return current.Key(pathkeys.Parent(from)) == current.Key(pathkeys.Parent(to)) && pathkeys.NameKey(pathkeys.Base(from)) == pathkeys.NameKey(pathkeys.Base(to))
}

// rename moves an item without ever replacing another one. A case-only
// rename goes through a unique temporary name.
func rename(source string, destination string, caseOnly bool) error {
	if caseOnly {
		return atomicfile.MoveCaseOnly(source, destination)
	}
	return atomicfile.MoveNoReplace(source, destination)
}

func moveFailure(err error, source string, destination string) error {
	if errors.Is(err, atomicfile.ErrExists) {
		return failures.New(failures.KindNameTaken, "\""+destination+"\" already exists. \""+source+"\" was not moved.")
	}
	return failures.Wrap(failures.KindUnavailable, "\""+source+"\" could not be moved.", err)
}

func moveMessage(plan MovePlan) string {
	name := pathkeys.Base(plan.DestinationPath)
	if plan.Rename {
		return "Renamed " + pathkeys.Base(plan.SourcePath) + " to " + name
	}
	folder := pathkeys.Parent(plan.DestinationPath)
	if folder == "" {
		return "Moved " + name + " to the dossier root"
	}
	return "Moved " + name + " to " + strings.ReplaceAll(folder, "/", " / ")
}

// fileHash is the SHA-256 of a file, empty for a folder.
func fileHash(absolute string, isFolder bool) string {
	if isFolder {
		return ""
	}
	hash, _ := atomicfile.SHA256File(absolute)
	return hash
}

// moveRows updates the path mappings of the catalog so identifiers, PDF
// pairs and search results follow the move.
func (service *Service) moveRows(current *session.Session, plan MovePlan, partner *PartnerMove) error {
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	if plan.Folder {
		err = catalogrows.MoveFolder(transaction, plan.SourcePath, plan.DestinationPath, current.CaseSensitive)
	} else {
		err = catalogrows.MoveFile(transaction, plan.SourcePath, plan.DestinationPath, current.CaseSensitive)
	}
	if err != nil {
		return err
	}
	if partner != nil {
		if err := catalogrows.MoveFile(transaction, partner.SourcePath, partner.DestinationPath, current.CaseSensitive); err != nil {
			return err
		}
	}
	return transaction.Commit()
}

// rewriteNote applies the planned link rewrites to one note, only when its
// content is still the one the rewrites were planned on. It returns the
// number of links rewritten with the hashes and the saved previous bytes.
func (service *Service) rewriteNote(current *session.Session, operations *journal.Journal, notePath string, edit noteEdit) (int, string, string, string) {
	absolute, _, err := current.Locate(notePath)
	if err != nil {
		return 0, "", "", ""
	}
	content, err := os.ReadFile(absolute)
	if err != nil || atomicfile.MD5(content) != edit.expectedMD5 {
		return 0, "", "", ""
	}
	rewritten, count := rewriteLinks(content, edit.replacements)
	if count == 0 {
		return 0, "", "", ""
	}
	reference, err := operations.SavePreimage(content)
	if err != nil {
		return 0, "", "", ""
	}
	before := atomicfile.SHA256(content)
	if err := atomicfile.Replace(absolute, rewritten, before); err != nil {
		return 0, "", "", ""
	}
	return count, before, atomicfile.SHA256(rewritten), reference
}

// UndoResult reports an undone operation.
type UndoResult struct {
	Path    string `json:"path"`
	Message string `json:"message"`
	// Skipped are notes whose links were left as they are because the
	// note changed after the move.
	Skipped []string `json:"skipped"`
}

// Undo reverts a move while the original place is still free and the moved
// file is unchanged. Rewritten links are restored in the notes that were
// not edited since.
func (service *Service) Undo(mutation domain.Mutation, operationID string) (UndoResult, error) {
	current, err := service.holder.Writable(mutation.WorkspaceID)
	if err != nil {
		return UndoResult{}, err
	}
	operations := journal.New(current.Local, current.Files.PreimagesDirectory())
	operation, err := operations.Get(operationID)
	if err != nil || operation.Kind != operationMove {
		return UndoResult{}, failures.New(failures.KindNotFound, "This move can no longer be undone.")
	}
	if operation.State != journal.StateComplete || time.Since(operation.CreatedAt) > journal.UndoRetention {
		return UndoResult{}, failures.New(failures.KindConflict, "This move can no longer be undone.")
	}
	var payload movePayload
	if err := json.Unmarshal(operation.Payload, &payload); err != nil {
		return UndoResult{}, failures.New(failures.KindConflict, "This move can no longer be undone.")
	}
	// A moved note may itself have had links rewritten. The last completed
	// step at each destination describes the bytes Undo must find there.
	expected := map[string]string{}
	for _, step := range operation.Steps {
		if step.Outcome == journal.OutcomeDone {
			expected[step.Destination] = step.AfterHash
		}
	}
	check := func(original, moved string, folder bool) error {
		if !current.Rules().Eligible(original, folder) || !current.Rules().Eligible(moved, folder) {
			return failures.New(failures.KindTargetProtected, "This move now includes a hidden item.")
		}
		_, parent, err := current.Locate(pathkeys.Parent(original))
		if err != nil {
			return err
		}
		if !parent.IsDir() {
			return failures.New(failures.KindNotFound, "The original folder is missing.")
		}
		originalAbsolute, _ := current.Absolute(original)
		if !caseRename(current, original, moved) && existingName(filepath.Dir(originalAbsolute), pathkeys.Base(original)) != "" {
			return failures.New(failures.KindNameTaken, original+" exists again, so the move cannot be undone. Nothing was overwritten.")
		}
		absolute, information, err := current.Locate(moved)
		if err != nil {
			return err
		}
		if information.IsDir() != folder || atomicfile.Dataless(information) || (!folder && (expected[moved] == "" || fileHash(absolute, false) != expected[moved])) || (folder && hasHiddenContent(current, moved)) {
			return failures.New(failures.KindSourceChanged, "The moved item changed, so the move cannot be undone automatically.")
		}
		return nil
	}
	if err := check(payload.Source, payload.Destination, payload.Folder); err != nil {
		return UndoResult{}, err
	}
	if payload.PartnerSource != "" {
		if err := check(payload.PartnerSource, payload.PartnerDestination, false); err != nil {
			return UndoResult{}, err
		}
	}
	sourceAbsolute, _ := current.Absolute(payload.Source)
	destinationAbsolute, _ := current.Absolute(payload.Destination)
	caseOnly := caseRename(current, payload.Source, payload.Destination)
	result := UndoResult{Path: payload.Source, Skipped: []string{}}
	// Links first, while the notes are still where the move left them.
	for _, step := range operation.Steps {
		if step.Action != stepRewrite || step.Outcome != journal.OutcomeDone {
			continue
		}
		absolute, information, locateError := current.Locate(step.Destination)
		if locateError != nil || !information.Mode().IsRegular() || !current.Rules().Eligible(step.Destination, false) {
			result.Skipped = append(result.Skipped, step.Destination)
			continue
		}
		previous, err := operations.Preimage(step.BackupRef)
		if err != nil || atomicfile.Replace(absolute, previous, step.AfterHash) != nil {
			result.Skipped = append(result.Skipped, step.Destination)
		}
	}
	if err := rename(destinationAbsolute, sourceAbsolute, caseOnly); err != nil {
		return result, moveFailure(err, payload.Destination, payload.Source)
	}
	plan := MovePlan{SourcePath: payload.Destination, DestinationPath: payload.Source, Folder: payload.Folder}
	var partner *PartnerMove
	if payload.PartnerSource != "" {
		partnerSource, _ := current.Absolute(payload.PartnerSource)
		partnerDestination, _ := current.Absolute(payload.PartnerDestination)
		if err := rename(partnerDestination, partnerSource, caseRename(current, payload.PartnerDestination, payload.PartnerSource)); err != nil {
			return result, moveFailure(err, payload.PartnerDestination, payload.PartnerSource)
		} else {
			partner = &PartnerMove{SourcePath: payload.PartnerDestination, DestinationPath: payload.PartnerSource}
		}
	}
	if err := service.moveRows(current, plan, partner); err != nil {
		return result, err
	}
	if payload.Folder {
		_ = service.projects.AfterMove(current, payload.Source)
		_ = service.projects.AfterRename(current, payload.Destination, payload.Source)
	}
	_ = operations.SetState(operationID, journal.StateUndone)
	result.Message = "Moved " + pathkeys.Base(payload.Source) + " back"
	operations.Note("files", result.Message)
	changed := []string{payload.Source, payload.Destination}
	for _, step := range operation.Steps {
		if step.Action == stepRewrite {
			changed = append(changed, step.Source, step.Destination)
		}
	}
	if partner != nil {
		changed = append(changed, payload.PartnerSource, payload.PartnerDestination)
	}
	if service.index != nil {
		service.index.Changed(current, changed)
	}
	service.allow(current, changed)
	service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{
		Folders: []string{pathkeys.Parent(payload.Source), pathkeys.Parent(payload.Destination)}, Files: changed})
	service.requestPublish(true)
	return result, nil
}

// Recover finishes the moves a crash interrupted between the rename and
// the catalog commit: the item is where the rename left it, so the catalog
// follows. A move that never renamed anything is closed as failed.
//
//wails:ignore
func (service *Service) Recover(current *session.Session) {
	if !current.Writable() {
		return
	}
	operations := journal.New(current.Local, current.Files.PreimagesDirectory())
	unfinished, err := operations.Unfinished()
	if err != nil {
		return
	}
	for _, operation := range unfinished {
		if operation.Kind != operationMove {
			continue
		}
		var payload movePayload
		if err := json.Unmarshal(operation.Payload, &payload); err != nil {
			_ = operations.SetState(operation.ID, journal.StateFailed)
			continue
		}
		sourceAbsolute, _ := current.Absolute(payload.Source)
		destinationAbsolute, _ := current.Absolute(payload.Destination)
		_, sourceError := os.Lstat(sourceAbsolute)
		_, destinationError := os.Lstat(destinationAbsolute)
		if sourceError == nil || destinationError != nil {
			_ = operations.SetState(operation.ID, journal.StateFailed)
			continue
		}
		plan := MovePlan{SourcePath: payload.Source, DestinationPath: payload.Destination, Folder: payload.Folder}
		var partner *PartnerMove
		if payload.PartnerSource != "" {
			if partnerAbsolute, _ := current.Absolute(payload.PartnerDestination); partnerAbsolute != "" {
				if _, err := os.Lstat(partnerAbsolute); err == nil {
					partner = &PartnerMove{SourcePath: payload.PartnerSource, DestinationPath: payload.PartnerDestination}
				}
			}
		}
		if service.moveRows(current, plan, partner) != nil {
			_ = operations.SetState(operation.ID, journal.StateFailed)
			continue
		}
		if payload.Folder {
			_ = service.projects.AfterMove(current, payload.Destination)
			_ = service.projects.AfterRename(current, payload.Source, payload.Destination)
		}
		_ = operations.SetState(operation.ID, journal.StateComplete)
		if service.index != nil {
			service.index.Changed(current, []string{payload.Source, payload.Destination})
		}
	}
}
