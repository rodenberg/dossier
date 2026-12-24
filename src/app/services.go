package app

import (
	"database/sql"
	"dossier/src/domain"
	"dossier/src/shared/pathkeys"
	"fmt"
	"os"
	"sync"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"

	"dossier/src/features/agents"
	"dossier/src/features/ask"
	"dossier/src/features/catalog"
	"dossier/src/features/confluence"
	"dossier/src/features/daybook"
	"dossier/src/features/feeds"
	"dossier/src/features/files"
	"dossier/src/features/indexing"
	"dossier/src/features/intake"
	"dossier/src/features/logs"
	"dossier/src/features/models"
	"dossier/src/features/navigation"
	"dossier/src/features/pdfconversion"
	"dossier/src/features/sandbox"
	"dossier/src/features/search"
	"dossier/src/features/settings"
	"dossier/src/features/sharing"
	"dossier/src/features/tickets"
	"dossier/src/features/todos"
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

	Agents        *agents.Service
	Logs          *logs.Service
	Models        *models.Service
	Sandbox       *sandbox.Service
	Ask           *ask.Service
	Tickets       *tickets.Service
	Confluence    *confluence.Service
	Workspace     *workspace.Service
	Navigation    *navigation.Service
	Search        *search.Service
	Indexing      *indexing.Service
	Catalog       *catalog.Service
	Todos         *todos.Service
	Daybook       *daybook.Service
	Feeds         *feeds.Service
	Sharing       *sharing.Service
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
	featureServices.Todos = todos.NewService(holder, store, bus, publish)
	featureServices.Daybook = daybook.NewService(holder)
	featureServices.Feeds = feeds.NewService(holder, feedSources{featureServices.Catalog, featureServices.Todos})
	bus.Subscribe(domain.EventCatalogChanged, func(eventbus.Event) { featureServices.Feeds.Schedule() })
	bus.Subscribe(domain.EventTodosChanged, func(eventbus.Event) { featureServices.Feeds.Schedule() })
	// A filed meeting waits for its action items.
	bus.Subscribe(domain.EventInboxChanged, func(eventbus.Event) { featureServices.Todos.Schedule() })
	featureServices.Navigation = navigation.NewService(holder, store, featureServices.Catalog)
	featureServices.PDFConversion = pdfconversion.NewService(holder, bus, publish, pdfconversion.NewExtractor())
	featureServices.Intake = intake.NewService(holder, bus, publish, featureServices.Catalog, nil)
	featureServices.Sandbox = sandbox.NewService(holder)
	featureServices.Sharing = sharing.NewService(holder, map[string]sharing.Part{
		"todos": featureServices.Todos, "inboxHistory": featureServices.Intake, "rootFolders": featureServices.Sandbox})
	featureServices.Sandbox.SetShared(featureServices.Sharing.Peers)
	// What changed here is written before the records of another Mac come in;
	// that Mac writes the feeds of its own changes.
	featureServices.Sharing.OnMerge(featureServices.Feeds.Export, featureServices.Feeds.Absorb)
	bus.Subscribe(domain.EventTodosChanged, func(eventbus.Event) { featureServices.Sharing.Schedule() })
	bus.Subscribe(domain.EventInboxChanged, func(eventbus.Event) { featureServices.Sharing.Schedule() })
	featureServices.Indexing = indexing.NewService(holder, bus, publish, featureServices.Catalog, featureServices.Intake, featureServices.PDFConversion)
	featureServices.Indexing.SetDevice(store)
	featureServices.Indexing.SetExporter(featureServices.Feeds)
	featureServices.Intake.SetIndex(featureServices.Indexing)
	featureServices.Intake.SetDevice(store)
	featureServices.Intake.SetRecords(featureServices.Catalog)
	featureServices.Intake.SetMediaAddress(mediaAddress)
	featureServices.PDFConversion.SetIndex(featureServices.Indexing)
	featureServices.Search = search.NewService(holder, scanProgress{featureServices.Indexing})
	featureServices.Ask = ask.NewService(holder, store)
	featureServices.Ask.OnCreated(func(current *session.Session, paths []string) {
		featureServices.Indexing.Changed(current, paths)
		folders := []string{}
		for _, path := range paths {
			folders = append(folders, pathkeys.Parent(path), pathkeys.Parent(pathkeys.Parent(path)))
		}
		bus.Publish(domain.EventTreeChanged, domain.TreeChangedEvent{Folders: folders})
	})
	featureServices.Agents = agents.NewService(holder)
	featureServices.Tickets = tickets.NewService(holder, featureServices.Catalog)
	featureServices.Confluence = confluence.NewService(holder, tickets.Keychain("app.dossier.confluence"))
	featureServices.Files = files.NewService(holder, bus, publish, featureServices.Catalog, featureServices.Indexing, store)
	featureServices.Logs = logs.NewService(holder)
	featureServices.Models = models.NewService(holder, store)
	featureServices.Indexing.SetHousekeeper(featureServices.Sandbox)
	featureServices.Files.SetRoot(featureServices.Sandbox)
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
