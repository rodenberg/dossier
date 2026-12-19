package preferences

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

const storedTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// CatalogStore is the settings table of a dossier catalog: shared paths,
// automation switches and ignore rules, stored as JSON values.
type CatalogStore struct {
	database *sql.DB
}

// NewCatalogStore returns the settings of a catalog.
func NewCatalogStore(connection *sql.DB) *CatalogStore {
	return &CatalogStore{database: connection}
}

// Get returns the value of a setting and whether it is set, which tells a
// missing switch from one turned off.
func (store *CatalogStore) Get(key string) (string, bool, error) {
	var value string
	err := store.database.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("reading setting %s: %w", key, err)
	}
	return value, true, nil
}

// Set stores the value of a setting, which must be JSON.
func (store *CatalogStore) Set(key string, value string) error {
	_, err := store.database.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, time.Now().UTC().Format(storedTimeLayout))
	if err != nil {
		return fmt.Errorf("saving setting %s: %w", key, err)
	}
	return nil
}

// DeviceStore is the preferences table of this device, scoped to one
// dossier or, with an empty identifier, to every dossier.
type DeviceStore struct {
	database    *sql.DB
	workspaceID string
}

// NewDeviceStore returns the preferences that apply to every dossier.
func NewDeviceStore(connection *sql.DB) *DeviceStore {
	return &DeviceStore{database: connection}
}

// For returns the preferences of one dossier.
func (store *DeviceStore) For(workspaceID string) *DeviceStore {
	return &DeviceStore{database: store.database, workspaceID: workspaceID}
}

// Get returns the value of a preference and whether it is set.
func (store *DeviceStore) Get(key string) (string, bool, error) {
	var value string
	err := store.database.QueryRow(`SELECT value FROM preferences WHERE key = ? AND workspace_id = ?`,
		key, store.workspaceID).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("reading preference %s: %w", key, err)
	}
	return value, true, nil
}

// Set stores the value of a preference.
func (store *DeviceStore) Set(key string, value string) error {
	_, err := store.database.Exec(`INSERT INTO preferences (key, workspace_id, value, updated_at) VALUES (?, ?, ?, ?)
		ON CONFLICT (key, workspace_id) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, store.workspaceID, value, time.Now().UTC().Format(storedTimeLayout))
	if err != nil {
		return fmt.Errorf("saving preference %s: %w", key, err)
	}
	return nil
}

// Delete removes a preference.
func (store *DeviceStore) Delete(key string) error {
	_, err := store.database.Exec(`DELETE FROM preferences WHERE key = ? AND workspace_id = ?`, key, store.workspaceID)
	return err
}

// String reads a text setting stored as a JSON string.
func String(store Store, key string, fallback string) string {
	value := fallback
	JSON(store, key, &value)
	return value
}

// SetString writes a text setting as a JSON string.
func SetString(store Store, key string, value string) error {
	return SetJSON(store, key, value)
}
