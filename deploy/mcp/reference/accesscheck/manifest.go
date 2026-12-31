package accesscheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
)

// Fixture is independent of both the default three-order and E01 samples.
const Fixture = "orders-dual-v1"

type manifest struct {
	Fixture string `json:"fixture"`
	Cases   []struct {
		Subject   string       `json:"subject"`
		Phase     string       `json:"phase"`
		Operation string       `json:"operation"`
		Expect    Observation  `json:"expect"`
		Candidate *Observation `json:"candidate,omitempty"`
	} `json:"cases"`
}

// Check pairs a request with its independently reviewed expectations.
type Check struct {
	Probe
	Baseline, Candidate Observation
}

// Parse expands every case across the supported engines and transports. A
// missing required case must never turn a reduced test set green.
func Parse(raw []byte) ([]Check, error) {
	var m manifest
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil || m.Fixture != Fixture || !unambiguous(raw) {
		return nil, errors.New("invalid orders-dual-v1 manifest")
	}
	seen := make(map[Probe]bool)
	var checks []Check
	for i, c := range m.Cases {
		p := Probe{Subject: c.Subject, Phase: c.Phase, Operation: c.Operation}
		candidate := c.Expect
		if c.Candidate != nil {
			candidate = *c.Candidate
		}
		if seen[p] || (c.Subject != "app-a" && c.Subject != "app-b") ||
			(c.Phase != "active" && c.Phase != "revoked" && c.Phase != "expired") ||
			!validExpectation(p, c.Expect) || !validExpectation(p, candidate) {
			return nil, fmt.Errorf("invalid or duplicate case %d", i+1)
		}
		seen[p] = true
		for _, source := range []string{"mysql", "postgresql"} {
			p.Source = source
			if c.Operation == "describe" {
				p.Protocol = "mcp"
				checks = append(checks, Check{p, c.Expect, candidate})
				continue
			}
			for _, protocol := range []string{"rest", "mcp"} {
				p.Protocol = protocol
				for _, mode := range []string{"pagination", "streaming"} {
					p.Mode = mode
					checks = append(checks, Check{p, c.Expect, candidate})
				}
			}
		}
	}
	for _, subject := range []string{"app-a", "app-b"} {
		for _, phase := range []string{"active", "revoked", "expired"} {
			third := "continue"
			if phase == "active" {
				third = "amount"
			}
			for _, operation := range []string{"describe", "ids", third} {
				if !seen[Probe{Subject: subject, Phase: phase, Operation: operation}] {
					return nil, fmt.Errorf("missing %s %s %s", subject, phase, operation)
				}
			}
		}
	}
	return checks, nil
}

var fieldName = regexp.MustCompile(`^[a-z_]+$`)

// Refuse ambiguous object keys (encoding/json otherwise merges duplicates,
// accepts case aliases and ignores nulls on non-pointer values).
func unambiguous(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	var stack []map[string]bool
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return len(stack) == 0
		}
		if err != nil || tok == nil {
			return false
		}
		if delim, ok := tok.(json.Delim); ok {
			switch delim {
			case '{':
				stack = append(stack, map[string]bool{})
			case '[':
				stack = append(stack, nil)
			default:
				stack = stack[:len(stack)-1]
			}
		}
		if len(stack) == 0 {
			_, err = d.Token()
			return err == io.EOF
		}
		keys := stack[len(stack)-1]
		if keys != nil && d.More() {
			k, err := d.Token()
			key, ok := k.(string)
			if err != nil || !ok || keys[key] || !fieldName.MatchString(key) {
				return false
			}
			keys[key] = true
		}
	}
}

func validExpectation(p Probe, o Observation) bool {
	switch p.Operation {
	case "describe", "ids", "amount":
	case "continue":
		if p.Phase == "active" {
			return false
		}
	default:
		return false
	}
	// The fixture never grants amount or restores app-a after withdrawal.
	mustDeny := p.Operation == "amount" || (p.Subject == "app-a" && p.Phase != "active")
	if o.Outcome == Denied {
		return (mustDeny || p.Operation == "continue") && o.IDs == nil && o.Columns == nil && !o.RowFilter
	}
	if mustDeny || o.Outcome != Allowed || !slices.Equal(o.Columns, []string{"id"}) {
		return false
	}
	if p.Operation == "describe" {
		return o.IDs == nil && o.RowFilter
	}
	if o.RowFilter || len(o.IDs) == 0 || (p.Operation == "continue" && len(o.IDs) != 1) {
		return false
	}
	for i, id := range o.IDs {
		if p.Operation == "continue" && id != 2 {
			return false
		}
		if (p.Subject == "app-a" && id != 1 && id != 3) ||
			(p.Subject == "app-b" && id != 0 && id != 2) ||
			(i > 0 && id <= o.IDs[i-1]) {
			return false
		}
	}
	return true
}
