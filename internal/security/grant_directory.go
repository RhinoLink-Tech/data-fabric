package security

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// GrantDirectory is an immutable, operator-supplied set of aliases. Only the
// authenticated principal and tenant select a binding. No raw ID fallback.
type GrantDirectory struct {
	bindings map[[2]string]grantBinding
}

type grantBinding struct {
	Tenant  string                `json:"tenant_id"`
	Manager string                `json:"manager"`
	Members map[string]string     `json:"members"`
	Tables  map[string]grantTable `json:"tables"`
}

type grantTable struct {
	Source          string                 `json:"source"`
	Schema          string                 `json:"schema"`
	Table           string                 `json:"table"`
	Columns         map[string]string      `json:"columns"`
	Rows            map[string][]RowFilter `json:"rows"`
	AllowUnfiltered bool                   `json:"allow_unfiltered"`
}

type MemberGrantTarget struct {
	Source string
	Rule   TableAccessRule
}

var errGrantDirectory = errors.New("invalid member grant directory")
var errGrantTarget = errors.New("member grant target unavailable")

// encoding/json would silently overwrite duplicate keys and accept null
// values and case-insensitive field names. Reject them in a second pass
// over the validated shape.
func checkGrantJSON(dec *json.Decoder, aliases bool) bool {
	tok, err := dec.Token()
	if err != nil || tok == nil {
		return false
	}
	switch tok {
	case json.Delim('{'):
		seen := map[string]bool{}
		for dec.More() {
			name, err := dec.Token()
			key, ok := name.(string)
			if err != nil || !ok || seen[key] || !grantName(key) || (!aliases && !rowIdentifier.MatchString(key)) {
				return false
			}
			seen[key] = true
			named := !aliases && (key == "members" || key == "tables" || key == "columns" || key == "rows")
			if !checkGrantJSON(dec, named) {
				return false
			}
		}
		_, err = dec.Token()
		return len(seen) > 0 && err == nil
	case json.Delim('['):
		if !dec.More() {
			return false
		}
		for dec.More() {
			if !checkGrantJSON(dec, false) {
				return false
			}
		}
		_, err = dec.Token()
		return err == nil
	}
	s, isString := tok.(string)
	return !isString || grantName(s)
}

func grantName(s string) bool {
	return s != "" && s != "*" && strings.TrimSpace(s) == s &&
		!strings.ContainsRune(s, utf8.RuneError) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// ParseGrantDirectory rejects ambiguous or incomplete policy configuration.
func ParseGrantDirectory(data []byte) (*GrantDirectory, error) {
	var config struct {
		Bindings []grantBinding `json:"bindings"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&config) != nil || dec.Decode(new(any)) != io.EOF ||
		!checkGrantJSON(json.NewDecoder(bytes.NewReader(data)), false) {
		return nil, errGrantDirectory
	}
	d := &GrantDirectory{bindings: make(map[[2]string]grantBinding)}
	for _, b := range config.Bindings {
		key := [2]string{b.Tenant, b.Manager}
		if _, duplicate := d.bindings[key]; duplicate || len(b.Members) == 0 || len(b.Tables) == 0 ||
			!approvalKey.MatchString(b.Tenant) || !approvalKey.MatchString(b.Manager) || b.Members[b.Manager] != "" {
			return nil, errGrantDirectory
		}
		members := make(map[string]bool)
		var subject string
		for _, subject = range b.Members {
			if !approvalKey.MatchString(subject) || subject == b.Manager ||
				members[subject] || b.Members[subject] != "" {
				return nil, errGrantDirectory
			}
			members[subject] = true
		}
		targets := make(map[[3]string]bool)
		for _, table := range b.Tables {
			target := [3]string{table.Source, table.Schema, table.Table}
			if targets[target] || !table.valid(b.Tenant, subject) {
				return nil, errGrantDirectory
			}
			targets[target] = true
		}
		d.bindings[key] = b
	}
	return d, nil
}

func (t grantTable) valid(tenant, subject string) bool {
	if !approvalKey.MatchString(t.Source) || !rowIdentifier.MatchString(t.Schema) || !rowIdentifier.MatchString(t.Table) ||
		len(t.Columns) == 0 || (!t.AllowUnfiltered && len(t.Rows) == 0) {
		return false
	}
	seen := map[string]bool{}
	var column string
	for _, column = range t.Columns {
		if !rowIdentifier.MatchString(column) || seen[column] {
			return false
		}
		seen[column] = true
	}
	// Filter syntax is independent of the member and selected columns.
	// Reuse the policy validator with one allowed member and column.
	rule := TableAccessRule{TenantID: tenant, UserID: subject,
		Read: []TableScope{{Schema: t.Schema, Table: t.Table, Columns: []string{column}}}}
	for _, filters := range t.Rows {
		rule.Filters = filters
		if (DataSourceTablePolicy{RowRules: []TableAccessRule{rule}}).validateRows() != nil {
			return false
		}
	}
	return true
}

// Resolve accepts business aliases only; failure never identifies which
// tenant, manager, member, column or row scope was missing.
func (d *GrantDirectory) Resolve(tenant, manager, member, table string, columns []string, row string) (MemberGrantTarget, error) {
	if d == nil || len(columns) == 0 {
		return MemberGrantTarget{}, errGrantTarget
	}
	b := d.bindings[[2]string{tenant, manager}]
	subject, t := b.Members[member], b.Tables[table]
	filters := t.Rows[row]
	if subject == "" || subject == manager || (len(filters) == 0 && (row != "" || !t.AllowUnfiltered)) {
		return MemberGrantTarget{}, errGrantTarget
	}
	scope := TableScope{Schema: t.Schema, Table: t.Table}
	seen := map[string]bool{}
	for _, alias := range columns {
		col := t.Columns[alias]
		if col == "" || seen[col] {
			return MemberGrantTarget{}, errGrantTarget
		}
		seen[col] = true
		scope.Columns = append(scope.Columns, col)
	}
	metadata := scope
	metadata.Columns = slices.Clone(scope.Columns)
	rule := TableAccessRule{
		UserID: subject, TenantID: tenant, Filters: slices.Clone(filters),
		Read: []TableScope{scope}, Metadata: []TableScope{metadata},
	}
	return MemberGrantTarget{Source: t.Source, Rule: rule}, nil
}
