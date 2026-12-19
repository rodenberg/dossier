// Package preferences reads and writes typed values of the settings table.
// Each feature owns its keys, named <feature>.<setting>, and falls back to
// its default when a key is missing or unreadable.
package preferences

import (
	"encoding/json"
	"strconv"
	"sync"
)

// Store is the settings table: text keys and values.
type Store interface {
	Get(key string) (string, bool, error)
	Set(key string, value string) error
}

// Bool reads a boolean setting.
func Bool(store Store, key string, fallback bool) bool {
	value, found, err := store.Get(key)
	if err != nil || !found {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}
	return parsed
}

// Int reads an integer setting, clamped between minimum and maximum.
func Int(store Store, key string, fallback int, minimum int, maximum int) int {
	value, found, err := store.Get(key)
	if err != nil || !found {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return max(minimum, min(parsed, maximum))
}

// Text reads a text setting among allowed values; any value is allowed
// when allowed is empty.
func Text(store Store, key string, fallback string, allowed ...string) string {
	value, found, err := store.Get(key)
	if err != nil || !found {
		return fallback
	}
	if len(allowed) == 0 {
		return value
	}
	for _, candidate := range allowed {
		if candidate == value {
			return value
		}
	}
	return fallback
}

// JSON reads a setting stored as JSON into target, leaving it untouched
// when missing or unreadable.
func JSON(store Store, key string, target any) {
	value, found, err := store.Get(key)
	if err != nil || !found {
		return
	}
	_ = json.Unmarshal([]byte(value), target)
}

// SetBool writes a boolean setting.
func SetBool(store Store, key string, value bool) error {
	return store.Set(key, strconv.FormatBool(value))
}

// SetInt writes an integer setting.
func SetInt(store Store, key string, value int) error {
	return store.Set(key, strconv.Itoa(value))
}

// SetJSON writes a setting as JSON.
func SetJSON(store Store, key string, value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return store.Set(key, string(encoded))
}

// Memory is a Store in memory, for tests. Its methods are safe for
// concurrent use; reading or writing the map directly is not.
type Memory map[string]string

// memoryMutex guards every Memory store.
var memoryMutex sync.Mutex

// Get returns a value.
func (memory Memory) Get(key string) (string, bool, error) {
	memoryMutex.Lock()
	defer memoryMutex.Unlock()
	value, found := memory[key]
	return value, found, nil
}

// Set stores a value.
func (memory Memory) Set(key string, value string) error {
	memoryMutex.Lock()
	defer memoryMutex.Unlock()
	memory[key] = value
	return nil
}
