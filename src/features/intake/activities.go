package intake

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dossier/src/domain"
	"dossier/src/shared/database"
	"dossier/src/shared/pathkeys"
	"dossier/src/shared/session"
)

var (
	// digestName is "mm-dd-yyyy_hh:mm-hh:mm.md", the first and last time of a
	// digest.
	digestName = regexp.MustCompile(`^(\d{2}-\d{2}-\d{4})_(\d{2}:\d{2})-(\d{2}:\d{2})(?: \d+)?\.md$`)
	// filedDigestName is the name a digest takes in the journal.
	filedDigestName = regexp.MustCompile(`^(\d{2}:\d{2})-(\d{2}:\d{2})(?: \d+)?_activity(?: \d+)?\.md$`)
	blockHeading    = regexp.MustCompile(`^##\s+(\d{1,2}:\d{2})\s*[-–—]\s*(\d{1,2}:\d{2})\s*$`)
	listItem        = regexp.MustCompile(`^\s*(?:[-*+]|\d+\.)\s`)
)

// activity is one time block of a digest.
type activity struct {
	start, end         time.Time
	summary, workItems string
}

// clock places "hh:mm" on a day; a time before the start of the digest is
// after midnight.
func clock(day time.Time, value string, notBefore int) (time.Time, error) {
	hours, minutes, _ := strings.Cut(value, ":")
	hour, hourError := strconv.Atoi(hours)
	minute, minuteError := strconv.Atoi(minutes)
	if hourError != nil || minuteError != nil || hour > 24 || minute > 59 {
		return time.Time{}, fmt.Errorf("%q is not a time", value)
	}
	if hour*60+minute < notBefore {
		day = day.AddDate(0, 0, 1)
	}
	return time.Date(day.Year(), day.Month(), day.Day(), hour, minute, 0, 0, day.Location()), nil
}

// parseDigest splits a digest into its time blocks. The text of a block
// before its first list item is the summary, the rest its work items.
func parseDigest(day time.Time, firstTime string, content string) ([]activity, error) {
	first, err := clock(day, firstTime, 0)
	if err != nil {
		return nil, err
	}
	notBefore := first.Hour()*60 + first.Minute()
	var blocks []activity
	var summary, items []string
	flush := func() {
		if len(blocks) > 0 {
			blocks[len(blocks)-1].summary = strings.TrimSpace(strings.Join(summary, "\n"))
			blocks[len(blocks)-1].workItems = strings.TrimSpace(strings.Join(items, "\n"))
		}
		summary, items = nil, nil
	}
	for _, line := range strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n") {
		if match := blockHeading.FindStringSubmatch(line); match != nil {
			flush()
			start, startError := clock(day, match[1], notBefore)
			end, endError := clock(day, match[2], notBefore)
			if err := errors.Join(startError, endError); err != nil {
				return nil, err
			}
			if end.Before(start) {
				end = end.AddDate(0, 0, 1)
			}
			blocks = append(blocks, activity{start: start, end: end})
			continue
		}
		switch {
		case len(blocks) == 0:
		case len(items) > 0 || listItem.MatchString(line):
			items = append(items, line)
		default:
			summary = append(summary, line)
		}
	}
	flush()
	if len(blocks) == 0 {
		return nil, errors.New("it has no \"## hh:mm – hh:mm\" time blocks")
	}
	return blocks, nil
}

// saveActivities records the blocks of a digest. A block that was recorded
// before is updated when replace is set, and kept otherwise.
func (service *Service) saveActivities(current *session.Session, blocks []activity, sourcePath string, replace bool) error {
	conflict := "DO NOTHING"
	if replace {
		conflict = "DO UPDATE SET ended_at = excluded.ended_at, summary = excluded.summary, " +
			"work_items = excluded.work_items, source_path = excluded.source_path"
	}
	transaction, err := current.Catalog.Begin()
	if err != nil {
		return err
	}
	defer transaction.Rollback()
	for _, block := range blocks {
		if _, err := transaction.Exec(`INSERT INTO activities (id, started_at, ended_at, summary, work_items, source_path, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT (started_at) `+conflict,
			domain.NewIdentifier(), database.FormatTime(block.start), database.FormatTime(block.end), block.summary, block.workItems,
			sourcePath, database.FormatTime(service.now())); err != nil {
			return fmt.Errorf("saving an activity: %w", err)
		}
	}
	if err := transaction.Commit(); err != nil {
		return err
	}
	relink(current)
	return nil
}

// processActivity records a digest and moves it into the journal of its date.
func (service *Service) processActivity(current *session.Session, found arrival, content []byte) (string, runDetails, error) {
	name := pathkeys.Base(found.path)
	match := digestName.FindStringSubmatch(name)
	if match == nil {
		return "", runDetails{}, errors.New("its name is not mm-dd-yyyy_hh:mm-hh:mm.md")
	}
	day, err := time.ParseInLocation("01-02-2006", match[1], time.Local)
	if err != nil {
		return "", runDetails{}, fmt.Errorf("its date is not valid: %w", err)
	}
	blocks, err := parseDigest(day, match[2], string(content))
	if err != nil {
		return "", runDetails{}, err
	}
	details := runDetails{Summary: fmt.Sprintf("%d time blocks", len(blocks))}
	if err := service.saveActivities(current, blocks, found.path, true); err != nil {
		return "", details, err
	}
	filed, err := fileAway(current, found, dayFolder(day), match[2]+"-"+match[3]+activitySuffix, content)
	if err != nil {
		return "", details, fmt.Errorf("moving it into the journal: %w", err)
	}
	_, err = current.Catalog.Exec(`UPDATE activities SET source_path = ? WHERE source_path = ?`, filed, found.path)
	return filed, details, err
}
