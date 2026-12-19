//go:build production

package app

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// singleInstance has a second launch show the window already open, then quit.
// Two instances over the same data would each run the same queue. One
// over another data directory is a separate application.
func singleInstance(featureServices *services) *application.SingleInstanceOptions {
	root := sha256.Sum256([]byte(filepath.Clean(featureServices.paths.Root)))
	return &application.SingleInstanceOptions{
		UniqueID: "dossier_" + hex.EncodeToString(root[:8]),
		OnSecondInstanceLaunch: func(application.SecondInstanceData) {
			window := featureServices.mainWindow
			if window == nil {
				return
			}
			window.Show()
			if window.IsMinimised() {
				window.UnMinimise()
			}
			window.Focus()
		},
	}
}
