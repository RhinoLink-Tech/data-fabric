package execution

import (
	"context"
	"testing"
)

// Sweep E7: NextBatch deep-cloned every row it returned with cloneRow, on top
// of NewSliceStream already deep-cloning the same rows at construction, so a
// materialized result was copied twice end-to-end. Each row is served exactly
// once (offset only advances; Close clears the store), so the batches are
// disjoint and NextBatch can hand out the internal row headers directly:
// mutating a returned row cannot affect any other batch. The test pins the
// allocation budget of a full construct+drain of 200x1.
func TestSliceStreamDrainsWithoutPerRowClone(t *testing.T) {
	rows := make([][]any, 200)
	for i := range rows {
		rows[i] = []any{int64(i)}
	}
	allocs := testing.AllocsPerRun(300, func() {
		stream, err := NewSliceStream([]Column{{Name: "id"}}, rows, ResultMetadata{})
		if err != nil {
			t.Fatalf("NewSliceStream() error = %v", err)
		}
		defer stream.Close()
		if _, err := stream.NextBatch(context.Background(), 200); err != nil {
			t.Fatalf("NextBatch() error = %v", err)
		}
	})
	const budget = 310 // between the double-copy (~401 = two clones/row) and single-copy (~201) paths
	if allocs > budget {
		t.Fatalf("construct+drain 200x1 = %.0f allocs/run, want <= %d: NextBatch should serve rows without cloning", allocs, budget)
	}
	t.Logf("allocs/run = %.2f (pre-fix 404, single-clone target ~201)", allocs)
}
