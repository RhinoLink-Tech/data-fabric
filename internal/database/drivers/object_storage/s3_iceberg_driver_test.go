package object_storage

import (
	"context"
	"errors"
	"testing"
)

func TestS3IcebergQueryTableDoesNotReportEmptySuccess(t *testing.T) {
	driver := &S3IcebergDriver{}

	for _, tc := range []struct {
		name       string
		snapshotID int64
	}{
		{name: "zero snapshot ID", snapshotID: 0},
		{name: "nonzero snapshot ID", snapshotID: 4242},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, err := driver.QueryTable(context.Background(), "warehouse/events", tc.snapshotID)
			if !errors.Is(err, ErrS3IcebergSnapshotQueryUnsupported) {
				t.Fatalf("QueryTable(snapshot %d) err = %v, want ErrS3IcebergSnapshotQueryUnsupported", tc.snapshotID, err)
			}
			if result != nil {
				t.Fatalf("QueryTable(snapshot %d) result = %+v, want nil", tc.snapshotID, result)
			}
		})
	}
}
