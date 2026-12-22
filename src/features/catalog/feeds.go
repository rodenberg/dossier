package catalog

import (
	"dossier/src/domain"
	"dossier/src/shared/session"
)

// EntitiesOf returns every entity of a dossier, for the data feeds.
//
//wails:ignore
func (service *Service) EntitiesOf(current *session.Session) ([]domain.Entity, error) {
	return listEntities(current.Catalog)
}

// TagsOf returns every tag of a dossier, for the data feeds.
//
//wails:ignore
func (service *Service) TagsOf(current *session.Session) ([]domain.Tag, error) {
	return listTags(current.Catalog)
}
