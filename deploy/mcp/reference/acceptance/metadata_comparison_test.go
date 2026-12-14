package acceptance

import "testing"

func TestMetadataComparisonCases(t *testing.T) {
	want := map[string]bool{"A01": true, "A05": true, "A06": true, "A12": true, "A13": true, "A14": true, "A15": true, "A16": true, "A17": true, "A19": true}
	seen := make(map[string]bool)
	for _, tc := range matrix {
		if metadataComparisonCase(tc) {
			if !want[tc.id] || seen[tc.id] {
				t.Fatalf("unexpected or duplicate selected case %s", tc.id)
			}
			seen[tc.id] = true
		}
	}
	for id := range want {
		if !seen[id] {
			t.Fatalf("missing comparison case %s", id)
		}
	}
	if metadataComparisonCase(scenario{id: "A27"}) {
		t.Fatal("service-outage case is not comparable with SQLite")
	}
}
