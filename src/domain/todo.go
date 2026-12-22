package domain

// The states of a todo.
const (
	TodoOpen    = "open"
	TodoDone    = "done"
	TodoIgnored = "ignored"
)

// Todo is an action item of a meeting.
type Todo struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Owner  string `json:"owner"`
	Status string `json:"status"`
	// New tells the list was not shown since the todo was added.
	New       bool   `json:"new"`
	CreatedAt string `json:"createdAt"`
	ClosedAt  string `json:"closedAt"`
	// MeetingID is empty when the meeting is no longer recorded.
	MeetingID      string `json:"meetingId"`
	MeetingName    string `json:"meetingName"`
	MeetingStarted string `json:"meetingStarted"`
}
