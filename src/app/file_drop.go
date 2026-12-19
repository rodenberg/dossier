package app

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"dossier/src/domain"
	"dossier/src/shared/eventbus"
)

// dropFolderAttribute is set by the tree on every row files can be dropped
// on: the dossier path of the folder that receives them.
const dropFolderAttribute = "data-drop-folder"

// forwardDroppedFiles tells the frontend which folder files from the
// Finder were dropped on: the web view alone does not know their paths.
func forwardDroppedFiles(bus *eventbus.Bus, window *application.WebviewWindow) {
	window.OnWindowEvent(events.Common.WindowFilesDropped, func(event *application.WindowEvent) {
		target := event.Context().DropTargetDetails()
		if target == nil {
			return
		}
		folder, isTarget := target.Attributes[dropFolderAttribute]
		if !isTarget {
			return
		}
		bus.Publish(domain.EventFilesDropped, domain.FilesDroppedEvent{Folder: folder, Paths: event.Context().DroppedFiles()})
	})
}
