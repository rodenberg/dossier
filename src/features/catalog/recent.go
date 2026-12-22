package catalog

import (
	"os"
	"time"

	"dossier/src/shared/database"
	"dossier/src/shared/pathkeys"
)

// ProjectActivity tells when something in each project last changed: its
// newest indexed file, or its folder when that is newer.
func (service *Service) ProjectActivity() (map[string]string, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	// "0" follows "/", so the range holds every path below the folder.
	rows, err := current.Catalog.Query(`SELECT p.id, r.path, COALESCE((SELECT MAX(f.mtime_ns) FROM files f
		WHERE f.path_key >= r.path_key || '/' AND f.path_key < r.path_key || '0'), 0)
		FROM projects p JOIN folders r ON r.id = p.root_folder_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	activity := map[string]string{}
	for rows.Next() {
		var identifier, path string
		var newest int64
		if err := rows.Scan(&identifier, &path, &newest); err != nil {
			return nil, err
		}
		if absolute, err := current.Absolute(pathkeys.Normalize(path)); err == nil {
			if information, err := os.Lstat(absolute); err == nil {
				newest = max(newest, information.ModTime().UnixNano())
			}
		}
		if newest > 0 {
			activity[identifier] = database.FormatTime(time.Unix(0, newest))
		}
	}
	return activity, rows.Err()
}
