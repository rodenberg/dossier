package catalog

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"sort"

	"dossier/src/domain"
	"dossier/src/shared/atomicfile"
	"dossier/src/shared/catalogrows"
	"dossier/src/shared/failures"
	"dossier/src/shared/journal"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
	"dossier/src/shared/sidecar"
	"dossier/src/shared/visibility"
)

const operationPropagate = "propagate"

// Folder sidecar states stored in folder_context.
const (
	stateCurrent  = "current"
	statePending  = "pending"
	stateConflict = "conflict"
	stateInvalid  = "invalid"
	stateMissing  = "missing"
)

// Actions a propagation takes on one folder.
const (
	actionKeep     = "keep"
	actionCreate   = "create"
	actionRewrite  = "rewrite"
	actionConflict = "conflict"
	actionInvalid  = "invalid"
	actionBlocked  = "blocked"
)

// FolderConflict names a folder whose sidecar cannot follow the project
// without a decision.
type FolderConflict struct {
	FolderPath string `json:"folderPath"`
	// Reason is conflict (managed values edited in the folder), invalid
	// (the file is not valid), or blocked (it cannot be written).
	Reason  string `json:"reason"`
	Message string `json:"message"`
	// Differences lists the managed fields that differ from the project.
	Differences []string `json:"differences"`
}

// PropagationSummary reports what a propagation did.
type PropagationSummary struct {
	ProjectID string `json:"projectId"`
	// Folders is the number of eligible folders of the project, root
	// included.
	Folders   int              `json:"folders"`
	Created   int              `json:"created"`
	Rewritten int              `json:"rewritten"`
	Unchanged int              `json:"unchanged"`
	Conflicts []FolderConflict `json:"conflicts"`
	// Complete tells every eligible folder was verified to match the
	// project. False is never reported as success.
	Complete    bool   `json:"complete"`
	OperationID string `json:"operationId"`
}

// folderPlan is what a propagation would do to one folder.
type folderPlan struct {
	path        string
	action      string
	before      []byte
	beforeHash  string
	after       []byte
	message     string
	differences []string
	// foreign tells the sidecar names another project: nothing is written in
	// that branch.
	foreign bool
}

// projectFolders lists the eligible folders of a project, parent first and
// in stable tree order, without following links.
func projectFolders(current *session.Session, rootPath string) ([]string, bool) {
	rules := current.Rules()
	complete := true
	var folders []string
	var visit func(folder string)
	visit = func(folder string) {
		folders = append(folders, folder)
		absolute, err := current.Absolute(folder)
		if err != nil {
			complete = false
			return
		}
		entries, err := os.ReadDir(absolute)
		if err != nil {
			complete = false
			return
		}
		var children []string
		for _, entry := range entries {
			information, err := entry.Info()
			if err != nil || !information.IsDir() || !visibility.AllowedEntry(entry.Name(), information.Mode()) {
				continue
			}
			child := pathkeys.Join(folder, entry.Name())
			if rules.Eligible(child, true) {
				children = append(children, child)
			}
		}
		sort.Slice(children, func(first, second int) bool {
			return pathkeys.Compare(pathkeys.Base(children[first]), pathkeys.Base(children[second])) < 0
		})
		for _, child := range children {
			visit(child)
		}
	}
	visit(pathkeys.Normalize(rootPath))
	return folders, complete
}

// planPropagation decides, for every folder of a project, how its sidecar
// reaches the intended root properties. previous are the properties the
// project had before, used to tell a stale copy from an edited one. A folder
// whose sidecar names another project is reported and its whole branch is
// left out: nothing is written below it.
func planPropagation(current *session.Session, rootPath string, intended sidecar.Properties, rootContent []byte, previous []sidecar.Properties) ([]folderPlan, bool) {
	folders, complete := projectFolders(current, rootPath)
	recorded := recordedHashes(current, intended.ProjectID)
	plans := make([]folderPlan, 0, len(folders))
	parentContent := map[string][]byte{}
	var foreignBranches []string
	for index, folder := range folders {
		if insideAny(current.Key(folder), foreignBranches) {
			continue
		}
		plan := folderPlan{path: folder}
		absolute, _ := current.Absolute(pathkeys.Join(folder, visibility.SidecarName))
		content, err := readSidecar(absolute)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// The nearest valid parent is copied byte for byte.
			source := rootContent
			if index > 0 {
				if inherited, found := parentContent[pathkeys.Parent(folder)]; found {
					source = inherited
				}
			}
			plan.action, plan.after = actionCreate, source
		case err != nil:
			plan.action, plan.message = actionBlocked, "Its _.md file cannot be read right now."
		default:
			plan.before, plan.beforeHash = content, atomicfile.SHA256(content)
			plan = classify(plan, intended, previous, index == 0, recorded[current.Key(folder)])
		}
		if plan.action == actionCreate || plan.action == actionRewrite {
			if !atomicfile.MayWrite(filepath.Dir(absolute)) {
				plan.action, plan.message = actionBlocked, "This folder is read-only."
			}
		}
		switch plan.action {
		case actionKeep:
			parentContent[folder] = plan.before
		case actionCreate, actionRewrite:
			parentContent[folder] = plan.after
		default:
			// A conflicting or invalid folder is not a valid parent to copy.
			if inherited, found := parentContent[pathkeys.Parent(folder)]; found {
				parentContent[folder] = inherited
			} else {
				parentContent[folder] = rootContent
			}
		}
		if plan.foreign {
			foreignBranches = append(foreignBranches, current.Key(folder))
		}
		plans = append(plans, plan)
	}
	return plans, complete
}

