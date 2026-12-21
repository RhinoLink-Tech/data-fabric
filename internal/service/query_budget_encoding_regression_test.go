package service

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
)

func TestQueryBudgetMatchesJSONEncodingForArbitraryValues(t *testing.T) {
	for name, value := range map[string]interface{}{
		"invalid UTF-8": string([]byte{0xff}),
		"nested map":    map[string]interface{}{"payload": strings.Repeat("x", 200)},
		"nil bytes":     []byte(nil),
	} {
		t.Run(name, func(t *testing.T) {
			row := []interface{}{value}
			entries := []*[]interface{}{&row}
			columns := []model.ColumnInfo{{Name: "v"}}
			encoded, err := json.Marshal(struct {
				Columns []model.ColumnInfo `json:"columns"`
				Entries []*[]interface{}   `json:"entries"`
			}{columns, entries})
			if err != nil {
				t.Fatal(err)
			}
			budget := newQueryBudgetState(time.Now(), QueryBudgetLimits{MaxRows: 10, MaxBytes: int64(len(encoded)), MaxDuration: time.Minute})
			if err := budget.accountPage(columns, entries); err != nil {
				t.Fatal(err)
			}
			if budget.bytes != int64(len(encoded)) {
				t.Fatalf("counted %d bytes; JSON has %d", budget.bytes, len(encoded))
			}
			budget = newQueryBudgetState(time.Now(), QueryBudgetLimits{MaxRows: 10, MaxBytes: int64(len(encoded) - 1), MaxDuration: time.Minute})
			if err := budget.accountPage(columns, entries); err != ErrQueryResultLimitExceeded {
				t.Fatalf("expected byte-limit error, got %v", err)
			}
		})
	}
}

func TestQueryBudgetPropagatesJSONEncodingErrors(t *testing.T) {
	for _, value := range []interface{}{math.NaN(), make(chan int), json.Number("invalid")} {
		row := []interface{}{value}
		budget := newQueryBudgetState(time.Now(), DefaultQueryBudgetLimits())
		if err := budget.accountPage(nil, []*[]interface{}{&row}); err == nil {
			t.Fatalf("accepted unencodable %T", value)
		}
		if budget.rows != 0 || budget.bytes != 0 {
			t.Fatal("failed page changed budget counters")
		}
	}
}
