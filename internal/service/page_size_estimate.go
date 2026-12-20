package service

import (
	"encoding/json"
	"time"
	"unicode/utf8"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
)

// pageJSONSizeUpperBound returns a byte length that is always >= the JSON that
// json.Marshal produces for the {columns, entries} page accountPage used to
// serialize only to measure it. It walks the wire-encoded values (encodeFetchRow
// output) directly, so it costs no allocation; for the value types that actually
// flow from drivers — nil, bool, integers, strings, json.Number — it is exact
// (it mirrors json.Marshal's HTML-safe escaping), and float64/time.Time use safe
// constants. The byte guard therefore keeps its original "never smaller than the
// real wire size" property without materializing a throwaway payload per page.
func pageJSONSizeUpperBound(columns []model.ColumnInfo, entries []*[]interface{}) int64 {
	n := int64(1) // {
	n += int64(len(`"columns":`))

	if columns == nil {
		n += 4 // null
	} else {
		n++ // [
		for i := range columns {
			if i > 0 {
				n++
			}
			n += columnJSONSizeUpperBound(&columns[i])
		}
		n++ // ]
	}

	n += int64(len(`,"entries":`))
	if entries == nil {
		n += 4 // null
	} else {
		n++ // [
		for i := range entries {
			if i > 0 {
				n++
			}
			if entries[i] == nil {
				n += 4 // null
				continue
			}
			n += rowJSONSizeUpperBound(*entries[i])
		}
		n++ // ]
	}

	n++ // }
	return n
}

func columnJSONSizeUpperBound(col *model.ColumnInfo) int64 {
	if col == nil {
		return 4 // null (defensive; []ColumnInfo holds values)
	}
	n := int64(len(`{"name":`))
	n += quotedStringJSONSize(col.Name)
	n += int64(len(`,"type":`))
	n += quotedStringJSONSize(string(col.Type))
	n += int64(len(`,"nullable":`))
	if col.Nullable {
		n += 4 // true
	} else {
		n += 5 // false
	}
	if len(col.NestedFields) > 0 {
		n += int64(len(`,"nestedFields":`))
		n++ // [
		for i := range col.NestedFields {
			if i > 0 {
				n++
			}
			n += columnJSONSizeUpperBound(&col.NestedFields[i])
		}
		n++ // ]
	}
	n++ // }
	return n
}

func rowJSONSizeUpperBound(row []interface{}) int64 {
	n := int64(1) // [
	for i := range row {
		if i > 0 {
			n++
		}
		n += valueJSONSizeUpperBound(row[i])
	}
	n++ // ]
	return n
}

// valueJSONSizeUpperBound is exact for the values encodeFetchRow produces, and
// a safe over-estimate for anything else (float64/time reachable only if a
// driver passes them through unconverted).
func valueJSONSizeUpperBound(v interface{}) int64 {
	switch t := v.(type) {
	case nil:
		return 4 // null
	case bool:
		if t {
			return 4 // true
		}
		return 5 // false
	case string:
		return quotedStringJSONSize(t)
	case json.Number:
		return int64(len(t)) // emitted verbatim, unquoted
	case []byte:
		// Defensive: a binary []byte value would be base64 with quotes. Drivers
		// are already encoded (base64 string) before they reach accounting, so
		// this bound is only a safety net for callers that skip encoding.
		return 2 + 4*int64((len(t)+2)/3)
	case int:
		return signedIntegerJSONSize(int64(t))
	case int8:
		return signedIntegerJSONSize(int64(t))
	case int16:
		return signedIntegerJSONSize(int64(t))
	case int32:
		return signedIntegerJSONSize(int64(t))
	case int64:
		return signedIntegerJSONSize(t)
	case uint:
		return unsignedIntegerJSONSize(uint64(t))
	case uint8:
		return unsignedIntegerJSONSize(uint64(t))
	case uint16:
		return unsignedIntegerJSONSize(uint64(t))
	case uint32:
		return unsignedIntegerJSONSize(uint64(t))
	case uint64:
		return unsignedIntegerJSONSize(t)
	case float32, float64:
		// Shortest round-trip repr is at most 24 chars for float64
		// ("-1.7976931348623157e+308"); 32 stays a tight bound.
		return 32
	case time.Time:
		// RFC3339Nano + quotes; longest layout is 37 chars, so 40 is safe.
		return 40
	default:
		// Not reachable for wire values; generous bound keeps the guard intact.
		return 64
	}
}

func signedIntegerJSONSize(v int64) int64 {
	n := int64(0)
	var u uint64
	if v < 0 {
		n = 1 // '-'
		// v+1 first so MinInt64 does not overflow.
		u = uint64(-(v + 1)) + 1
	} else {
		u = uint64(v)
	}
	return n + digits10(u)
}

func unsignedIntegerJSONSize(v uint64) int64 {
	return digits10(v)
}

func digits10(v uint64) int64 {
	if v == 0 {
		return 1
	}
	n := int64(0)
	for v > 0 {
		n++
		v /= 10
	}
	return n
}

// quotedStringJSONSize mirrors encoding/json's appendString with HTML escaping
// enabled (json.Marshal default): the surrounding quotes plus per-character
// escaping. Valid UTF-8 multibyte sequences pass through at their encoded size;
// U+2028/U+2029 are always escaped. json.Marshal errors on invalid UTF-8, so
// the invalid case is unreachable for real output and is only bounded here.
func quotedStringJSONSize(s string) int64 {
	n := int64(2) // surrounding quotes
	for i := 0; i < len(s); {
		b := s[i]
		if b < utf8.RuneSelf {
			if safeJSONASCII(b) {
				n++
			} else {
				n += unsafeJSONASCIISize(b)
			}
			i++
			continue
		}
		c, size := utf8.DecodeRuneInString(s[i:])
		if c == utf8.RuneError && size == 1 {
			n += 3 // U+FFFD replacement byte count; json.Marshal errors here
			i++
			continue
		}
		if c == 0x2028 || c == 0x2029 {
			n += 6 // JSON escapes both line separators as backslash-u2028/u2029
		} else {
			n += int64(size)
		}
		i += size
	}
	return n
}

// safeJSONASCII reports whether encoding/json writes byte b verbatim.
func safeJSONASCII(b byte) bool {
	return b >= 0x20 && b != '"' && b != '\\' &&
		b != '<' && b != '>' && b != '&' && b != 0x7f
}

// unsafeJSONASCIISize is the escaped length for a non-safe ASCII byte.
func unsafeJSONASCIISize(b byte) int64 {
	switch b {
	case '"', '\\', '\b', '\f', '\n', '\r', '\t':
		return 2 // \" \\ \b \f \n \r \t
	default:
		return 6 // \u00xx
	}
}