// insideAny reports whether a folder key sits under one of the branches.
func insideAny(folderKey string, branches []string) bool {
	for _, branch := range branches {
		if pathkeys.Within(folderKey, branch) {
			return true
		}
	}
	return false
}

// classify compares an existing sidecar with the intended properties.
func classify(plan folderPlan, intended sidecar.Properties, previous []sidecar.Properties, isRoot bool, recordedHash string) folderPlan {
	existing, _, err := sidecar.Parse(plan.before)
	// A project file of a newer schema is never downgraded in place.
	if err != nil && (!isRoot || errors.Is(err, sidecar.ErrUnsupportedSchema)) {
		plan.action = actionInvalid
		plan.message = "Its _.md file is not valid and was left as it is: " + err.Error()
		return plan
	}
	differences := sidecar.Delta(existing, intended)
	if err == nil && len(differences) == 0 {
		plan.action = actionKeep
		return plan
	}
	if err == nil && !isRoot && existing.ProjectID != intended.ProjectID {
		plan.action, plan.differences, plan.foreign = actionConflict, differences, true
		plan.message = "Its _.md file names another project. Nothing was changed in this branch."
		return plan
	}
	// A copy the app wrote and nobody touched since, or one that still holds
	// values the project had before, is only stale. One whose managed values
	// were edited in the folder needs a decision.
	untouched := recordedHash != "" && recordedHash == plan.beforeHash
	stale := isRoot || err != nil || untouched || len(previous) == 0 || heldBefore(existing, previous)
	if !stale {
		plan.action, plan.differences = actionConflict, differences
		plan.message = "Its project properties were changed in this folder."
		return plan
	}
	rewritten, applyError := sidecar.Apply(plan.before, intended)
	if applyError != nil {
		plan.action = actionInvalid
		plan.message = "Its _.md file cannot be rewritten safely: " + applyError.Error()
		return plan
	}
	plan.action, plan.after, plan.differences = actionRewrite, rewritten, differences
	return plan
}

// heldBefore reports whether properties are ones the project had before.
func heldBefore(existing sidecar.Properties, previous []sidecar.Properties) bool {
	for _, candidate := range previous {
		if sidecar.Equal(existing, candidate) {
			return true
		}
	}
	return false
}

// recordedHashes returns the sidecar hash last applied to each folder of a
// project, by the comparison key of the folder path.
func recordedHashes(current *session.Session, projectID string) map[string]string {
	hashes := map[string]string{}
	rows, err := current.Catalog.Query(`SELECT fo.path_key, fc.sidecar_hash FROM folder_context fc
		JOIN folders fo ON fo.id = fc.folder_id WHERE fc.project_id = ? AND fc.state IN ('current', 'pending')`, projectID)
	if err != nil {
		return hashes
	}
	defer rows.Close()
	for rows.Next() {
		var key, hash string
		if err := rows.Scan(&key, &hash); err == nil {
			hashes[key] = hash
		}
	}
	return hashes
}

func readSidecar(absolute string) ([]byte, error) {
	information, err := os.Lstat(absolute)
	if err != nil {
		return nil, err
	}
	if !information.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	if atomicfile.Dataless(information) {
		return nil, errors.New("online-only")
	}
	return os.ReadFile(absolute)
}

