// Package catalog owns the companies, the tags and the projects of a
// dossier: their records in the catalog, the "_.md" sidecars that carry
// project properties into every folder, and the repair of those sidecars
// when a folder or a file changes behind the app's back.
package catalog

import (
	"database/sql"
	"errors"
	"strings"
	"sync"
	"unicode"

	"dossier/src/domain"
	"dossier/src/shared/eventbus"
	"dossier/src/shared/failures"
	"dossier/src/shared/session"
)

// DefaultTagColor is the colour of a tag created inline.
const DefaultTagColor = "#5B5BD6"

// Swatches are the six colours offered for projects, companies and tags.
var Swatches = []string{"#087565", "#4A55D9", "#9B59B6", "#C0443A", "#C8851B", "#526774"}

// Service is bound to the frontend as Catalog.
type Service struct {
	holder    *session.Holder
	publisher eventbus.Publisher
	// requestPublish schedules a snapshot after a catalog mutation.
	requestPublish func(catalogMutation bool)

	// projectLocks holds one writer lock per project.
	projectLocks sync.Map
}

// NewService returns the catalog service.
func NewService(holder *session.Holder, publisher eventbus.Publisher, requestPublish func(bool)) *Service {
	if requestPublish == nil {
		requestPublish = func(bool) {}
	}
	return &Service{holder: holder, publisher: publisher, requestPublish: requestPublish}
}

// lockProject takes the writer lock of a project and returns its release.
func (service *Service) lockProject(projectID string) func() {
	lock, _ := service.projectLocks.LoadOrStore(projectID, &sync.Mutex{})
	mutex := lock.(*sync.Mutex)
	mutex.Lock()
	return mutex.Unlock
}

func (service *Service) changed(kind string) {
	service.publisher.Publish(domain.EventCatalogChanged, domain.CatalogChangedEvent{Kind: kind})
	service.requestPublish(true)
}

// Swatches returns the colours offered in pickers.
func (service *Service) Swatches() []string {
	return Swatches
}

// assetAddress is where an icon image is served.
func assetAddress(identifier string) string {
	if identifier == "" {
		return ""
	}
	return "/dossier-asset/" + identifier
}

// initial is the letter shown on a project tile without an image.
func initial(name string) string {
	trimmed := strings.TrimSpace(name)
	// A leading "[ES-785]" is a ticket, not the name.
	if strings.HasPrefix(trimmed, "[") {
		if closing := strings.Index(trimmed, "]"); closing > 0 && closing < len(trimmed)-1 {
			trimmed = strings.TrimSpace(trimmed[closing+1:])
		}
	}
	for _, character := range trimmed {
		if unicode.IsLetter(character) || unicode.IsDigit(character) {
			return strings.ToUpper(string(character))
		}
	}
	return "?"
}

func nullable(text string) any {
	if text == "" {
		return nil
	}
	return text
}

func notFound(err error, message string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return failures.New(failures.KindNotFound, message)
	}
	return err
}

// checkRevision refuses an edit of a record that changed since it was
// loaded. A zero expected revision skips the check.
func checkRevision(mutation domain.Mutation, current int) error {
	if mutation.ExpectedRevision != 0 && mutation.ExpectedRevision != current {
		return failures.New(failures.KindRevisionConflict, "This record changed since it was loaded. Reload it and try again.")
	}
	return nil
}
