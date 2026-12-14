package reference

import "testing"

func TestMetadataComparisonOptions(t *testing.T) {
	for _, tc := range []struct {
		name    string
		options Options
		valid   bool
	}{
		{"regular reference unchanged", Options{}, true},
		{"mysql cached image", Options{Image: "candidate", NoPull: true, ComparisonMetadata: "mysql"}, true},
		{"sqlite cached image", Options{Image: "candidate", NoPull: true, ComparisonMetadata: "sqlite"}, true},
		{"unknown backend", Options{Image: "candidate", NoPull: true, ComparisonMetadata: "other"}, false},
		{"image required", Options{NoPull: true, ComparisonMetadata: "mysql"}, false},
		{"pull disallowed", Options{Image: "candidate", ComparisonMetadata: "sqlite"}, false},
		{"replicas disallowed", Options{Image: "candidate", NoPull: true, ComparisonMetadata: "sqlite", MultiReplica: true}, false},
		{"trino disallowed", Options{Image: "candidate", NoPull: true, ComparisonMetadata: "sqlite", TrinoIntegration: true}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateComparisonOptions(tc.options); (err == nil) != tc.valid {
				t.Fatalf("valid=%t, error=%v", tc.valid, err)
			}
		})
	}
}
