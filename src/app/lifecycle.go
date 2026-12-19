package app

import (
	"context"

	"github.com/wailsapp/wails/v3/pkg/application"

	"dossier/src/shared/eventbus"
)

// lifecycle starts the background components once Wails runs and stops them
// when it quits. It exposes no method to the frontend.
type lifecycle struct {
	services *services
}

// ServiceStartup is called by Wails when the application starts.
func (component *lifecycle) ServiceStartup(context.Context, application.ServiceOptions) error {
	return component.services.start()
}

// ServiceShutdown is called by Wails when the application quits.
func (component *lifecycle) ServiceShutdown() error {
	component.services.shutdown()
	return nil
}

// forwardEventsToFrontend emits every event of the bus to the window under
// the same name.
func forwardEventsToFrontend(bus *eventbus.Bus, instance *application.App) {
	bus.SubscribeAll(func(event eventbus.Event) {
		instance.Event.Emit(event.Name, event.Payload)
	})
}

// showMainWindow brings the main window forward.
func (featureServices *services) showMainWindow() {
	window := featureServices.mainWindow
	if window == nil {
		return
	}
	window.Show()
	if window.IsMinimised() {
		window.UnMinimise()
	}
	window.Focus()
}
