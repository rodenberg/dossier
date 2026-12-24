package intake

import (
	"strings"

	"dossier/src/shared/database"

	"dossier/src/shared/failures"
)

// Document returns the recorded text of a filed meeting or activity digest,
// by the path its history entry names. The journal folder is hidden from the
// tree, so it is read here.
func (service *Service) Document(path string) (string, error) {
	current, err := service.holder.Current()
	if err != nil {
		return "", err
	}
	var text string
	if current.Catalog.QueryRow(`SELECT document FROM meetings WHERE json_path = ?`, path).Scan(&text) == nil {
		return text, nil
	}
	rows, err := current.Catalog.Query(`SELECT started_at, ended_at, summary, work_items FROM activities
		WHERE source_path = ? ORDER BY started_at`, path)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var blocks []string
	for rows.Next() {
		var started, ended, summary, items string
		if err := rows.Scan(&started, &ended, &summary, &items); err != nil {
			return "", err
		}
		blocks = append(blocks, strings.TrimSpace("## "+localClock(started)+" – "+localClock(ended)+"\n\n"+summary+"\n\n"+items))
	}
	if len(blocks) == 0 {
		return "", failures.New(failures.KindNotFound, "There is no record of this file.")
	}
	return strings.Join(blocks, "\n\n"), rows.Err()
}

func localClock(stored string) string {
	return database.ParseTime(stored).Local().Format("15:04")
}
