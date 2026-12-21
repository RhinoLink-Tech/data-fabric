package table_formats

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestParseManifestFileDoesNotReportEmptySuccess(t *testing.T) {
	parser := &IcebergMetadataParser{}

	t.Run("missing manifest file", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist.avro")
		manifest, err := parser.ParseManifestFile(missing)
		if !errors.Is(err, ErrManifestParsingUnsupported) {
			t.Fatalf("ParseManifestFile(missing) err = %v, want ErrManifestParsingUnsupported", err)
		}
		if manifest != nil {
			t.Fatalf("ParseManifestFile(missing) manifest = %+v, want nil", manifest)
		}
	})

	t.Run("nonempty manifest fixture", func(t *testing.T) {
		fixture := filepath.Join(t.TempDir(), "manifest.avro")
		if err := os.WriteFile(fixture, []byte("Obj\x01fake-avro-manifest-payload"), 0o600); err != nil {
			t.Fatal(err)
		}
		manifest, err := parser.ParseManifestFile(fixture)
		if !errors.Is(err, ErrManifestParsingUnsupported) {
			t.Fatalf("ParseManifestFile(fixture) err = %v, want ErrManifestParsingUnsupported", err)
		}
		if manifest != nil {
			t.Fatalf("ParseManifestFile(fixture) manifest = %+v, want nil", manifest)
		}
	})
}
