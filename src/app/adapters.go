package app

import (
	"dossier/src/domain"
	"os/exec"
	"runtime"

	"dossier/src/features/catalog"
	"dossier/src/features/indexing"
	"dossier/src/features/intake"
	"dossier/src/features/navigation"
	"dossier/src/features/pdfconversion"
	"dossier/src/features/settings"
	"dossier/src/features/todos"
	"dossier/src/features/workspace"
	"dossier/src/shared/session"
)

// dossierOpened starts the background work of a dossier that just became
// the open one. Interrupted writes are recovered before anything else
// resumes; after a setup, the reviewed projects are enrolled first.
func (featureServices *services) dossierOpened(current *session.Session, setup *workspace.SetupRequest) {
	featureServices.Catalog.Recover(current)
	featureServices.Files.Recover(current)
	if setup != nil {
		orgs := make([]catalog.OrgImport, 0, len(setup.Orgs))
		for _, key := range setup.Orgs {
			orgs = append(orgs, catalog.OrgImport{Key: key})
		}
		featureServices.Catalog.Adopt(current, setup.Projects, orgs)
	}
	featureServices.PDFConversion.Start(current)
	featureServices.Intake.Start(current)
	featureServices.Indexing.Start(current)
	featureServices.Todos.Schedule()
	featureServices.Sharing.Start(current)
}

// dossierClosing stops the background work of the dossier being left:
// watchers are disposed and writes finish before the databases close.
func (featureServices *services) dossierClosing(previous *session.Session) {
	featureServices.Indexing.Stop(previous)
	featureServices.Intake.Stop(previous)
	featureServices.PDFConversion.Stop(previous)
	featureServices.Todos.Stop(previous)
	featureServices.Sharing.Stop(previous)
}

// rulesChanged follows a change of the ignore rules or mapped folders.
func (featureServices *services) rulesChanged(current *session.Session) {
	featureServices.Indexing.Rescan(current)
	featureServices.Intake.Notify(current)
}

// automationChanged starts the work a switch enables.
func (featureServices *services) automationChanged(current *session.Session, key string, enabled bool) {
	if !enabled {
		return
	}
	switch key {
	case settings.AutomationPDFMarkdown:
		go featureServices.PDFConversion.Reconcile(current)
	case settings.AutomationAutoFile:
		featureServices.Intake.Notify(current)
	}
}

// scanProgress tells search whether the index is being rebuilt.
type scanProgress struct{ service *indexing.Service }

func (adapter scanProgress) Scanning() bool {
	status := adapter.service.Status()
	return status.State == indexing.StateScanning || status.Partial || status.State == indexing.StatePaused
}

// backlog counts the existing work of the automation switches.
type backlog struct {
	pdf    *pdfconversion.Service
	intake *intake.Service
}

func (adapter backlog) PDFsWithoutNote() (int, error) {
	return adapter.pdf.BacklogCount()
}

func (adapter backlog) ReviewCount() int {
	return adapter.intake.ReviewCount()
}

// mediaAddress builds the address the review preview loads a file from.
func mediaAddress(current *session.Session, relativePath string) string {
	_, information, err := current.Locate(relativePath)
	if err != nil || information == nil {
		return ""
	}
	return navigation.FileAddress(current, relativePath, information)
}

// openAddress opens a web or mail address in its default application.
func openAddress(address string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", address).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", address).Start()
	}
	return exec.Command("xdg-open", address).Start()
}

// feedSources gathers what the data feeds are made from.
type feedSources struct {
	*catalog.Service
	todos *todos.Service
}

// TodosOf returns the todos of a dossier.
func (sources feedSources) TodosOf(current *session.Session) ([]domain.Todo, error) {
	return sources.todos.TodosOf(current)
}
