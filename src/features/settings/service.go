// Package settings owns the preferences that belong to no other feature:
// the automation switches stored in the dossier catalog, and the theme
// and window layout kept on this device. Each setting has one owner; the
// mapped folders and ignore rules belong to the workspace feature and the
// editor to the files feature.
package settings

import (
	"strings"

	"dossier/src/domain"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/failures"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
)

// Device preference keys.
const (
	themeKey      = "appearance.theme"
	lightThemeKey = "appearance.lightTheme"
	darkThemeKey  = "appearance.darkTheme"
	// The key changed when the interface was scaled down, so a width saved
	// for the larger layout does not carry over.
	sidebarWidthKey    = "layout.sidebarWidth.v2"
	expandedKey        = "layout.expanded"
	lastSelectionKey   = "layout.lastSelection"
	settingsSectionKey = "layout.settingsSection"
)

// Themes.
const (
	ThemeSystem = "system"
	ThemeLight  = "light"
	ThemeDark   = "dark"
)

// Sidebar width limits, in pixels.
const (
	DefaultSidebarWidth = 250
	MinimumSidebarWidth = 200
	MaximumSidebarWidth = 360
	maximumExpanded     = 500
)

// Automation keys.
const (
	AutomationPDFMarkdown = "pdfMarkdown"
	AutomationAutoFile    = "autoFile"
)

// Backlog counts the existing work a switch would start.
type Backlog interface {
	// PDFsWithoutNote is the number of PDFs that would get a note.
	PDFsWithoutNote() (int, error)
	// ReviewCount is the number of files waiting for a destination.
	ReviewCount() int
}

// Files are the settings of the Files and indexing section.
type Files struct {
	// Patterns is the text of the ignore field, one pattern per line.
	Patterns    string `json:"patterns"`
	PDFMarkdown bool   `json:"pdfMarkdown"`
	AutoFile    bool   `json:"autoFile"`
	ShowInbox   bool   `json:"showInbox"`
}

// AutomationPreview tells what turning a switch on would start.
type AutomationPreview struct {
	// Backlog is the number of existing files concerned.
	Backlog int    `json:"backlog"`
	Message string `json:"message"`
}

// Appearance are the settings of the Appearance section.
type Appearance struct {
	// Theme is system, light or dark.
	Theme string `json:"theme"`
	// LightTheme and DarkTheme are the color themes of each appearance:
	// switching between light and dark brings back the one chosen.
	LightTheme string `json:"lightTheme"`
	DarkTheme  string `json:"darkTheme"`
}

// Layout is the window state of this device for the open dossier.
type Layout struct {
	SidebarWidth int `json:"sidebarWidth"`
	// Expanded are the folders open in the tree.
	Expanded []string `json:"expanded"`
	// LastSelection is the path shown when the dossier was last used.
	LastSelection string `json:"lastSelection"`
	// SettingsSection is the section Settings opens on.
	SettingsSection string `json:"settingsSection"`
}

// Service is bound to the frontend as Settings.
type Service struct {
	holder    *session.Holder
	device    *preferences.DeviceStore
	publisher eventbus.Publisher
	backlog   Backlog
	// automationChanged starts the work a switch enables.
	automationChanged func(current *session.Session, key string, enabled bool)
	requestPublish    func(catalogMutation bool)
}

// NewService returns the settings service.
func NewService(holder *session.Holder, device *preferences.DeviceStore, publisher eventbus.Publisher, backlog Backlog,
	automationChanged func(*session.Session, string, bool), requestPublish func(bool)) *Service {
	if automationChanged == nil {
		automationChanged = func(*session.Session, string, bool) {}
	}
	if requestPublish == nil {
		requestPublish = func(bool) {}
	}
	return &Service{holder: holder, device: device, publisher: publisher, backlog: backlog,
		automationChanged: automationChanged, requestPublish: requestPublish}
}

// Files returns the settings of the Files and indexing section.
func (service *Service) Files() (Files, error) {
	current, err := service.holder.Current()
	if err != nil {
		return Files{}, err
	}
	return Files{
		Patterns:    strings.Join(session.LoadPatterns(current.Settings), "\n"),
		PDFMarkdown: current.PDFMarkdown(),
		AutoFile:    current.AutoFile(),
		ShowInbox:   preferences.Bool(current.Settings, session.SettingShowInbox, session.DefaultShowInbox),
	}, nil
}

// PreviewAutomation counts the existing work a switch would start, shown
// before it is turned on.
func (service *Service) PreviewAutomation(key string, enabled bool) (AutomationPreview, error) {
	if _, err := service.holder.Current(); err != nil {
		return AutomationPreview{}, err
	}
	preview := AutomationPreview{}
	if !enabled || service.backlog == nil {
		return preview, nil
	}
	switch key {
	case AutomationPDFMarkdown:
		count, err := service.backlog.PDFsWithoutNote()
		if err != nil {
			return preview, err
		}
		preview.Backlog = count
		if count > 0 {
			preview.Message = plural(count, "PDF has", "PDFs have") + " no note yet and will get one."
		}
	case AutomationAutoFile:
		preview.Backlog = service.backlog.ReviewCount()
		if preview.Backlog > 0 {
			preview.Message = plural(preview.Backlog, "file is", "files are") + " already waiting for review and will stay there."
		}
	default:
		return preview, failures.New(failures.KindInvalidInput, "Unknown automation.")
	}
	return preview, nil
}

