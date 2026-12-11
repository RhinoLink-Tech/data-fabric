package traditional

import (
	"strings"
	"testing"
)

func TestOraclePaginationMultibyteAlternativeQuotes(t *testing.T) {
	cases := []struct {
		name   string
		sql    string
		offset int64
	}{
		{"two-byte q delimiter", "SELECT q'\u00a7O'Reilly; FETCH\u00a7' AS label FROM dual", 0},
		{"three-byte nq delimiter", "SELECT nq'\u4e2dO'Reilly; OFFSET\u4e2d' AS label FROM dual;", 2},
		{"four-byte q delimiter", "SELECT q'\U0001f4a1O'Reilly; FETCH\U0001f4a1' AS label FROM dual;", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := (&OracleDriver{}).ApplyBatchPagination(tc.sql, 2, tc.offset)
			if err != nil {
				t.Fatalf("valid Oracle alternative quote was rejected: %v", err)
			}
			want := strings.TrimSuffix(tc.sql, ";")
			if tc.offset > 0 {
				want += " OFFSET 2 ROWS"
			}
			want += " FETCH FIRST 2 ROWS ONLY"
			if got != want {
				t.Fatalf("pagination = %q, want %q", got, want)
			}
		})
	}
}

func TestOraclePaginationRejectsInvalidUTF8QuoteDelimiter(t *testing.T) {
	query := "SELECT q'\xfftext\xff' FROM dual"
	if _, err := (&OracleDriver{}).ApplyBatchPagination(query, 2, 0); err == nil {
		t.Fatal("accepted an invalid UTF-8 alternative quote delimiter")
	}
}
