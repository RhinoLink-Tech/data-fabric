package accesscheck

import "slices"

const (
	Pass            = "pass"
	UnexpectedAllow = "unexpected_allow"
	UnexpectedDeny  = "unexpected_deny"
	Mismatch        = "result_mismatch"
	Incomplete      = "uncovered"
	Environment     = "environment_error"
)

type Result struct {
	Probe
	Baseline  string `json:"baseline"`
	Candidate string `json:"candidate"`
	Change    string `json:"change"`
	// Only disclose count differences for the fixed synthetic ID query.
	BaselineRowDelta  int `json:"baseline_row_delta,omitempty"`
	CandidateRowDelta int `json:"candidate_row_delta,omitempty"`
}

type Report struct {
	Fixture        string   `json:"fixture"`
	ManifestSHA256 string   `json:"manifest_sha256"`
	BaselineImage  string   `json:"baseline_image_id,omitempty"`
	CandidateImage string   `json:"candidate_image_id,omitempty"`
	BaselineError  bool     `json:"baseline_error,omitempty"`
	CandidateError bool     `json:"candidate_error,omitempty"`
	ExitCode       int      `json:"exit_code"`
	Results        []Result `json:"results"`
}

func equal(a, b Observation) bool {
	return a.Outcome == b.Outcome && slices.Equal(a.Columns, b.Columns) && slices.Equal(a.IDs, b.IDs) && a.RowFilter == b.RowFilter
}

// classify never copies server-controlled fields to the report.
func classify(want, got Observation) string {
	if got.Outcome == "" {
		return Incomplete
	}
	if got.Outcome != Denied && got.Outcome != Allowed {
		return Environment
	}
	if equal(want, got) {
		return Pass
	}
	if got.Outcome == Denied {
		return UnexpectedDeny
	}
	if want.Outcome == Denied || len(got.IDs) > len(want.IDs) || len(got.Columns) > len(want.Columns) {
		return UnexpectedAllow
	}
	for _, v := range got.IDs {
		if !slices.Contains(want.IDs, v) {
			return UnexpectedAllow
		}
	}
	for _, v := range got.Columns {
		if !slices.Contains(want.Columns, v) {
			return UnexpectedAllow
		}
	}
	return Mismatch
}

func rowDelta(expected, actual Observation) int {
	if expected.Outcome != Allowed || actual.Outcome != Allowed || !slices.Equal(expected.Columns, actual.Columns) {
		return 0
	}
	return len(actual.IDs) - len(expected.IDs)
}

func uncertain(status string) bool { return status == Environment || status == Incomplete }

// Compare checks *both* runs against the manifest before reporting differences.
// A regression already present in the baseline still fails CI.
func Compare(plan []Check, before, after map[Probe]Observation) Report {
	report := Report{Fixture: Fixture}
	if len(plan) == 0 {
		report.ExitCode = 2
	}
	for _, c := range plan {
		a, b := before[c.Probe], after[c.Probe]
		row := Result{Probe: c.Probe, Baseline: classify(c.Baseline, a), Candidate: classify(c.Candidate, b), Change: "same"}
		row.BaselineRowDelta = rowDelta(c.Baseline, a)
		row.CandidateRowDelta = rowDelta(c.Candidate, b)
		if uncertain(row.Baseline) || uncertain(row.Candidate) {
			row.Change = "unverified"
			report.ExitCode = 2
		} else if row.Baseline != Pass || row.Candidate != Pass {
			report.ExitCode = max(report.ExitCode, 1)
			if !equal(a, b) {
				row.Change = "changed"
			}
		} else if !equal(a, b) {
			row.Change = "approved_change"
		}
		report.Results = append(report.Results, row)
	}
	return report
}
