package main

import (
	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
	"testing"
)

func testSnapshot(mysql bool) reference.ResourceSnapshot {
	containers := []reference.ContainerResource{
		{Name: "df-run-data-fabric-api-1", MemoryBytes: 10},
		{Name: "df-run-data-fabric-mcp-1", MemoryBytes: 20},
		{Name: "df-run-sample-source-1", MemoryBytes: 200},
		{Name: "df-run-sample-postgres-1", MemoryBytes: 300},
		{Name: "df-run-oidc-fixture-1", MemoryBytes: 400},
	}
	total := uint64(930)
	if mysql {
		containers = append(containers, reference.ContainerResource{Name: "df-run-metadata-db-1", MemoryBytes: 100})
		total += 100
	}
	return reference.ResourceSnapshot{Containers: containers, TotalMemoryBytes: total}
}

func TestMeasureSnapshotSeparatesFixtureCost(t *testing.T) {
	for _, tc := range []struct {
		backend            string
		snapshot           reference.ResourceSnapshot
		incremental, total uint64
	}{
		{"mysql", testSnapshot(true), 130, 1030},
		{"sqlite", testSnapshot(false), 30, 930},
	} {
		m, err := measureSnapshot(tc.backend, tc.snapshot)
		if err != nil {
			t.Fatal(err)
		}
		if m.IncrementalBytes != tc.incremental || m.TotalBytes != tc.total {
			t.Fatalf("%s: got %+v", tc.backend, m)
		}
		if m.Components["source_mysql"] != 200 || m.Components["issuer"] != 400 {
			t.Fatal("fixture costs not recorded separately")
		}
	}
}

func TestMeasureSnapshotRejectsMisleadingData(t *testing.T) {
	missing := testSnapshot(false)
	missing.Containers = missing.Containers[1:]
	duplicate := testSnapshot(false)
	duplicate.Containers = append(duplicate.Containers, duplicate.Containers[0])
	badTotal := testSnapshot(false)
	badTotal.TotalMemoryBytes++
	for _, tc := range []struct {
		name, backend string
		snapshot      reference.ResourceSnapshot
	}{
		{"missing api", "sqlite", missing},
		{"duplicate api", "sqlite", duplicate},
		{"wrong total", "sqlite", badTotal},
		{"missing mysql metadata", "mysql", testSnapshot(false)},
		{"unexpected mysql metadata", "sqlite", testSnapshot(true)},
		{"unknown backend", "other", testSnapshot(false)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := measureSnapshot(tc.backend, tc.snapshot); err == nil {
				t.Fatal("incomplete or inconsistent sample accepted")
			}
		})
	}
}
