// Package sqlanalysis contains the data returned by dialect-aware SQL parsing.
package sqlanalysis

// Analysis reports security-relevant facts extracted from a parsed SQL AST.
// It intentionally contains no SQL text or literal values.
type Analysis struct {
	StatementCount    int               `json:"statement_count"`
	IsQuery           bool              `json:"is_query"`
	HasMutation       bool              `json:"has_mutation"`
	HasSelectInto     bool              `json:"has_select_into"`
	HasLocking        bool              `json:"has_locking"`
	Functions         []string          `json:"functions"`
	Tables            []TableReference  `json:"tables"`
	UnresolvedTables  bool              `json:"unresolved_tables"`
	Columns           []ColumnReference `json:"columns"`
	UnresolvedColumns bool              `json:"unresolved_columns"`
	RowSelect         *RowSelect        `json:"row_select,omitempty"`
}

// TableReference is a physical table identified by the dialect-aware parser.
// CTE names and derived-table aliases are intentionally excluded.
type TableReference struct {
	Catalog string `json:"catalog,omitempty"`
	Schema  string `json:"schema,omitempty"`
	Table   string `json:"table"`
	// Unqualified is true when SQL omitted both catalog and schema. A datasource
	// default may resolve it; otherwise policy matching must not treat missing
	// namespace as an explicitly empty namespace.
	Unqualified bool `json:"unqualified,omitempty"`
}

// ColumnReference is a column mapped to a physical table by the SQL AST.
// References that cannot be mapped safely are reported through
// Analysis.UnresolvedColumns instead of being guessed.
type ColumnReference struct {
	Catalog string `json:"catalog,omitempty"`
	Schema  string `json:"schema,omitempty"`
	Table   string `json:"table"`
	Column  string `json:"column"`
	// Unqualified is true when SQL omitted both catalog and schema from the
	// physical table name; datasource defaults may resolve it during policy checks.
	Unqualified bool `json:"unqualified,omitempty"`
}

// RowSelect describes the small, fully understood subset the gateway can
// reconstruct with mandatory predicates. No SQL fragments or values cross
// this boundary. A missing plan is never permission to run the original SQL.
type RowSelect struct {
	Columns []string `json:"columns"`
	Count   bool     `json:"count,omitempty"`
	Alias   string   `json:"alias,omitempty"`
	Equals  []string `json:"equals,omitempty"`
	Order   string   `json:"order,omitempty"`
	Desc    bool     `json:"desc,omitempty"`
}
