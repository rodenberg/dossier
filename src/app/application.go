// Package app owns the application lifecycle: it creates the Wails
// application, wires the feature services and opens the main window. It
// holds no business logic.
package app

import (
	"embed"
	"net/http"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"dossier/src/features/windowchrome"
	"dossier/src/shared/runtimeguard"
)

const (
	applicationName        = "Dossier"
	applicationDescription = "A local dossier over plain Markdown folders"

	mainWindowTitle     = "Dossier"
	mainWindowWidth     = 1440
	mainWindowHeight    = 900
	mainWindowMinWidth  = 800
	mainWindowMinHeight = 560
)

// Run creates the Wails application and blocks until it quits.
func Run(frontendAssets embed.FS) error {
	featureServices, err := newServices()
	if err != nil {
		return err
	}
	defer featureServices.shutdown()

	instance := application.New(application.Options{
		Name:           applicationName,
		Description:    applicationDescription,
		SingleInstance: singleInstance(featureServices),
		Services: []application.Service{
			application.NewService(&lifecycle{services: featureServices}),
			application.NewService(featureServices.Workspace),
			application.NewService(featureServices.Ask),
			application.NewService(featureServices.Agents),
			application.NewService(featureServices.Logs),
			application.NewService(featureServices.Models),
			application.NewService(featureServices.Todos),
			application.NewService(featureServices.Daybook),
			application.NewService(featureServices.Sandbox),
			application.NewService(featureServices.Tickets),
			application.NewService(featureServices.Confluence),
			application.NewService(featureServices.Navigation),
			application.NewService(featureServices.Search),
			application.NewService(featureServices.Indexing),
			application.NewService(featureServices.Catalog),
			application.NewService(featureServices.Files),
			application.NewService(featureServices.Intake),
			application.NewService(featureServices.PDFConversion),
			application.NewService(featureServices.Settings),
			application.NewService(featureServices.WindowChrome),
			application.NewService(featureServices.Application),
		},
		Assets: application.AssetOptions{
			Handler: application.AssetFileServerFS(frontendAssets),
			Middleware: func(next http.Handler) http.Handler {
				// Raw file access stays in the backend: the web view only
				// gets what these two routes serve after their checks.
				return runtimeguard.Middleware(
					featureServices.Catalog.AssetMiddleware(featureServices.Navigation.MediaMiddleware(next)))
			},
		},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: true,
		},
	})

	// The window comes back at its last size; its position is restored
	// once it is known to fit inside a screen.
	width, height := mainWindowWidth, mainWindowHeight
	bounds, restored := savedWindowBounds(featureServices.preferences)
	if restored {
		width, height = bounds.Width, bounds.Height
	}
	window := instance.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            mainWindowTitle,
		Width:            width,
		Height:           height,
		MinWidth:         mainWindowMinWidth,
		MinHeight:        mainWindowMinHeight,
		BackgroundColour: application.NewRGB(16, 26, 31),
		EnableFileDrop:   true,
		Mac: application.MacWindow{
			Backdrop: application.MacBackdropTranslucent,
			TitleBar: application.MacTitleBarHiddenInsetUnified,
		},
		URL: "/",
	})
	featureServices.mainWindow = window

	forwardEventsToFrontend(featureServices.bus, instance)
	forwardDroppedFiles(featureServices.bus, window)
	rememberWindowBounds(featureServices.preferences, window)
	window.OnWindowEvent(events.Common.WindowRuntimeReady, func(*application.WindowEvent) {
		windowchrome.LockToolbar(window.NativeWindow())
		if restored {
			restoreWindowBounds(window, bounds)
		}
	})
	instance.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) {
		featureServices.showMainWindow()
	})

	return instance.Run()
}
