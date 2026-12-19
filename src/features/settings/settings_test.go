package settings

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"dossier/src/domain"
	"dossier/src/shared/failures"
	"dossier/src/shared/preferences"
	"dossier/src/shared/session"
	"dossier/src/shared/sessiontest"
	"dossier/src/shared/visibility"
)

// fakeBacklog stands in for the features that count existing work.
type fakeBacklog struct {
	pdfsWithoutNote int
	reviewCount     int
	failure         error
}

func (backlog *fakeBacklog) PDFsWithoutNote() (int, error) {
	return backlog.pdfsWithoutNote, backlog.failure
}

func (backlog *fakeBacklog) ReviewCount() int {
	return backlog.reviewCount
}

// fixture is a temporary dossier with the settings service over it and a
// record of what the service asked the rest of the app to do.
type fixture struct {
	*sessiontest.Dossier
	service *Service
	backlog *fakeBacklog
	// automationCalls lists the switches the service announced.
	automationCalls []string
	// publishRequests lists the publications the service asked for.
	publishRequests []bool
}

func newFixture(t *testing.T, options ...sessiontest.Option) *fixture {
	t.Helper()
	dossier := &fixture{Dossier: sessiontest.New(t, options...), backlog: &fakeBacklog{}}
	dossier.service = NewService(dossier.Holder, dossier.Device, dossier.Events, dossier.backlog,
		func(current *session.Session, key string, enabled bool) {
			dossier.automationCalls = append(dossier.automationCalls, fmt.Sprintf("%s %s %v", current.WorkspaceID, key, enabled))
		},
		func(catalogMutation bool) {
			dossier.publishRequests = append(dossier.publishRequests, catalogMutation)
		})
	return dossier
}

func (dossier *fixture) mutation() domain.Mutation {
	return domain.Mutation{WorkspaceID: dossier.Session.WorkspaceID}
}

// sections lists the sections announced as changed since the last reset.
func (dossier *fixture) sections() []string {
	sections := []string{}
	for _, event := range dossier.Events.Named(domain.EventSettingsChanged) {
		sections = append(sections, event.Payload.(domain.SettingsChangedEvent).Section)
	}
	return sections
}

func assertKind(t *testing.T, label string, err error, kind failures.Kind) {
	t.Helper()
	if !failures.Is(err, kind) {
		t.Errorf("%s: got error %v, want a %s failure", label, err, kind)
	}
}

