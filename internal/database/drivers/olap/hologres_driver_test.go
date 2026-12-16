package olap

import (
	"errors"
	"net/url"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/database/drivers"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
)

func TestHologresDriverCreation(t *testing.T) {
	driver := NewHologresDriver()

	if driver == nil {
		t.Fatal("Expected HologresDriver instance, got nil")
	}

	if driver.GetDatabaseTypeName() != string(model.DatabaseTypeHologres) {
		t.Errorf("Expected database type %s, got %s", model.DatabaseTypeHologres, driver.GetDatabaseTypeName())
	}

	expectedCategory := drivers.CategoryOLAP
	if driver.GetCategory() != expectedCategory {
		t.Errorf("Expected category %s, got %s", expectedCategory, driver.GetCategory())
	}
}

func TestHologresDriverCapabilities(t *testing.T) {
	driver := NewHologresDriver()
	caps := driver.GetCapabilities()

	if !caps.SupportsSQL {
		t.Error("Expected Hologres driver to support SQL")
	}

	if !caps.SupportsTransaction {
		t.Error("Expected Hologres driver to support transactions")
	}

	if !caps.SupportsSchemaDiscovery {
		t.Error("Expected Hologres driver to support schema discovery")
	}

	if caps.SupportsTimeTravel {
		t.Error("Expected Hologres driver to not support time travel")
	}

	if caps.RequiresTokenRotation {
		t.Error("Expected Hologres driver to not require token rotation")
	}

	if !caps.SupportsStreaming {
		t.Error("Expected Hologres driver to support streaming")
	}
}

func TestHologresDriverDefaultPort(t *testing.T) {
	driver := NewHologresDriver()

	defaultPort := driver.GetDefaultPort()
	expectedPort := 5432 // Default PostgreSQL/Hologres port

	if defaultPort != expectedPort {
		t.Errorf("Expected default port %d, got %d", expectedPort, defaultPort)
	}
}

// Sweep D3: ValidateDSN must preserve the *url.Error from url.Parse with %w so
// callers can errors.As back to the parse failure instead of a bare string.
func TestHologresValidateDSNPreservesURLParseError(t *testing.T) {
	err := NewHologresDriver().ValidateDSN("https://exa mple.com/db") // space in host -> *url.Error
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		t.Fatalf("ValidateDSN error = %v (%T), want the *url.Error from url.Parse reachable via errors.As", err, err)
	}
}
