package app

import (
	"github.com/wailsapp/wails/v3/pkg/application"

	"dossier/src/domain"
)

// Registering the events lets the binding generator emit their TypeScript
// types and lets Wails check the payload of every emitted event.
func init() {
	application.RegisterEvent[domain.WorkspaceChangedEvent](domain.EventWorkspaceChanged)
	application.RegisterEvent[domain.TreeChangedEvent](domain.EventTreeChanged)
	application.RegisterEvent[domain.CatalogChangedEvent](domain.EventCatalogChanged)
	application.RegisterEvent[domain.ReviewCountChangedEvent](domain.EventReviewCountChanged)
	application.RegisterEvent[domain.ScanProgressEvent](domain.EventScanProgress)
	application.RegisterEvent[domain.PublicationChangedEvent](domain.EventPublicationChanged)
	application.RegisterEvent[domain.SettingsChangedEvent](domain.EventSettingsChanged)
	application.RegisterEvent[domain.FilesDroppedEvent](domain.EventFilesDropped)
	application.RegisterEvent[domain.NoticeEvent](domain.EventNotice)
	application.RegisterEvent[domain.NavigateEvent](domain.EventNavigate)
	application.RegisterEvent[domain.InboxChangedEvent](domain.EventInboxChanged)
	application.RegisterEvent[domain.TodosChangedEvent](domain.EventTodosChanged)
}
