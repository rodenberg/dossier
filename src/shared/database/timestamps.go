package database

import "time"

// storedTimeLayout always writes nine fractional digits, so the text of two
// times sorts the way the times do (RFC 3339 with trimmed zeros does not:
// ".1Z" sorts after ".15Z").
const storedTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// FormatTime stores times as fixed-width RFC 3339 text in UTC, which sorts
// correctly in SQL.
func FormatTime(value time.Time) string {
	return value.UTC().Format(storedTimeLayout)
}

// ParseTime reads a time written by FormatTime, or any RFC 3339 text written
// before the fixed width; malformed text gives the zero time.
func ParseTime(value string) time.Time {
	parsed, _ := time.Parse(time.RFC3339Nano, value)
	return parsed
}
