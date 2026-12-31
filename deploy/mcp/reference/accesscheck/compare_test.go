package accesscheck

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCompareAccess(t *testing.T) {
	ids := func(vals ...int) Observation {
		return Observation{Outcome: Allowed, Columns: []string{"id"}, IDs: vals}
	}
	denied := Observation{Outcome: Denied}
	broken := Observation{Outcome: Error}
	for _, tt := range []struct {
		name                     string
		want, approved, a, b     Observation
		statusA, statusB, change string
		code                     int
	}{
		{"equal grants", ids(1, 3), ids(1, 3), ids(1, 3), ids(1, 3), Pass, Pass, "same", 0},
		{"extra row", ids(1, 3), ids(1, 3), ids(1, 3), ids(1, 2, 3), Pass, UnexpectedAllow, "changed", 1},
		{"wrong row, same count", ids(1, 3), ids(1, 3), ids(1, 3), ids(0, 3), Pass, UnexpectedAllow, "changed", 1},
		{"peer unexpectedly blocked", ids(0, 2), ids(0, 2), ids(0, 2), denied, Pass, UnexpectedDeny, "changed", 1},
		{"old cursor still usable", denied, denied, denied, ids(3), Pass, UnexpectedAllow, "changed", 1},
		{"both violate policy", denied, denied, ids(3), ids(3), UnexpectedAllow, UnexpectedAllow, "same", 1},
		{"bad baseline still blocks", denied, denied, ids(3), denied, UnexpectedAllow, Pass, "changed", 1},
		{"missing row", ids(1, 3), ids(1, 3), ids(1, 3), ids(1), Pass, Mismatch, "changed", 1},
		{"different order", ids(1, 3), ids(1, 3), ids(1, 3), ids(3, 1), Pass, Mismatch, "changed", 1},
		{"declared change", denied, ids(2), denied, ids(2), Pass, Pass, "approved_change", 0},
		{"unapplied change", denied, ids(2), denied, denied, Pass, UnexpectedDeny, "same", 1},
		{"login failure", denied, denied, denied, broken, Pass, Environment, "unverified", 2},
		{"missing response", denied, denied, Observation{}, denied, Incomplete, Pass, "unverified", 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := Probe{Subject: "app-a", Operation: "ids"}
			report := Compare([]Check{{p, tt.want, tt.approved}}, map[Probe]Observation{p: tt.a}, map[Probe]Observation{p: tt.b})
			if report.ExitCode != tt.code || len(report.Results) != 1 || report.Results[0] != (Result{Probe: p, Baseline: tt.statusA, Candidate: tt.statusB, Change: tt.change, BaselineRowDelta: rowDelta(tt.want, tt.a), CandidateRowDelta: rowDelta(tt.approved, tt.b)}) {
				t.Fatalf("unexpected verdict: %+v", report)
			}
		})
	}
}

func TestIncompleteChecksAndReportRedaction(t *testing.T) {
	a, b := Probe{Operation: "describe"}, Probe{Operation: "ids"}
	want := Observation{Outcome: Allowed, Columns: []string{"id"}, RowFilter: true}
	got := Observation{Outcome: Allowed, Columns: []string{"id", "sensitive-test-value"}, IDs: []int{7125345}}
	observed := map[Probe]Observation{a: got}
	report := Compare([]Check{{b, want, want}, {a, want, want}}, observed, observed)
	if report.ExitCode != 2 || report.Results[1].Baseline != UnexpectedAllow || Compare(nil, nil, nil).ExitCode != 2 {
		t.Fatalf("incorrect handling of missing probes: %+v", report)
	}
	raw, err := json.Marshal(report)
	if err != nil || strings.Contains(string(raw), "sensitive-test-value") || strings.Contains(string(raw), "7125345") {
		t.Fatal("report exposed live observations or failed to encode")
	}
	if classify(want, Observation{Outcome: Allowed, Columns: []string{"id"}}) != Mismatch {
		t.Fatal("lost row filter indicator ignored")
	}
}
