// Package daybook reads one day of the journal: its meetings and the blocks
// of its activity digests.
package daybook

import (
	"time"

	"dossier/src/shared/database"
	"dossier/src/shared/failures"
	"dossier/src/shared/markdown"
	"dossier/src/shared/session"
)

const dateLayout = "2006-01-02"

// Meeting is a meeting of a day.
type Meeting struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Calendar string `json:"calendar"`
	Started  string `json:"started"`
	Ended    string `json:"ended"`
	// HTML is the text of the meeting, safe to show.
	HTML     string   `json:"html"`
	People   []string `json:"people"`
	Projects []string `json:"projects"`
	// ActionItems is "pending" while they are asked for, or "failed".
	ActionItems string `json:"actionItems"`
}

// Activity is one time block of a digest.
type Activity struct {
	ID        string `json:"id"`
	Started   string `json:"started"`
	Ended     string `json:"ended"`
	Summary   string `json:"summary"`
	WorkItems string `json:"workItems"`
}

// Day is what the journal holds of one date.
type Day struct {
	// Date is yyyy-mm-dd.
	Date       string     `json:"date"`
	Meetings   []Meeting  `json:"meetings"`
	Activities []Activity `json:"activities"`
}

// Service is bound to the frontend as Daybook.
type Service struct {
	holder *session.Holder
	// location is where days begin and end.
	location *time.Location
}

// NewService returns the daybook service.
func NewService(holder *session.Holder) *Service {
	return &Service{holder: holder, location: time.Local}
}

// Day returns the journal of a date of this Mac, given as yyyy-mm-dd.
func (service *Service) Day(date string) (Day, error) {
	day := Day{Date: date, Meetings: []Meeting{}, Activities: []Activity{}}
	current, err := service.holder.Current()
	if err != nil {
		return day, err
	}
	start, err := time.ParseInLocation(dateLayout, date, service.location)
	if err != nil {
		return day, failures.New(failures.KindInvalidInput, "Give a date as yyyy-mm-dd.")
	}
	from, to := database.FormatTime(start), database.FormatTime(start.AddDate(0, 0, 1))

	rows, err := current.Catalog.Query(`SELECT id, name, calendar, started_at, ended_at, document, action_items_state
		FROM meetings WHERE started_at >= ? AND started_at < ? ORDER BY started_at, name`, from, to)
	if err != nil {
		return day, err
	}
	for rows.Next() {
		var meeting Meeting
		var document string
		if err := rows.Scan(&meeting.ID, &meeting.Name, &meeting.Calendar, &meeting.Started, &meeting.Ended,
			&document, &meeting.ActionItems); err != nil {
			rows.Close()
			return day, err
		}
		meeting.HTML = markdown.Render([]byte(document), unlinked{}).HTML
		day.Meetings = append(day.Meetings, meeting)
	}
	rows.Close()
	// Read once the rows are closed: a database has one connection.
	for index := range day.Meetings {
		meeting := &day.Meetings[index]
		if meeting.People, err = names(current, `SELECT TRIM(p.first_name || ' ' || p.last_name) FROM meeting_people m
			JOIN people p ON p.id = m.person_id WHERE m.meeting_id = ? ORDER BY 1`, meeting.ID); err != nil {
			return day, err
		}
		if meeting.Projects, err = names(current, `SELECT p.display_name FROM meeting_projects m
			JOIN projects p ON p.id = m.project_id WHERE m.meeting_id = ? ORDER BY 1`, meeting.ID); err != nil {
			return day, err
		}
	}

	blocks, err := current.Catalog.Query(`SELECT id, started_at, ended_at, summary, work_items FROM activities
		WHERE started_at >= ? AND started_at < ? ORDER BY started_at`, from, to)
	if err != nil {
		return day, err
	}
	defer blocks.Close()
	for blocks.Next() {
		var activity Activity
		if err := blocks.Scan(&activity.ID, &activity.Started, &activity.Ended, &activity.Summary, &activity.WorkItems); err != nil {
			return day, err
		}
		day.Activities = append(day.Activities, activity)
	}
	return day, blocks.Err()
}

// ProjectMeeting is a meeting in the list of a project.
type ProjectMeeting struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Started string `json:"started"`
}

// ProjectMeetings returns the meetings of a project, the latest first: those
// linked to it, by the meeting itself or an "@tag" in its text, and those
// that carry one of its tags or its name as a tag.
func (service *Service) ProjectMeetings(projectID string) ([]ProjectMeeting, error) {
	current, err := service.holder.Current()
	if err != nil {
		return nil, err
	}
	rows, err := current.Catalog.Query(`SELECT id, name, started_at FROM meetings WHERE id IN (
			SELECT meeting_id FROM meeting_projects WHERE project_id = ?1
			UNION SELECT mt.meeting_id FROM meeting_tags mt JOIN project_tags pt ON pt.tag_id = mt.tag_id
				WHERE pt.project_id = ?1
			UNION SELECT mt.meeting_id FROM meeting_tags mt JOIN tags t ON t.id = mt.tag_id
				JOIN projects p ON LOWER(p.display_name) = LOWER(t.key) WHERE p.id = ?1)
		ORDER BY started_at DESC, name`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	meetings := []ProjectMeeting{}
	for rows.Next() {
		var meeting ProjectMeeting
		if err := rows.Scan(&meeting.ID, &meeting.Name, &meeting.Started); err != nil {
			return nil, err
		}
		meetings = append(meetings, meeting)
	}
	return meetings, rows.Err()
}

// MeetingHTML returns the text of a meeting, safe to show.
func (service *Service) MeetingHTML(meetingID string) (string, error) {
	current, err := service.holder.Current()
	if err != nil {
		return "", err
	}
	var document string
	if err := current.Catalog.QueryRow(`SELECT document FROM meetings WHERE id = ?`, meetingID).Scan(&document); err != nil {
		return "", failures.New(failures.KindNotFound, "This meeting no longer exists.")
	}
	return markdown.Render([]byte(document), unlinked{}).HTML, nil
}

func names(current *session.Session, query string, identifier string) ([]string, error) {
	rows, err := current.Catalog.Query(query, identifier)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	found := []string{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		if name != "" {
			found = append(found, name)
		}
	}
	return found, rows.Err()
}

// unlinked resolves nothing: the journal is read here, not navigated from.
type unlinked struct{}

func (unlinked) Link(string) markdown.Resolution {
	return markdown.Resolution{State: markdown.StateBroken}
}

func (unlinked) Image(string) (string, bool) { return "", false }