// executePropagation writes the planned sidecars: the root first, then the
// children in stable order, each staged, flushed, checked against the
// revision it was planned on and replaced atomically. The operation and the
// previous bytes are recorded outside the dossier first. Several files are
// never claimed to be one atomic transaction.
func (service *Service) executePropagation(current *session.Session, projectID string, plans []folderPlan, walkComplete bool) (PropagationSummary, error) {
	summary := PropagationSummary{ProjectID: projectID, Folders: len(plans), Conflicts: []FolderConflict{}, Complete: walkComplete}
	operations := journal.New(current.Local, current.Files.PreimagesDirectory())
	var steps []journal.Step
	writes := 0
	for _, plan := range plans {
		if plan.action != actionCreate && plan.action != actionRewrite {
			continue
		}
		writes++
		step := journal.Step{Action: plan.action, Destination: pathkeys.Join(plan.path, visibility.SidecarName),
			BeforeHash: plan.beforeHash, AfterHash: atomicfile.SHA256(plan.after)}
		if plan.before != nil {
			if reference, err := operations.SavePreimage(plan.before); err == nil {
				step.BackupRef = reference
			}
		}
		steps = append(steps, step)
	}
	if writes > 0 {
		operationID, err := operations.Begin(operationPropagate, current.WorkspaceID, "Update project properties",
			map[string]string{"projectId": projectID}, steps)
		if err != nil {
			return summary, err
		}
		summary.OperationID = operationID
	}

	results := make(map[string]folderResult, len(plans))
	sequence := 0
	for _, plan := range plans {
		result := folderResult{state: stateCurrent, hash: plan.beforeHash}
		absolute, _ := current.Absolute(pathkeys.Join(plan.path, visibility.SidecarName))
		switch plan.action {
		case actionKeep:
			summary.Unchanged++
		case actionCreate:
			sequence++
			err := atomicfile.WriteNew(absolute, plan.after)
			if errors.Is(err, atomicfile.ErrExists) {
				// Someone created it in the meantime: theirs stays, and the
				// next pass classifies it.
				result.state = statePending
				summary.Complete = false
				_ = operations.Mark(summary.OperationID, sequence, journal.OutcomeSkipped, "")
				break
			}
			if err != nil {
				result.state = stateMissing
				summary.Complete = false
				summary.Conflicts = append(summary.Conflicts, FolderConflict{FolderPath: plan.path, Reason: actionBlocked, Message: "Its _.md file could not be created."})
				_ = operations.Mark(summary.OperationID, sequence, journal.OutcomeFailed, "")
				break
			}
			result.hash = atomicfile.SHA256(plan.after)
			summary.Created++
			_ = operations.Mark(summary.OperationID, sequence, journal.OutcomeDone, result.hash)
		case actionRewrite:
			sequence++
			err := atomicfile.Replace(absolute, plan.after, plan.beforeHash)
			if err != nil {
				// A concurrent edit is never silently erased.
				result.state = stateConflict
				summary.Complete = false
				message := "Its _.md file could not be written."
				if errors.Is(err, atomicfile.ErrChanged) {
					message = "Its _.md file changed while the project was being saved. Nothing was overwritten."
				}
				summary.Conflicts = append(summary.Conflicts, FolderConflict{FolderPath: plan.path, Reason: actionConflict, Message: message, Differences: plan.differences})
				_ = operations.Mark(summary.OperationID, sequence, journal.OutcomeFailed, "")
				break
			}
			result.hash = atomicfile.SHA256(plan.after)
			summary.Rewritten++
			_ = operations.Mark(summary.OperationID, sequence, journal.OutcomeDone, result.hash)
		case actionConflict:
			result.state = stateConflict
			summary.Complete = false
			summary.Conflicts = append(summary.Conflicts, FolderConflict{FolderPath: plan.path, Reason: actionConflict, Message: plan.message, Differences: plan.differences})
		case actionInvalid:
			result.state = stateInvalid
			summary.Complete = false
			summary.Conflicts = append(summary.Conflicts, FolderConflict{FolderPath: plan.path, Reason: actionInvalid, Message: plan.message})
		default:
			result.state = statePending
			summary.Complete = false
			summary.Conflicts = append(summary.Conflicts, FolderConflict{FolderPath: plan.path, Reason: actionBlocked, Message: plan.message})
		}
		results[plan.path] = result
	}

	if err := service.recordContexts(current, projectID, plans, results); err != nil {
		return summary, err
	}
	if summary.OperationID != "" {
		state := journal.StateComplete
		if !summary.Complete {
			state = journal.StateFailed
		}
		_ = operations.SetState(summary.OperationID, state)
	}
	return summary, nil
}

