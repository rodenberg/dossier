package domain

import "github.com/google/uuid"

// NewIdentifier returns a random UUID for a new entity.
func NewIdentifier() string {
	return uuid.NewString()
}
