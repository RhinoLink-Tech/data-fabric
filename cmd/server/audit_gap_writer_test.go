package main

import (
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
)

func TestAuditGapWriterPersistsAfterAsyncDrain(t *testing.T) {
	_, db, _ := newAuditTestRouter(t, true)
	writer, err := auditlog.NewStore(db, "", 30)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TRIGGER deny_events BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT,'offline'); END").Error; err != nil {
		t.Fatal(err)
	}
	func() {
		// No periodic flush in this test. The worker must drain before
		// shutdown saves the final write failure to the metadata database.
		stop := startAuditGapWriter(writer, time.Hour)
		defer stop()
		recorder := auditlog.NewAsyncRecorder(writer, 1)
		defer recorder.Close()
		if err := recorder.Record(t.Context(), auditlog.Event{Transport: "rest"}); err != nil {
			t.Fatal(err)
		}
	}()
	reader, err := auditlog.NewStore(db, "", 30)
	if err != nil {
		t.Fatal(err)
	}
	page, err := reader.ListGaps(t.Context())
	if err != nil || len(page.Gaps) != 1 || page.Gaps[0].FailedWrites != 1 || page.Gaps[0].RecoveredAt != nil {
		t.Fatalf("shutdown lost final observation: %+v err=%v", page, err)
	}
}
