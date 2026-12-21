package warehouses

import (
	"errors"
	"net/url"
	"testing"
)

// Sweep D3: the ValidateDSN implementations wrapped url.Parse's *url.Error with
// %v, discarding the error chain so a caller cannot errors.As back to the parse
// failure (e.g. to tell an unresolvable host apart from a malformed URL). The
// wrapper must use %w so the chain survives.

func TestHiveValidateDSNPreservesURLParseError(t *testing.T) {
	err := NewHiveDriver().ValidateDSN("https://exa mple.com/db") // space in host -> *url.Error
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		t.Fatalf("ValidateDSN error = %v (%T), want the *url.Error from url.Parse reachable via errors.As", err, err)
	}
}

func TestMaxComputeValidateDSNPreservesURLParseError(t *testing.T) {
	err := NewMaxComputeDriver().ValidateDSN("https://exa mple.com/db") // space in host -> *url.Error
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		t.Fatalf("ValidateDSN error = %v (%T), want the *url.Error from url.Parse reachable via errors.As", err, err)
	}
}
