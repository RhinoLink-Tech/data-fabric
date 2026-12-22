package enterprise

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestBaselineSmokeReport verifies what the recorded synthetic gateway run
// actually claimed. It does not turn this smoke into an E01 row test.
func TestBaselineSmokeReport(t *testing.T) {
	file, err := os.Open(filepath.Join(assetDir, "baseline-smoke.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	tests := []string{"A01", "A05", "A06", "A11", "A12", "A17", "A19", "A23", "A25", "A26", "A27", "A28"}
	want := map[string]string{}
	for _, name := range tests {
		want[name+"/rest"] = "pass"
		want[name+"/mcp-http"] = "pass"
	}
	want["A25/rest"] = "unsupported"
	const image = "sha256:237d5c3b48c60ab4112e46e6c011767aab0d32b08064543ae908451d18792618"
	scan := bufio.NewScanner(file)
	for scan.Scan() {
		var r struct {
			Case, Transport, Result, Reason string
			CandidateSHA                    string `json:"candidate_sha"`
			GatewayImageID                  string `json:"gateway_image_id"`
			Profile                         struct {
				CandidateSHA    string `json:"candidate_sha"`
				MetadataBackend string `json:"metadata_backend"`
				MySQLImage      string `json:"mysql_image"`
				PostgreSQLImage string `json:"postgresql_image"`
			}
		}
		if err := json.Unmarshal(scan.Bytes(), &r); err != nil {
			t.Fatal(err)
		}
		key := r.Case + "/" + r.Transport
		expected, ok := want[key]
		if !ok || expected != r.Result || r.GatewayImageID != image || r.CandidateSHA != "" || r.Profile.CandidateSHA != "" ||
			r.Profile.MetadataBackend != "mysql" || r.Profile.MySQLImage != "mysql:8.4.13" ||
			r.Profile.PostgreSQLImage != "postgres:17-alpine" || (r.Result == "unsupported" && r.Reason == "") {
			t.Fatalf("unexpected baseline record %q", key)
		}
		delete(want, key)
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	if len(want) != 0 {
		t.Fatalf("missing baseline records: %v", want)
	}
}
