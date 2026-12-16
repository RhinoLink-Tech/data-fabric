package domestic

import "strings"

// Sweep D2: user-supplied conninfo values must be single-quoted and
// backslash-escaped before concatenation into a libpq DSN. quoteDSNValue is the
// shared escaper; subscriptionConninfo additionally encodes a conninfo for
// embedding inside a single-quoted SQL string literal.

// quoteDSNValue wraps one libpq conninfo value in single quotes with backslash
// and apostrophe escaping, matching the restricted-connect path's quoting. libpq
// splits an unquoted value at whitespace, so a password, host, database, schema
// or replication user containing a space or an apostrophe is truncated or
// mis-parsed without this (sweep D2).
func quoteDSNValue(v string) string {
	return "'" + strings.NewReplacer("\\", "\\\\", "'", "\\'").Replace(v) + "'"
}

// subscriptionConninfo builds the CONNECTION argument for CREATE SUBSCRIPTION:
// a libpq conninfo with every value quoted, then encoded for a single-quoted SQL
// string literal by doubling apostrophes. A host or replication user containing
// a space or an apostrophe otherwise truncates the conninfo parse or breaks out
// of the SQL literal (sweep D2).
func subscriptionConninfo(host, replicationUser string) string {
	conninfo := "host=" + quoteDSNValue(host) + " user=" + quoteDSNValue(replicationUser)
	return strings.ReplaceAll(conninfo, "'", "''")
}
