package app

import (
	"runtime"
	"strings"

	"github.com/wailsapp/wails/v3/pkg/application"

	"dossier/src/shared/failures"
)

// Version is the version of the application, set at build time.
var Version = "0.1.0"

// ApplicationService gives the frontend what belongs to the window and the
// application itself: version, the folder chooser, links and quitting.
type ApplicationService struct {
	services *services
}

// About describes the application.
type About struct {
	Version       string `json:"version"`
	Platform      string `json:"platform"`
	DataDirectory string `json:"dataDirectory"`
}

// About returns the version and where the local data lives.
func (service *ApplicationService) About() About {
	return About{Version: Version, Platform: runtime.GOOS, DataDirectory: service.services.paths.Root}
}

// ChooseFolder opens the native folder picker, starting at the given
// folder when it is known. An empty result means the user cancelled.
func (service *ApplicationService) ChooseFolder(title string, directory string) (string, error) {
	dialog := application.Get().Dialog.OpenFile().SetTitle(title).CanChooseFiles(false).CanChooseDirectories(true).CanCreateDirectories(true)
	if directory != "" {
		dialog = dialog.SetDirectory(directory)
	}
	if service.services.mainWindow != nil {
		dialog = dialog.AttachToWindow(service.services.mainWindow)
	}
	return dialog.PromptForSingleSelection()
}

// OpenURL opens a web or mail address in the default application, on a
// user action. Nothing else is opened this way.
func (service *ApplicationService) OpenURL(address string) error {
	lowered := strings.ToLower(address)
	if !strings.HasPrefix(lowered, "https://") && !strings.HasPrefix(lowered, "http://") && !strings.HasPrefix(lowered, "mailto:") {
		return failures.New(failures.KindInvalidInput, "Only web and mail addresses are opened.")
	}
	return openAddress(address)
}

// Quit quits the application.
func (service *ApplicationService) Quit() {
	application.Get().Quit()
}