func TestAutomationSwitchesPersistAndPreviewBacklog(t *testing.T) {
	dossier := newFixture(t)

	files, err := dossier.service.Files()
	if err != nil {
		t.Fatalf("reading the settings: %v", err)
	}
	wanted := Files{Patterns: strings.Join(visibility.DefaultPatterns(), "\n"), PDFMarkdown: true, AutoFile: true, ShowInbox: false}
	if files != wanted {
		t.Errorf("the defaults are %+v, want %+v", files, wanted)
	}
	// A switch that was never set is missing, not false.
	for _, key := range []string{session.SettingPDFMarkdown, session.SettingAutoFile} {
		if _, found, err := dossier.Session.Settings.Get(key); found || err != nil {
			t.Errorf("%s is stored before anyone changed it (%v)", key, err)
		}
	}

	t.Run("switches persist in the dossier catalog", func(t *testing.T) {
		steps := []struct {
			key         string
			enabled     bool
			setting     string
			pdfMarkdown bool
			autoFile    bool
		}{
			{AutomationPDFMarkdown, false, session.SettingPDFMarkdown, false, true},
			{AutomationAutoFile, false, session.SettingAutoFile, false, false},
			{AutomationPDFMarkdown, true, session.SettingPDFMarkdown, true, false},
			{AutomationAutoFile, true, session.SettingAutoFile, true, true},
			{AutomationAutoFile, true, session.SettingAutoFile, true, true},
		}
		for _, step := range steps {
			dossier.Events.Reset()
			dossier.automationCalls, dossier.publishRequests = nil, nil
			files, err := dossier.service.SetAutomation(dossier.mutation(), step.key, step.enabled)
			if err != nil {
				t.Fatalf("setting %s to %v: %v", step.key, step.enabled, err)
			}
			if files.PDFMarkdown != step.pdfMarkdown || files.AutoFile != step.autoFile {
				t.Errorf("after setting %s to %v the switches are %+v", step.key, step.enabled, files)
			}
			if dossier.Session.PDFMarkdown() != step.pdfMarkdown || dossier.Session.AutoFile() != step.autoFile {
				t.Errorf("after setting %s to %v the dossier reads PDF notes %v and auto-file %v", step.key, step.enabled,
					dossier.Session.PDFMarkdown(), dossier.Session.AutoFile())
			}
			stored, found, err := dossier.Session.Settings.Get(step.setting)
			if err != nil || !found || stored != fmt.Sprint(step.enabled) {
				t.Errorf("%s is stored as %q (found %v, %v), want %v", step.setting, stored, found, err, step.enabled)
			}
			wantedCall := fmt.Sprintf("%s %s %v", dossier.Session.WorkspaceID, step.key, step.enabled)
			if !reflect.DeepEqual(dossier.automationCalls, []string{wantedCall}) {
				t.Errorf("the work of the switch was announced as %q, want %q", dossier.automationCalls, wantedCall)
			}
			if !reflect.DeepEqual(dossier.sections(), []string{"files"}) {
				t.Errorf("the changed sections are %q", dossier.sections())
			}
			if !reflect.DeepEqual(dossier.publishRequests, []bool{true}) {
				t.Errorf("publication was requested as %v, want one catalog publication", dossier.publishRequests)
			}
		}
		// Another service over the same dossier, as after a restart.
		reread, err := NewService(dossier.Holder, dossier.Device, dossier.Events, nil, nil, nil).Files()
		if err != nil || !reread.PDFMarkdown || !reread.AutoFile {
			t.Errorf("a new service reads %+v (%v)", reread, err)
		}
		// The switches are shared settings: they are not device preferences.
		for _, key := range []string{session.SettingPDFMarkdown, session.SettingAutoFile} {
			for _, store := range []*preferences.DeviceStore{dossier.Device, dossier.Device.For(dossier.Session.WorkspaceID)} {
				if _, found, _ := store.Get(key); found {
					t.Errorf("%s is stored on the device", key)
				}
			}
		}
	})

	t.Run("the section shows the other settings of the dossier", func(t *testing.T) {
		custom := newFixture(t,
			sessiontest.WithSetting(session.SettingIgnorePatterns, []string{"drafts", "*.bak"}),
			sessiontest.WithSetting(session.SettingShowInbox, true),
			sessiontest.WithSetting(session.SettingAutoFile, false))
		files, err := custom.service.Files()
		if err != nil {
			t.Fatalf("reading the settings: %v", err)
		}
		if files != (Files{Patterns: "drafts\n*.bak", PDFMarkdown: true, AutoFile: false, ShowInbox: true}) {
			t.Errorf("the settings are %+v", files)
		}
	})

	t.Run("turning a switch on previews the existing backlog", func(t *testing.T) {
		cases := []struct {
			name            string
			key             string
			enabled         bool
			pdfsWithoutNote int
			reviewCount     int
			backlog         int
			message         string
		}{
			{"many PDFs", AutomationPDFMarkdown, true, 14, 3, 14, "14 PDFs have no note yet and will get one."},
			{"one PDF", AutomationPDFMarkdown, true, 1, 0, 1, "1 PDF has no note yet and will get one."},
			{"a large backlog", AutomationPDFMarkdown, true, 1205, 0, 1205, "1205 PDFs have no note yet and will get one."},
			{"no PDF", AutomationPDFMarkdown, true, 0, 7, 0, ""},
			{"turning PDF notes off", AutomationPDFMarkdown, false, 14, 3, 0, ""},
			{"files waiting", AutomationAutoFile, true, 9, 3, 3, "3 files are already waiting for review and will stay there."},
			{"one file waiting", AutomationAutoFile, true, 9, 1, 1, "1 file is already waiting for review and will stay there."},
			{"nothing waiting", AutomationAutoFile, true, 9, 0, 0, ""},
			{"turning auto-file off", AutomationAutoFile, false, 9, 3, 0, ""},
		}
		before, _ := dossier.service.Files()
		dossier.Events.Reset()
		dossier.automationCalls, dossier.publishRequests = nil, nil
		for _, testCase := range cases {
			dossier.backlog.pdfsWithoutNote, dossier.backlog.reviewCount = testCase.pdfsWithoutNote, testCase.reviewCount
			preview, err := dossier.service.PreviewAutomation(testCase.key, testCase.enabled)
			if err != nil {
				t.Fatalf("%s: %v", testCase.name, err)
			}
			if preview.Backlog != testCase.backlog || preview.Message != testCase.message {
				t.Errorf("%s: the preview is %+v, want %d and %q", testCase.name, preview, testCase.backlog, testCase.message)
			}
		}
		after, _ := dossier.service.Files()
		if after != before || len(dossier.automationCalls) != 0 || len(dossier.publishRequests) != 0 || len(dossier.sections()) != 0 {
			t.Errorf("a preview changed or announced something: %+v then %+v", before, after)
		}

		counting := errors.New("the index is busy")
		dossier.backlog.failure = counting
		if _, err := dossier.service.PreviewAutomation(AutomationPDFMarkdown, true); !errors.Is(err, counting) {
			t.Errorf("a failed count gave %v, want the failure reported", err)
		}
		dossier.backlog.failure = nil

		withoutBacklog := NewService(dossier.Holder, dossier.Device, dossier.Events, nil, nil, nil)
		if preview, err := withoutBacklog.PreviewAutomation(AutomationPDFMarkdown, true); err != nil || preview != (AutomationPreview{}) {
			t.Errorf("without a backlog counter the preview is %+v (%v)", preview, err)
		}
	})

	t.Run("refusals change nothing", func(t *testing.T) {
		before, _ := dossier.service.Files()
		dossier.Events.Reset()
		dossier.automationCalls, dossier.publishRequests = nil, nil

		_, err := dossier.service.SetAutomation(dossier.mutation(), "launchRockets", true)
		assertKind(t, "an unknown switch", err, failures.KindInvalidInput)
		_, err = dossier.service.PreviewAutomation("launchRockets", true)
		assertKind(t, "previewing an unknown switch", err, failures.KindInvalidInput)
		_, err = dossier.service.SetAutomation(domain.Mutation{WorkspaceID: "previous-dossier"}, AutomationAutoFile, false)
		assertKind(t, "a request for another dossier", err, failures.KindStaleSession)

		after, _ := dossier.service.Files()
		if after != before || len(dossier.automationCalls) != 0 || len(dossier.publishRequests) != 0 || len(dossier.sections()) != 0 {
			t.Errorf("a refused change altered or announced something: %+v then %+v", before, after)
		}
	})

	t.Run("a read-only dossier keeps its switches", func(t *testing.T) {
		readOnly := newFixture(t, sessiontest.ReadOnly())
		_, err := readOnly.service.SetAutomation(readOnly.mutation(), AutomationPDFMarkdown, false)
		assertKind(t, "changing a switch", err, failures.KindReadOnly)
		files, err := readOnly.service.Files()
		if err != nil || !files.PDFMarkdown {
			t.Errorf("the read-only dossier reads %+v (%v)", files, err)
		}
		if _, found, _ := readOnly.Session.Settings.Get(session.SettingPDFMarkdown); found {
			t.Errorf("the refused change was stored")
		}
		if len(readOnly.automationCalls) != 0 || len(readOnly.publishRequests) != 0 || len(readOnly.sections()) != 0 {
			t.Errorf("the refused change was announced")
		}
		readOnly.backlog.pdfsWithoutNote = 2
		if preview, err := readOnly.service.PreviewAutomation(AutomationPDFMarkdown, true); err != nil || preview.Backlog != 2 {
			t.Errorf("previewing on a read-only dossier gave %+v (%v)", preview, err)
		}
	})

	t.Run("no dossier", func(t *testing.T) {
		closed := NewService(session.NewHolder(), dossier.Device, dossier.Events, dossier.backlog, nil, nil)
		_, err := closed.Files()
		assertKind(t, "reading the settings", err, failures.KindNoDossier)
		_, err = closed.PreviewAutomation(AutomationAutoFile, true)
		assertKind(t, "previewing a switch", err, failures.KindNoDossier)
		_, err = closed.SetAutomation(domain.Mutation{}, AutomationAutoFile, true)
		assertKind(t, "changing a switch", err, failures.KindNoDossier)
	})
}

