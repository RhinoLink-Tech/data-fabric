// Package accesscheck compares synthetic, isolated gateway reads against
// independently declared expectations. None of the observed rows are serialized.
package accesscheck

const (
	Allowed = "allowed"
	Denied  = "denied"
	Error   = "error"
)

// Probe names a single request on the disposable tenant-a orders fixture.
type Probe struct {
	Source    string `json:"source"`
	Subject   string `json:"subject"`
	Protocol  string `json:"protocol"`
	Mode      string `json:"mode,omitempty"`
	Phase     string `json:"phase"`
	Operation string `json:"operation"`
}

// Observation contains only in-memory evidence. Never attach it to a report.
type Observation struct {
	Outcome   string   `json:"outcome"`
	IDs       []int    `json:"ids"`
	Columns   []string `json:"columns"`
	RowFilter bool     `json:"row_filter"`
}
