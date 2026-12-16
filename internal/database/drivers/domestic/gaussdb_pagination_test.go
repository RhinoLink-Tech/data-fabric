package domestic

import (
	"errors"
	"strings"
	"testing"
)

func TestGaussDBApplyBatchPaginationStatementTerminator(t *testing.T) {
	driver := &GaussDBDriver{}
	cases := []struct {
		name   string
		sql    string
		offset int64
		want   string
	}{
		{"no terminator first page", "SELECT id FROM orders", 0,
			"SELECT id FROM orders LIMIT 100"},
		{"terminator first page", "SELECT id FROM orders;", 0,
			"SELECT id FROM orders LIMIT 100"},
		{"terminator continuation page", "  SELECT id FROM orders ;\n", 200,
			"SELECT id FROM orders LIMIT 100 OFFSET 200"},
		{"terminator then comments", "SELECT id FROM orders; -- done\n/* end */", 0,
			"SELECT id FROM orders LIMIT 100"},
		{"existing pagination with terminator", "SELECT id FROM orders LIMIT 10 OFFSET 5;", 0,
			"SELECT * FROM (SELECT id FROM orders LIMIT 10 OFFSET 5) AS batch_query LIMIT 100 OFFSET 0"},
		{"semicolon in literal", "SELECT id FROM orders WHERE note = 'a;b' AND tag = 'it''s;'", 0,
			"SELECT id FROM orders WHERE note = 'a;b' AND tag = 'it''s;' LIMIT 100"},
		{"semicolon in quoted identifier", `SELECT "a;b" FROM orders;`, 0,
			`SELECT "a;b" FROM orders LIMIT 100`},
		{"semicolon in comments", "SELECT id /* x; y */ FROM orders -- z;\nWHERE id > 1;", 0,
			"SELECT id /* x; y */ FROM orders -- z;\nWHERE id > 1 LIMIT 100"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := driver.ApplyBatchPagination(tc.sql, 100, tc.offset)
			if err != nil {
				t.Fatalf("ApplyBatchPagination(%q) error = %v", tc.sql, err)
			}
			if got != tc.want {
				t.Fatalf("ApplyBatchPagination(%q)\n got  %q\n want %q", tc.sql, got, tc.want)
			}
		})
	}
}

func TestGaussDBApplyBatchPaginationRefusesMultipleStatements(t *testing.T) {
	driver := &GaussDBDriver{}
	for _, sql := range []string{
		"SELECT id FROM orders; DELETE FROM orders",
		"SELECT id FROM orders;;",
		"SELECT 1; SELECT 2;",
	} {
		got, err := driver.ApplyBatchPagination(sql, 100, 0)
		if !errors.Is(err, errMultipleStatements) {
			t.Fatalf("ApplyBatchPagination(%q) = %q, %v; want errMultipleStatements", sql, got, err)
		}
	}
}

func TestGaussDBApplyBatchPaginationPreservesTrailingLineComment(t *testing.T) {
	driver := &GaussDBDriver{}
	for _, tc := range []struct {
		name   string
		sql    string
		offset int64
	}{
		{"first with terminator", "SELECT id FROM orders -- tail\n;", 0},
		{"continuation without terminator", "SELECT id FROM orders -- tail", 200},
		{"wrapped existing pagination", "SELECT id FROM orders LIMIT 5 OFFSET 1 -- tail\n;", 0},
		{"CR line ending", "SELECT id FROM orders -- tail\r;", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := driver.ApplyBatchPagination(tc.sql, 100, tc.offset)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, "-- tail\n") && !strings.Contains(got, "-- tail\r") {
				t.Fatalf("trailing line comment was altered: %q", got)
			}
			if !strings.Contains(got, "LIMIT 100") {
				t.Fatalf("pagination was swallowed by the trailing comment: %q", got)
			}
		})
	}
}

func TestGaussDBPaginationRejectsTrailingTokensAndUnclosedSQL(t *testing.T) {
	driver := &GaussDBDriver{}
	for _, query := range []string{
		"SELECT 1; 'extra'", `SELECT 1; "extra"`,
		"SELECT 'unterminated", "SELECT 1 /* unterminated",
	} {
		if got, err := driver.ApplyBatchPagination(query, 100, 0); err == nil {
			t.Fatalf("accepted invalid input %q: %q", query, got)
		}
	}
}
