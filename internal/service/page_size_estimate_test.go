package service

import (
	"encoding/json"
	"math"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
)

// marshalPageLen mirrors the exact struct accountPage used to marshal for byte
// measurement. The estimator must neither underestimate this (or the memory
// guard weakens) nor, for wire-representable values, inflate it (or the budget
// trips earlier than the code being replaced).
func marshalPageLen(columns []model.ColumnInfo, entries []*[]interface{}) int {
	payload, err := json.Marshal(struct {
		Columns []model.ColumnInfo `json:"columns"`
		Entries []*[]interface{}   `json:"entries"`
	}{Columns: columns, Entries: entries})
	if err != nil {
		panic(err)
	}
	return len(payload)
}

func wireEntries(rows ...[]interface{}) []*[]interface{} {
	entries := make([]*[]interface{}, len(rows))
	for i := range rows {
		row := rows[i]
		entries[i] = &row
	}
	return entries
}

func TestPageJSONSizeUpperBoundNeverUnderestimatesMarshalLength(t *testing.T) {
	coverCols := []model.ColumnInfo{
		{Name: "id", Type: model.TypeInteger},
		{Name: `weird"name\`, Type: model.TypeString, Nullable: true},
		{Name: "nested", Type: model.TypeStruct, Nullable: true,
			NestedFields: []model.ColumnInfo{
				{Name: "sub", Type: model.TypeDecimal},
				{Name: "also", Type: model.TypeUnknown, Nullable: true},
			}},
	}
	values := []interface{}{
		nil,
		true, false,
		"", "plain", "quote\"", "back\\slash", "newline\n", "tab\t", "cr\r", "bell\b", "ff\f",
		"ctrl\u0001", "html<&>", "unicode 中文", "emoji 😀", "u2028 /u2029 ",
		`mixed "quotes" and <tags>&` + "\x7f",
		int64(0), int64(1), int64(-1), int64(1234567890123), int64(math.MinInt64), int64(math.MaxInt64),
		int(42), int8(-8), int16(-16), int32(-32), uint(7), uint64(math.MaxUint64),
		json.Number("123.45"),
		float64(0), float64(1.5), float64(-2.75), float64(math.MaxFloat64), float64(math.SmallestNonzeroFloat64),
		time.Date(2026, 12, 16, 10, 20, 30, 123456789, time.FixedZone("UTC+8", 8*3600)),
	}
	pages := []struct {
		name    string
		columns []model.ColumnInfo
		entries []*[]interface{}
	}{
		{name: "nil everything", columns: nil, entries: nil},
		{name: "empty slices", columns: []model.ColumnInfo{}, entries: []*[]interface{}{}},
		{name: "single value pages", columns: coverCols, entries: wireEntries([]interface{}{int64(1)})},
		{name: "all values one page", columns: coverCols, entries: wireEntries(values)},
		{name: "value per row", columns: coverCols,
			entries: func() []*[]interface{} {
				out := make([]*[]interface{}, len(values))
				for i := range values {
					row := []interface{}{values[i]}
					out[i] = &row
				}
				return out
			}()},
		{name: "nil row pointer", columns: coverCols, entries: append(wireEntries([]interface{}{"a"}), nil)},
		{name: "wide row", columns: coverCols, entries: wireEntries(values)},
	}
	for _, page := range pages {
		t.Run(page.name, func(t *testing.T) {
			exact := int64(marshalPageLen(page.columns, page.entries))
			got := pageJSONSizeUpperBound(page.columns, page.entries)
			if got < exact {
				t.Fatalf("estimate %d < exact json length %d: guard weakened", got, exact)
			}
			if got != pageJSONSizeUpperBound(page.columns, page.entries) {
				t.Fatalf("estimate not deterministic: %d then %d", got, pageJSONSizeUpperBound(page.columns, page.entries))
			}
		})
	}
}

func TestPageJSONSizeUpperBoundExactForWireRepresentedValues(t *testing.T) {
	exactValues := []interface{}{
		nil,
		true, false,
		"", "plain", "quote\"", "back\\slash", "newline\n", "tab\t", "cr\r",
		"ctrl\u0001", "html<&>", "unicode 中文", "emoji 😀", "u2028 /u2029 ",
		int64(0), int64(1), int64(-1), int64(math.MinInt64), int64(math.MaxInt64),
		int(42), uint64(math.MaxUint64), json.Number("123.45"),
	}
	coverCols := []model.ColumnInfo{
		{Name: "id", Type: model.TypeInteger},
		{Name: `weird"name\`, Type: model.TypeString, Nullable: true},
		{Name: "nested", Type: model.TypeStruct, Nullable: true,
			NestedFields: []model.ColumnInfo{{Name: "sub", Type: model.TypeDecimal}}},
	}
	pages := []struct {
		name    string
		columns []model.ColumnInfo
		entries []*[]interface{}
	}{
		{name: "nil everything", columns: nil, entries: nil},
		{name: "empty slices", columns: []model.ColumnInfo{}, entries: []*[]interface{}{}},
		{name: "exact values one page", columns: coverCols, entries: wireEntries(exactValues)},
		{name: "exact values one row each", columns: coverCols,
			entries: func() []*[]interface{} {
				out := make([]*[]interface{}, len(exactValues))
				for i := range exactValues {
					row := []interface{}{exactValues[i]}
					out[i] = &row
				}
				return out
			}()},
	}
	for _, page := range pages {
		t.Run(page.name, func(t *testing.T) {
			want := int64(marshalPageLen(page.columns, page.entries))
			if got := pageJSONSizeUpperBound(page.columns, page.entries); got != want {
				t.Fatalf("estimate = %d, want exact json length %d", got, want)
			}
		})
	}
}

func TestAccountPageByteLimitUsesDeterministicEstimator(t *testing.T) {
	columns, page := budgetFixturePage("value")
	probe := newQueryBudgetState(time.Now(), DefaultQueryBudgetLimits())
	if err := probe.accountPage(columns, page); err != nil {
		t.Fatalf("measure fixture page: %v", err)
	}
	budget := newQueryBudgetState(time.Now(), QueryBudgetLimits{
		MaxRows:     10,
		MaxBytes:    probe.bytes - 1,
		MaxDuration: time.Minute,
	})
	if err := budget.accountPage(columns, page); err != ErrQueryResultLimitExceeded {
		t.Fatalf("accountPage() error = %v, want result limit error on probe.bytes-1 budget", err)
	}
	if budget.bytes, budget.rows = 0, 0; budget.rows != 0 || budget.bytes != 0 {
		t.Fatalf("over-limit page changed counters to %d/%d", budget.rows, budget.bytes)
	}
}