type folderResult struct {
	state string
	hash  string
}

// recordContexts updates the folder associations and hashes of a project
// in one catalog transaction, and drops the contexts of folders that are
// no longer under it.
func (service *Service) recordContexts(current *session.Session, projectID string, plans []folderPlan, results map[string]folderResult) error {
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	var revision int
	if err := transaction.QueryRow(`SELECT revision FROM projects WHERE id = ?`, projectID).Scan(&revision); err != nil {
		return notFound(err, "This project no longer exists.")
	}
	kept := map[string]bool{}
	for _, plan := range plans {
		folderID, err := catalogrows.EnsureFolder(transaction, plan.path, current.CaseSensitive)
		if err != nil {
			return err
		}
		kept[folderID] = true
		result := results[plan.path]
		applied := revision
		if result.state != stateCurrent {
			applied = 0
		}
		if _, err := transaction.Exec(`INSERT INTO folder_context (folder_id, project_id, sidecar_hash, applied_revision, state)
			VALUES (?, ?, ?, ?, ?) ON CONFLICT (folder_id) DO UPDATE SET project_id = excluded.project_id,
			sidecar_hash = excluded.sidecar_hash, state = excluded.state,
			applied_revision = CASE WHEN excluded.state = 'current' THEN excluded.applied_revision ELSE folder_context.applied_revision END`,
			folderID, projectID, result.hash, applied, result.state); err != nil {
			return err
		}
	}
	rows, err := transaction.Query(`SELECT folder_id FROM folder_context WHERE project_id = ?`, projectID)
	if err != nil {
		return err
	}
	var stale []string
	for rows.Next() {
		var folderID string
		if err := rows.Scan(&folderID); err == nil && !kept[folderID] {
			stale = append(stale, folderID)
		}
	}
	rows.Close()
	for _, folderID := range stale {
		if _, err := transaction.Exec(`DELETE FROM folder_context WHERE folder_id = ? AND project_id = ?`, folderID, projectID); err != nil {
			return err
		}
	}
	return transaction.Commit()
}

// rewriteProject brings the sidecars of a project in line with its catalog
// record: the root first, then every eligible descendant. It is idempotent:
// repeating it on a project that already matches writes nothing.
func (service *Service) rewriteProject(current *session.Session, projectID string) (PropagationSummary, error) {
	release := service.lockProject(projectID)
	defer release()
	project, err := loadProject(current.Catalog, projectID)
	if err != nil {
		return PropagationSummary{}, err
	}
	if project.Detached || project.RootPath == "" {
		return PropagationSummary{ProjectID: projectID, Conflicts: []FolderConflict{}}, failures.New(failures.KindUnavailable,
			"The folder of \""+project.DisplayName+"\" is missing. Its properties are saved and will be written when it is found.")
	}
	if _, information, err := current.Locate(project.RootPath); err != nil || information == nil || !information.IsDir() {
		return PropagationSummary{ProjectID: projectID, Conflicts: []FolderConflict{}}, failures.New(failures.KindUnavailable,
			"The folder of \""+project.DisplayName+"\" is not available right now.")
	}
	intended := propertiesOf(project)

	rootAbsolute, _ := current.Absolute(pathkeys.Join(project.RootPath, visibility.SidecarName))
	rootBefore, readError := readSidecar(rootAbsolute)
	if readError != nil && !errors.Is(readError, fs.ErrNotExist) {
		return PropagationSummary{ProjectID: projectID, Conflicts: []FolderConflict{}}, failures.Wrap(failures.KindUnavailable,
			"The project file of \""+project.DisplayName+"\" cannot be read right now.", readError)
	}
	if newerSchema(rootBefore) {
		// Written by a newer version: neither it nor its copies are touched.
		return PropagationSummary{ProjectID: projectID, Conflicts: []FolderConflict{{FolderPath: project.RootPath, Reason: actionInvalid,
			Message: newerSchemaMessage}}}, nil
	}
	previous := service.heldBefore(current, projectID, rootBefore)
	base := rootBefore
	if base == nil {
		// A missing root file is restored from the last verified snapshot,
		// which keeps its local keys; the caller already checked for a move.
		var snapshot string
		_ = current.Catalog.QueryRow(`SELECT snapshot FROM projects WHERE id = ?`, projectID).Scan(&snapshot)
		if _, _, parseError := sidecar.Parse([]byte(snapshot)); parseError == nil {
			base = []byte(snapshot)
		}
	}
	rootAfter, err := sidecar.Apply(base, intended)
	if err != nil {
		// A malformed root stays intact; the project is not rewritten over it.
		return PropagationSummary{ProjectID: projectID, Conflicts: []FolderConflict{{FolderPath: project.RootPath, Reason: actionInvalid,
			Message: "The project file is not valid and was left as it is: " + err.Error()}}}, nil
	}
	plans, complete := planPropagation(current, project.RootPath, intended, rootAfter, previous)
	summary, err := service.executePropagation(current, projectID, plans, complete)
	if err != nil {
		return summary, err
	}
	if rootNow, verified := verifiedRoot(current, project.RootPath, intended); verified {
		_, _ = current.Catalog.Exec(`UPDATE projects SET source_hash = ? WHERE id = ?`, atomicfile.SHA256(rootNow), projectID)
		if summary.Complete {
			// The snapshot is what a stale copy is recognized by: it moves on
			// only once every folder was verified against the project, so a
			// folder that missed this pass is still stale on the next one and
			// not mistaken for one edited by hand.
			_, _ = current.Catalog.Exec(`UPDATE projects SET snapshot = ? WHERE id = ?`, string(rootNow), projectID)
		}
	}
	if summary.Created+summary.Rewritten > 0 {
		service.publisher.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: []string{project.RootPath}})
	}
	return summary, nil
}

