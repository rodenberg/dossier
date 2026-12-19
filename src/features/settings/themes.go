package settings

import (
	"embed"
	"encoding/json"
	"io/fs"
	"regexp"
	"sort"
	"sync"
)

//go:embed themes/*.json
var bundledThemeFiles embed.FS

// Default color themes, one for each appearance.
const (
	DefaultLightTheme = "dossier-light"
	DefaultDarkTheme  = "dossier-dark"
)

// Theme is a named set of color tokens for one appearance, light or dark.
type Theme struct {
	Identifier string `json:"identifier"`
	Name       string `json:"name"`
	// Appearance is light or dark.
	Appearance string `json:"appearance"`
	// Tokens maps CSS custom properties, such as --color-accent, to colors.
	Tokens map[string]string `json:"tokens"`
}

var (
	themeIdentifierPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	themeTokenPattern      = regexp.MustCompile(`^--color-[a-z][a-z-]{0,40}$`)
	// A value is a color: a hex code or an rgb()/rgba() call, nothing that
	// could end its declaration or load anything.
	themeValuePattern = regexp.MustCompile(`^(#[0-9a-fA-F]{3,8}|rgba?\([0-9., ]{5,40}\))$`)
)

// valid reports whether a theme can be applied safely.
func (theme Theme) valid() bool {
	if !themeIdentifierPattern.MatchString(theme.Identifier) || theme.Name == "" || len(theme.Name) > 64 {
		return false
	}
	if theme.Appearance != ThemeLight && theme.Appearance != ThemeDark || len(theme.Tokens) == 0 {
		return false
	}
	for token, value := range theme.Tokens {
		if !themeTokenPattern.MatchString(token) || !themeValuePattern.MatchString(value) {
			return false
		}
	}
	return true
}

var (
	bundledThemesOnce sync.Once
	bundledThemes     []Theme
)

// loadThemes returns the bundled themes: the Dossier defaults first, then
// the others by name.
func loadThemes() []Theme {
	bundledThemesOnce.Do(func() {
		entries, err := fs.ReadDir(bundledThemeFiles, "themes")
		if err != nil {
			return
		}
		for _, entry := range entries {
			content, err := fs.ReadFile(bundledThemeFiles, "themes/"+entry.Name())
			if err != nil {
				continue
			}
			var theme Theme
			if json.Unmarshal(content, &theme) == nil && theme.valid() {
				bundledThemes = append(bundledThemes, theme)
			}
		}
		rank := func(theme Theme) int {
			if theme.Identifier == DefaultLightTheme || theme.Identifier == DefaultDarkTheme {
				return 0
			}
			return 1
		}
		sort.SliceStable(bundledThemes, func(first int, second int) bool {
			if rank(bundledThemes[first]) != rank(bundledThemes[second]) {
				return rank(bundledThemes[first]) < rank(bundledThemes[second])
			}
			return bundledThemes[first].Name < bundledThemes[second].Name
		})
	})
	return bundledThemes
}

// findTheme returns the theme with this identifier.
func findTheme(identifier string) (Theme, bool) {
	for _, theme := range loadThemes() {
		if theme.Identifier == identifier {
			return theme, true
		}
	}
	return Theme{}, false
}

// themeIdentifiers lists the identifiers of the themes of one appearance.
func themeIdentifiers(appearance string) []string {
	identifiers := []string{}
	for _, theme := range loadThemes() {
		if theme.Appearance == appearance {
			identifiers = append(identifiers, theme.Identifier)
		}
	}
	return identifiers
}
