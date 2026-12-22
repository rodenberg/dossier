package app

import (
	"database/sql"
	"fmt"
	"os"
	"sync"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"

	"dossier/src/features/catalog"
	"dossier/src/features/files"
	"dossier/src/features/indexing"
	"dossier/src/features/intake"
	"dossier/src/features/navigation"
	"dossier/src/features/pdfconversion"
	"dossier/src/features/search"
	"dossier/src/features/settings"
	"dossier/src/features/windowchrome"
	"dossier/src/features/workspace"
	"dossier/src/shared/applicationpaths"
	"dossier/src/shared/database"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
)

// services holds the feature services bound to the frontend and the
// components they share. Dependencies are wired here so features never
// construct each other.
type services struct {
	shutdownOnce sync.Once
	paths        applicationpaths.Paths
	home         string
	device       *sql.DB
	preferences  *preferences.DeviceStore
	bus          *eventbus.Bus
	holder       *session.Holder
	mainWindow   *application.WebviewWindow

	Workspace     *workspace.Service
	Navigation    *navigation.Service
	Search        *search.Service
	Indexing      *indexing.Service
	Catalog       *catalog.Service
	Files         *files.Service
	Intake        *intake.Service
	PDFConversion *pdfconversion.Service
	Settings      *settings.Service
	WindowChrome  *windowchrome.Service
	Application   *ApplicationService
}

func newServices() (*services, error) {
	paths, err := applicationpaths.Resolve()
	if err != nil {
		return nil, err
	}
	device, err := database.Open(paths.DeviceDatabaseFile(), database.SchemaDevice)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		device.Close()
		return nil, fmt.Errorf("locating the home folder: %w", err)
	}
	bus := eventbus.New()
	holder := session.NewHolder()
	store := preferences.NewDeviceStore(device)
	featureServices := &services{paths: paths, home: home, device: device, preferences: store, bus: bus, holder: holder}
	featureServices.Application = &ApplicationService{services: featureServices}
	featureServices.WindowChrome = windowchrome.NewService(featureServices.nativeWindow)

	featureServices.Workspace = workspace.NewService(paths, store, holder, bus, home)
	publish := featureServices.Workspace.RequestPublish

	featureServices.Catalog = catalog.NewService(holder, bus, publish)
	featureServices.Navigation = navigation.NewService(holder, store, featureServices.Catalog)
	featureServices.PDFConversion = pdfconversion.NewService(holder, bus, publish, pdfconversion.NewExtractor())
	featureServices.Intake = intake.NewService(holder, bus, publish, featureServices.Catalog, nil)
	featureServices.Indexing = indexing.NewService(holder, bus, publish, featureServices.Catalog, featureServices.Intake, featureServices.PDFConversion)
	featureServices.Intake.SetIndex(featureServices.Indexing)
	featureServices.Intake.SetDevice(store)
	featureServices.Intake.SetMediaAddress(mediaAddress)
	featureServices.PDFConversion.SetIndex(featureServices.Indexing)
	featureServices.Search = search.NewService(holder, scanProgress{featureServices.Indexing})
	featureServices.Files = files.NewService(holder, bus, publish, featureServices.Catalog, featureServices.Indexing, store)
	featureServices.Settings = settings.NewService(holder, store, bus,
		backlog{pdf: featureServices.PDFConversion, intake: featureServices.Intake}, featureServices.automationChanged, publish)

	featureServices.Workspace.SetHooks(workspace.Hooks{
		Opened:       featureServices.dossierOpened,
		Closing:      featureServices.dossierClosing,
		RulesChanged: featureServices.rulesChanged,
	})
	return featureServices, nil
}

// start runs once the application runs. The window asks for the last
// dossier itself, so it shows at once and never waits for a slow volume.
func (featureServices *services) start() error {
	return nil
}

func (featureServices *services) shutdown() {
	featureServices.shutdownOnce.Do(featureServices.stop)
}

func (featureServices *services) stop() {
	featureServices.Workspace.Shutdown()
	_ = featureServices.device.Close()
}

// nativeWindow returns the platform window once the application runs.
func (featureServices *services) nativeWindow() unsafe.Pointer {
	if featureServices.mainWindow == nil {
		return nil
	}
	return featureServices.mainWindow.NativeWindow()
}