// verifiedRoot reads the root sidecar back and reports whether it holds the
// intended properties. The bytes are the ones on disk: a file edited by hand
// in its own style is verified as it is, with the keys only it has.
func verifiedRoot(current *session.Session, rootPath string, intended sidecar.Properties) ([]byte, bool) {
	absolute, _ := current.Absolute(pathkeys.Join(rootPath, visibility.SidecarName))
	content, err := readSidecar(absolute)
	if err != nil {
		return nil, false
	}
	properties, _, err := sidecar.Parse(content)
	return content, err == nil && sidecar.Equal(properties, intended)
}

const newerSchemaMessage = "The project file was written by a newer version of Dossier and was left as it is."

// newerSchema reports whether a project file uses a schema this build does
// not know.
func newerSchema(rootContent []byte) bool {
	if rootContent == nil {
		return false
	}
	_, _, err := sidecar.Parse(rootContent)
	return errors.Is(err, sidecar.ErrUnsupportedSchema)
}

// heldBefore returns the properties a stale copy of a project may still
// hold: those of the last root every folder was verified against, and those
// of the project file as it is on disk before it is rewritten.
func (service *Service) heldBefore(current *session.Session, projectID string, rootBefore []byte) []sidecar.Properties {
	var previous []sidecar.Properties
	var snapshot string
	if err := current.Catalog.QueryRow(`SELECT snapshot FROM projects WHERE id = ?`, projectID).Scan(&snapshot); err == nil && snapshot != "" {
		if properties, _, err := sidecar.Parse([]byte(snapshot)); err == nil {
			previous = append(previous, properties)
		}
	}
	if rootBefore != nil {
		if properties, _, err := sidecar.Parse(rootBefore); err == nil {
			previous = append(previous, properties)
		}
	}
	return previous
}

// rewriteProjectsWhere rewrites the sidecars of the selected projects after
// a catalog change that their sidecars carry, such as a renamed tag.
func (service *Service) rewriteProjectsWhere(current *session.Session, condition string, arguments ...any) {
	identifiers, err := projectIDsWhere(current.Catalog, condition, arguments...)
	if err != nil {
		slog.Warn("listing the projects to rewrite", "error", err.Error())
		return
	}
	for _, projectID := range identifiers {
		if _, err := current.Catalog.Exec(`UPDATE projects SET revision = revision + 1 WHERE id = ?`, projectID); err != nil {
			continue
		}
		if _, err := service.rewriteProject(current, projectID); err != nil {
			service.noteFailure(current, projectID, err)
		}
	}
	if len(identifiers) > 0 {
		service.publisher.Publish(domain.EventCatalogChanged, domain.CatalogChangedEvent{Kind: "projects"})
	}
}

// noteFailure records a propagation that could not finish; the root
// context stays pending so the next reconciliation retries it.
func (service *Service) noteFailure(current *session.Session, projectID string, cause error) {
	_, _ = current.Catalog.Exec(`UPDATE folder_context SET state = 'pending' WHERE project_id = ? AND folder_id =
		(SELECT root_folder_id FROM projects WHERE id = ?)`, projectID, projectID)
	slog.Warn("project properties are pending", "kind", failures.KindOf(cause))
}
