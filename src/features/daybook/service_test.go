package daybook

import (
	"testing"
	"time"

	"dossier/src/shared/sessiontest"
)

func TestADayHoldsItsMeetingsAndActivities(t *testing.T) {
	dossier := sessiontest.New(t)
	service := NewService(dossier.Holder)
	service.location = time.FixedZone("central", -6*3600)
	for _, statement := range []string{
		// 22:00 on the 1st, local time.
		`INSERT INTO meetings (id, name, started_at, document, json_path, markdown_path, created_at)
			VALUES ('1', 'Late', '2026-12-02T04:00:00.000000000Z', 'talk', 'a', 'b', '')`,
		`INSERT INTO activities (id, started_at, ended_at, source_path, created_at)
			VALUES ('2', '2026-12-02T15:00:00.000000000Z', '', 'a', '')`,
	} {
		if _, err := dossier.Session.Catalog.Exec(statement); err != nil {
			t.Fatal(err)
		}
	}
	first, err := service.Day("2026-12-01")
	if err != nil || len(first.Meetings) != 1 || len(first.Activities) != 0 {
		t.Fatal(first, err)
	}
	second, err := service.Day("2026-12-02")
	if err != nil || len(second.Meetings) != 0 || len(second.Activities) != 1 {
		t.Fatal(second, err)
	}
}
