// Package applicationpaths locates the files Dossier keeps on this computer,
// outside any dossier folder: the device preferences, the working copy of
// each dossier catalog, its search cache, journal, backups and the logs.
package applicationpaths

import (
	"fmt"
	"os"
	"path/filepath"
)

const (
	// The folder keeps its earlier name, so unpublished local changes and the
	// device preferences from before the rename are still found.
	applicationDirectoryName = "notebook"
	privateDirectoryMode     = 0o700
)

// Paths holds the absolute locations of the application files.
type Paths struct {
	Root string
	Logs string
}

// dataDirectoryVariable names another folder for the data, such as a fresh
// one to try a first launch without touching the real data.
const dataDirectoryVariable = "DOSSIER_DATA_DIRECTORY"

// Resolve returns the paths under the user configuration directory
// (~/Library/Application Support/notebook on macOS), or under the folder
// DOSSIER_DATA_DIRECTORY names, and creates the directories that must exist.
func Resolve() (Paths, error) {
	if directory := os.Getenv(dataDirectoryVariable); directory != "" {
		return ResolveAt(directory)
	}
	configurationDirectory, err := os.UserConfigDir()
	if err != nil {
		return Paths{}, fmt.Errorf("locating the configuration directory: %w", err)
	}
	return ResolveAt(filepath.Join(configurationDirectory, applicationDirectoryName))
}

// ResolveAt returns the paths under an explicit root, used by tests.
func ResolveAt(root string) (Paths, error) {
	paths := Paths{Root: root, Logs: filepath.Join(root, "logs")}
	for _, directory := range []string{root, paths.WorkspacesDirectory(), paths.Logs} {
		if err := os.MkdirAll(directory, privateDirectoryMode); err != nil {
			return Paths{}, fmt.Errorf("creating %s: %w", directory, err)
		}
	}
	return paths, nil
}

// DeviceDatabaseFile is the SQLite database of this device: preferences
// keyed by dossier, recent dossiers, window layout.
func (paths Paths) DeviceDatabaseFile() string {
	return filepath.Join(paths.Root, "device.db")
}

// WorkspacesDirectory holds one folder per dossier opened on this device.
func (paths Paths) WorkspacesDirectory() string {
	return filepath.Join(paths.Root, "workspaces")
}

// Workspace returns the local files of one dossier and creates its folders.
func (paths Paths) Workspace(identifier string) (WorkspacePaths, error) {
	workspace := WorkspacePaths{Root: filepath.Join(paths.WorkspacesDirectory(), identifier)}
	for _, directory := range []string{workspace.Root, workspace.BackupsDirectory(), workspace.PreimagesDirectory()} {
		if err := os.MkdirAll(directory, privateDirectoryMode); err != nil {
			return WorkspacePaths{}, fmt.Errorf("creating %s: %w", directory, err)
		}
	}
	return workspace, nil
}

// LogFile is the app's own log.
func (paths Paths) LogFile() string {
	return filepath.Join(paths.Logs, "dossier.log")
}

// WorkspacePaths locates the device-local files of one dossier.
type WorkspacePaths struct {
	Root string
}

// CatalogFile is the catalog of a dossier: what the user decided about it.
func (workspace WorkspacePaths) CatalogFile() string {
	return filepath.Join(workspace.Root, "dossier.db")
}

// LegacyCatalogFile is where earlier versions kept a working copy.
func (workspace WorkspacePaths) LegacyCatalogFile() string {
	return filepath.Join(workspace.Root, "catalog.db")
}

// ReadOnlyIndexFile is the throwaway content index of a read-only session.
func (workspace WorkspacePaths) ReadOnlyIndexFile() string {
	return filepath.Join(workspace.Root, "index.db")
}

// LocalFile holds what is derived or belongs to this device: scan
// staging, jobs and the operations journal.
func (workspace WorkspacePaths) LocalFile() string {
	return filepath.Join(workspace.Root, "local.db")
}

// BackupsDirectory holds the rolling catalog backups.
func (workspace WorkspacePaths) BackupsDirectory() string {
	return filepath.Join(workspace.Root, "backups")
}

// PreimagesDirectory holds the bytes of files before the app rewrote them,
// for undo and recovery.
func (workspace WorkspacePaths) PreimagesDirectory() string {
	return filepath.Join(workspace.Root, "preimages")
}

// StagingFile is where a snapshot is verified before it is published.
func (workspace WorkspacePaths) StagingFile(name string) string {
	return filepath.Join(workspace.Root, name)
}