func TestThemeIsValidatedAndRestored(t *testing.T) {
	dossier := newFixture(t)
	if appearance := dossier.service.Appearance(); appearance.Theme != ThemeSystem {
		t.Errorf("the default theme is %q, want %q", appearance.Theme, ThemeSystem)
	}

	for _, theme := range []string{ThemeDark, ThemeLight, ThemeSystem, ThemeDark} {
		dossier.Events.Reset()
		appearance, err := dossier.service.SetTheme(theme)
		if err != nil || appearance.Theme != theme || dossier.service.Appearance().Theme != theme {
			t.Errorf("selecting %q gave %+v (%v)", theme, appearance, err)
		}
		if !reflect.DeepEqual(dossier.sections(), []string{"appearance"}) {
			t.Errorf("selecting %q announced %q", theme, dossier.sections())
		}
	}

	t.Run("unknown themes are refused and the saved one stays", func(t *testing.T) {
		dossier.Events.Reset()
		for _, theme := range []string{"", "Dark", "sepia", "dark ", "system; rm -rf"} {
			appearance, err := dossier.service.SetTheme(theme)
			assertKind(t, fmt.Sprintf("selecting %q", theme), err, failures.KindInvalidInput)
			if appearance.Theme != ThemeDark || dossier.service.Appearance().Theme != ThemeDark {
				t.Errorf("after the refused %q the theme is %q, want the saved %q", theme, appearance.Theme, ThemeDark)
			}
		}
		if len(dossier.sections()) != 0 {
			t.Errorf("a refused theme was announced")
		}
	})

	t.Run("the theme belongs to the device, not to a dossier", func(t *testing.T) {
		if stored := preferences.Text(dossier.Device, themeKey, ""); stored != ThemeDark {
			t.Errorf("the device stores the theme %q", stored)
		}
		if _, found, _ := dossier.Session.Settings.Get(themeKey); found {
			t.Errorf("the theme is stored in the dossier catalog")
		}
		if count := dossier.Count(`SELECT COUNT(*) FROM settings WHERE value LIKE '%dark%'`); count != 0 {
			t.Errorf("the theme reached %d shared settings", count)
		}
		// Another dossier, or none at all, shows the same theme.
		other := sessiontest.New(t)
		other.Session.WorkspaceID = "another-dossier"
		dossier.Holder.Swap(other.Session)
		if theme := dossier.service.Appearance().Theme; theme != ThemeDark {
			t.Errorf("the theme is %q after switching dossiers", theme)
		}
		dossier.Holder.Swap(nil)
		if theme := dossier.service.Appearance().Theme; theme != ThemeDark {
			t.Errorf("the theme is %q with no dossier open", theme)
		}
		if appearance, err := dossier.service.SetTheme(ThemeLight); err != nil || appearance.Theme != ThemeLight {
			t.Errorf("selecting a theme with no dossier open gave %+v (%v)", appearance, err)
		}
		dossier.Holder.Swap(dossier.Session)
		if theme := dossier.service.Appearance().Theme; theme != ThemeLight {
			t.Errorf("the theme is %q back in the first dossier", theme)
		}
	})

	t.Run("an invalid stored value reads as the default and is kept for repair", func(t *testing.T) {
		const damaged = "sepia"
		if err := dossier.Device.Set(themeKey, damaged); err != nil {
			t.Fatalf("storing a damaged theme: %v", err)
		}
		if theme := dossier.service.Appearance().Theme; theme != ThemeSystem {
			t.Errorf("a damaged theme reads as %q, want %q", theme, ThemeSystem)
		}
		if stored, found, _ := dossier.Device.Get(themeKey); !found || stored != damaged {
			t.Errorf("reading replaced the damaged value with %q", stored)
		}
	})

	t.Run("defaults are restored in one step", func(t *testing.T) {
		if _, err := dossier.service.SetTheme(ThemeLight); err != nil {
			t.Fatalf("selecting a theme: %v", err)
		}
		dossier.Events.Reset()
		appearance, err := dossier.service.RestoreAppearanceDefaults()
		if err != nil || appearance.Theme != ThemeSystem || dossier.service.Appearance().Theme != ThemeSystem {
			t.Errorf("restoring the defaults gave %+v (%v)", appearance, err)
		}
		if !reflect.DeepEqual(dossier.sections(), []string{"appearance"}) {
			t.Errorf("restoring the defaults announced %q", dossier.sections())
		}
	})
}