func plural(count int, singular string, many string) string {
	if count == 1 {
		return "1 " + singular
	}
	digits := ""
	for number := count; number > 0; number /= 10 {
		digits = string(rune('0'+number%10)) + digits
	}
	return digits + " " + many
}

// SetAutomation turns an automation switch on or off.
func (service *Service) SetAutomation(mutation domain.Mutation, key string, enabled bool) (Files, error) {
	current, err := service.holder.For(mutation.WorkspaceID)
	if err != nil {
		return Files{}, err
	}
	if err := current.RequireWritable(); err != nil {
		return Files{}, err
	}
	var setting string
	switch key {
	case AutomationPDFMarkdown:
		setting = session.SettingPDFMarkdown
	case AutomationAutoFile:
		setting = session.SettingAutoFile
	default:
		return Files{}, failures.New(failures.KindInvalidInput, "Unknown automation.")
	}
	if err := preferences.SetBool(current.Settings, setting, enabled); err != nil {
		return Files{}, err
	}
	service.automationChanged(current, key, enabled)
	service.publisher.Publish(domain.EventSettingsChanged, domain.SettingsChangedEvent{Section: "files"})
	service.requestPublish(true)
	return service.Files()
}

// Appearance returns the theme and color themes of this device.
func (service *Service) Appearance() Appearance {
	return Appearance{
		Theme:      preferences.Text(service.device, themeKey, ThemeSystem, ThemeSystem, ThemeLight, ThemeDark),
		LightTheme: preferences.Text(service.device, lightThemeKey, DefaultLightTheme, themeIdentifiers(ThemeLight)...),
		DarkTheme:  preferences.Text(service.device, darkThemeKey, DefaultDarkTheme, themeIdentifiers(ThemeDark)...),
	}
}

// Themes lists the color themes, the Dossier defaults first.
func (service *Service) Themes() []Theme {
	return loadThemes()
}

// SetColorTheme selects the color theme of its appearance, applied at once.
func (service *Service) SetColorTheme(identifier string) (Appearance, error) {
	theme, found := findTheme(identifier)
	if !found {
		return service.Appearance(), failures.New(failures.KindInvalidInput, "That theme is not available.")
	}
	key := lightThemeKey
	if theme.Appearance == ThemeDark {
		key = darkThemeKey
	}
	if err := service.device.Set(key, theme.Identifier); err != nil {
		return service.Appearance(), err
	}
	service.publisher.Publish(domain.EventSettingsChanged, domain.SettingsChangedEvent{Section: "appearance"})
	return service.Appearance(), nil
}

// SetTheme selects System, Light or Dark, applied at once.
func (service *Service) SetTheme(theme string) (Appearance, error) {
	if theme != ThemeSystem && theme != ThemeLight && theme != ThemeDark {
		return service.Appearance(), failures.New(failures.KindInvalidInput, "Choose System, Light or Dark.")
	}
	if err := service.device.Set(themeKey, theme); err != nil {
		return service.Appearance(), err
	}
	service.publisher.Publish(domain.EventSettingsChanged, domain.SettingsChangedEvent{Section: "appearance"})
	return service.Appearance(), nil
}

// RestoreAppearanceDefaults puts the section back to its defaults: the
// system appearance and the Dossier color themes.
func (service *Service) RestoreAppearanceDefaults() (Appearance, error) {
	for key, identifier := range map[string]string{lightThemeKey: DefaultLightTheme, darkThemeKey: DefaultDarkTheme} {
		if err := service.device.Set(key, identifier); err != nil {
			return service.Appearance(), err
		}
	}
	// SetTheme announces the change once for the whole section.
	return service.SetTheme(ThemeSystem)
}

// Layout returns the window layout of this device for the open dossier.
func (service *Service) Layout() Layout {
	layout := Layout{SidebarWidth: DefaultSidebarWidth, Expanded: []string{}}
	current := service.holder.Peek()
	if current == nil {
		return layout
	}
	device := service.device.For(current.WorkspaceID)
	layout.SidebarWidth = preferences.Int(device, sidebarWidthKey, DefaultSidebarWidth, MinimumSidebarWidth, MaximumSidebarWidth)
	preferences.JSON(device, expandedKey, &layout.Expanded)
	layout.LastSelection = preferences.Text(device, lastSelectionKey, "")
	layout.SettingsSection = preferences.Text(device, settingsSectionKey, "general")
	if layout.Expanded == nil {
		layout.Expanded = []string{}
	}
	return layout
}

// SaveLayout stores the window layout of this device for the open
// dossier. Values are validated; an invalid one keeps the saved value.
func (service *Service) SaveLayout(layout Layout) error {
	current := service.holder.Peek()
	if current == nil {
		return nil
	}
	device := service.device.For(current.WorkspaceID)
	width := max(MinimumSidebarWidth, min(layout.SidebarWidth, MaximumSidebarWidth))
	if err := preferences.SetInt(device, sidebarWidthKey, width); err != nil {
		return err
	}
	expanded := layout.Expanded
	if len(expanded) > maximumExpanded {
		expanded = expanded[:maximumExpanded]
	}
	if expanded == nil {
		expanded = []string{}
	}
	if err := preferences.SetJSON(device, expandedKey, expanded); err != nil {
		return err
	}
	if err := device.Set(lastSelectionKey, layout.LastSelection); err != nil {
		return err
	}
	if layout.SettingsSection != "" {
		return device.Set(settingsSectionKey, layout.SettingsSection)
	}
	return nil
}