func TestLayoutIsScopedToWorkspace(t *testing.T) {
	dossier := newFixture(t)
	other := sessiontest.New(t)
	other.Session.WorkspaceID = "another-dossier"
	defaults := Layout{SidebarWidth: DefaultSidebarWidth, Expanded: []string{}, LastSelection: "", SettingsSection: "general"}
	if layout := dossier.service.Layout(); !reflect.DeepEqual(layout, defaults) {
		t.Errorf("the default layout is %+v, want %+v", layout, defaults)
	}

	first := Layout{SidebarWidth: 340, Expanded: []string{"projects", "projects/Alpha"}, LastSelection: "projects/Alpha/index.md", SettingsSection: "tags"}
	if err := dossier.service.SaveLayout(first); err != nil {
		t.Fatalf("saving the layout: %v", err)
	}
	if layout := dossier.service.Layout(); !reflect.DeepEqual(layout, first) {
		t.Errorf("the saved layout reads %+v, want %+v", layout, first)
	}
	if _, err := dossier.service.SetTheme(ThemeDark); err != nil {
		t.Fatalf("selecting a theme: %v", err)
	}

	// Another dossier starts from the defaults and keeps its own layout.
	dossier.Holder.Swap(other.Session)
	if layout := dossier.service.Layout(); !reflect.DeepEqual(layout, defaults) {
		t.Errorf("the layout of the first dossier shows in the second: %+v", layout)
	}
	second := Layout{SidebarWidth: 260, Expanded: []string{"reference"}, LastSelection: "reference/Guide.md", SettingsSection: "companies"}
	if err := dossier.service.SaveLayout(second); err != nil {
		t.Fatalf("saving the layout of the second dossier: %v", err)
	}
	if layout := dossier.service.Layout(); !reflect.DeepEqual(layout, second) {
		t.Errorf("the second dossier reads %+v, want %+v", layout, second)
	}
	if theme := dossier.service.Appearance().Theme; theme != ThemeDark {
		t.Errorf("the theme is %q in the second dossier, want it shared", theme)
	}

	dossier.Holder.Swap(dossier.Session)
	if layout := dossier.service.Layout(); !reflect.DeepEqual(layout, first) {
		t.Errorf("back in the first dossier the layout is %+v, want %+v", layout, first)
	}

	t.Run("layout stays on the device", func(t *testing.T) {
		for _, key := range []string{sidebarWidthKey, expandedKey, lastSelectionKey, settingsSectionKey} {
			if _, found, _ := dossier.Session.Settings.Get(key); found {
				t.Errorf("%s is stored in the dossier catalog", key)
			}
			if _, found, _ := dossier.Device.Get(key); found {
				t.Errorf("%s is stored for every dossier instead of one", key)
			}
			if _, found, _ := dossier.Device.For(dossier.Session.WorkspaceID).Get(key); !found {
				t.Errorf("%s is not stored for the dossier", key)
			}
		}
		if count := dossier.Count(`SELECT COUNT(*) FROM settings WHERE value LIKE '%Alpha%'`); count != 0 {
			t.Errorf("the last selection reached %d shared settings", count)
		}
	})

	t.Run("the sidebar width stays within its limits", func(t *testing.T) {
		cases := []struct{ saved, read int }{
			{MinimumSidebarWidth, MinimumSidebarWidth},
			{MaximumSidebarWidth, MaximumSidebarWidth},
			{MinimumSidebarWidth - 1, MinimumSidebarWidth},
			{MaximumSidebarWidth + 1, MaximumSidebarWidth},
			{-50, MinimumSidebarWidth},
			{100000, MaximumSidebarWidth},
			{333, 333},
		}
		for _, testCase := range cases {
			layout := first
			layout.SidebarWidth = testCase.saved
			if err := dossier.service.SaveLayout(layout); err != nil {
				t.Fatalf("saving a width of %d: %v", testCase.saved, err)
			}
			if width := dossier.service.Layout().SidebarWidth; width != testCase.read {
				t.Errorf("a width of %d reads %d, want %d", testCase.saved, width, testCase.read)
			}
		}
	})

	t.Run("invalid stored values read as defaults and are kept for repair", func(t *testing.T) {
		device := dossier.Device.For(dossier.Session.WorkspaceID)
		damaged := map[string]string{sidebarWidthKey: "wide", expandedKey: "{not a list"}
		for key, value := range damaged {
			if err := device.Set(key, value); err != nil {
				t.Fatalf("storing a damaged %s: %v", key, err)
			}
		}
		layout := dossier.service.Layout()
		if layout.SidebarWidth != DefaultSidebarWidth || layout.Expanded == nil || len(layout.Expanded) != 0 {
			t.Errorf("damaged values read as %+v, want the defaults", layout)
		}
		if layout.LastSelection != first.LastSelection || layout.SettingsSection != first.SettingsSection {
			t.Errorf("a damaged value hid the valid ones: %+v", layout)
		}
		for key, value := range damaged {
			if stored, _, _ := device.Get(key); stored != value {
				t.Errorf("reading replaced the damaged %s with %q", key, stored)
			}
		}
		// A stored width outside the limits is brought back inside on read.
		if err := device.Set(sidebarWidthKey, "9000"); err != nil {
			t.Fatalf("storing a width: %v", err)
		}
		if width := dossier.service.Layout().SidebarWidth; width != MaximumSidebarWidth {
			t.Errorf("a stored width of 9000 reads %d", width)
		}
	})

	t.Run("expansion state is bounded and never null", func(t *testing.T) {
		var many []string
		for index := 0; index < maximumExpanded+25; index++ {
			many = append(many, fmt.Sprintf("projects/folder-%04d", index))
		}
		if err := dossier.service.SaveLayout(Layout{SidebarWidth: DefaultSidebarWidth, Expanded: many}); err != nil {
			t.Fatalf("saving many expanded folders: %v", err)
		}
		layout := dossier.service.Layout()
		if !reflect.DeepEqual(layout.Expanded, many[:maximumExpanded]) {
			t.Errorf("%d expanded folders are kept, want the first %d", len(layout.Expanded), maximumExpanded)
		}
		if layout.LastSelection != "" {
			t.Errorf("clearing the selection kept %q", layout.LastSelection)
		}
		if layout.SettingsSection != first.SettingsSection {
			t.Errorf("a layout without a section changed the saved one to %q", layout.SettingsSection)
		}
		if err := dossier.service.SaveLayout(Layout{SidebarWidth: DefaultSidebarWidth}); err != nil {
			t.Fatalf("saving a layout without expanded folders: %v", err)
		}
		if expanded := dossier.service.Layout().Expanded; expanded == nil || len(expanded) != 0 {
			t.Errorf("no expanded folder reads as %#v, want an empty list", expanded)
		}
	})

	t.Run("without a dossier nothing is stored", func(t *testing.T) {
		dossier.Holder.Swap(nil)
		t.Cleanup(func() { dossier.Holder.Swap(dossier.Session) })
		if err := dossier.service.SaveLayout(Layout{SidebarWidth: 250, LastSelection: "nowhere.md", SettingsSection: "appearance"}); err != nil {
			t.Errorf("saving without a dossier failed: %v", err)
		}
		if layout := dossier.service.Layout(); !reflect.DeepEqual(layout, Layout{SidebarWidth: DefaultSidebarWidth, Expanded: []string{}}) {
			t.Errorf("without a dossier the layout is %+v", layout)
		}
		for _, key := range []string{sidebarWidthKey, lastSelectionKey, settingsSectionKey} {
			if _, found, _ := dossier.Device.Get(key); found {
				t.Errorf("%s was stored without a dossier", key)
			}
		}
		dossier.Holder.Swap(other.Session)
		if layout := dossier.service.Layout(); !reflect.DeepEqual(layout, second) {
			t.Errorf("the second dossier lost its layout: %+v", layout)
		}
	})
}

func TestColorThemesAreListedValidatedAndRestored(t *testing.T) {
	dossier := newFixture(t)
	themes := dossier.service.Themes()
	if len(themes) < 4 || themes[0].Identifier != DefaultLightTheme && themes[0].Identifier != DefaultDarkTheme {
		t.Fatalf("the themes start with %+v, want the Dossier defaults first", themes[:min(2, len(themes))])
	}
	for _, theme := range themes {
		if !theme.valid() {
			t.Errorf("the bundled theme %q is not valid", theme.Identifier)
		}
	}
	if appearance := dossier.service.Appearance(); appearance.LightTheme != DefaultLightTheme || appearance.DarkTheme != DefaultDarkTheme {
		t.Errorf("the default color themes are %+v", appearance)
	}

	t.Run("a theme is kept for its own appearance", func(t *testing.T) {
		dossier.Events.Reset()
		appearance, err := dossier.service.SetColorTheme("nord")
		if err != nil || appearance.DarkTheme != "nord" || appearance.LightTheme != DefaultLightTheme {
			t.Errorf("choosing nord gave %+v (%v)", appearance, err)
		}
		appearance, err = dossier.service.SetColorTheme("paper")
		if err != nil || appearance.LightTheme != "paper" || appearance.DarkTheme != "nord" {
			t.Errorf("choosing paper gave %+v (%v)", appearance, err)
		}
		if !reflect.DeepEqual(dossier.sections(), []string{"appearance", "appearance"}) {
			t.Errorf("choosing themes announced %q", dossier.sections())
		}
	})

	t.Run("unknown themes are refused and the saved one stays", func(t *testing.T) {
		for _, identifier := range []string{"", "Nord", "sepia", "../paper", "nord;"} {
			appearance, err := dossier.service.SetColorTheme(identifier)
			assertKind(t, fmt.Sprintf("choosing %q", identifier), err, failures.KindInvalidInput)
			if appearance.DarkTheme != "nord" || appearance.LightTheme != "paper" {
				t.Errorf("after the refused %q the themes are %+v", identifier, appearance)
			}
		}
	})

	t.Run("a stored theme that no longer exists reads as the default", func(t *testing.T) {
		if err := dossier.Device.Set(darkThemeKey, "retired"); err != nil {
			t.Fatalf("storing a retired theme: %v", err)
		}
		if theme := dossier.service.Appearance().DarkTheme; theme != DefaultDarkTheme {
			t.Errorf("a retired theme reads as %q", theme)
		}
		if err := dossier.Device.Set(darkThemeKey, "paper"); err != nil {
			t.Fatalf("storing a light theme for dark: %v", err)
		}
		if theme := dossier.service.Appearance().DarkTheme; theme != DefaultDarkTheme {
			t.Errorf("a light theme stored for dark reads as %q", theme)
		}
	})

	t.Run("values that could escape their declaration are refused", func(t *testing.T) {
		for _, value := range []string{"red;}body{display:none", "url(https://example.com)", "var(--x)", "#12345g"} {
			theme := Theme{Identifier: "test", Name: "Test", Appearance: ThemeDark, Tokens: map[string]string{"--color-accent": value}}
			if theme.valid() {
				t.Errorf("the value %q was accepted", value)
			}
		}
		if (Theme{Identifier: "test", Name: "Test", Appearance: ThemeDark, Tokens: map[string]string{"--font-sans": "#ffffff"}}).valid() {
			t.Errorf("a token that is not a color was accepted")
		}
	})

	t.Run("restoring the defaults resets the color themes in one step", func(t *testing.T) {
		if _, err := dossier.service.SetColorTheme("nord"); err != nil {
			t.Fatalf("choosing nord: %v", err)
		}
		dossier.Events.Reset()
		appearance, err := dossier.service.RestoreAppearanceDefaults()
		if err != nil || appearance.LightTheme != DefaultLightTheme || appearance.DarkTheme != DefaultDarkTheme {
			t.Errorf("restoring the defaults gave %+v (%v)", appearance, err)
		}
		if !reflect.DeepEqual(dossier.sections(), []string{"appearance"}) {
			t.Errorf("restoring the defaults announced %q", dossier.sections())
		}
	})
}
