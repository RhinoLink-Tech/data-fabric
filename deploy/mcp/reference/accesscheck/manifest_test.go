package accesscheck

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func ordersManifest(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../../../examples/agent-access-check/orders.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestOrdersManifestCoverage(t *testing.T) {
	checks, err := Parse(ordersManifest(t))
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[Probe]bool)
	for _, c := range checks {
		if got[c.Probe] || !reflect.DeepEqual(c.Baseline, c.Candidate) {
			t.Fatalf("duplicate probe or undeclared change: %+v", c.Probe)
		}
		got[c.Probe] = true
	}
	if len(got) != 108 {
		t.Fatalf("expected 108 unique probes, got %d", len(got))
	}
	require := func(p Probe) {
		t.Helper()
		if !got[p] {
			t.Errorf("missing %+v", p)
		}
	}
	for _, src := range []string{"mysql", "postgresql"} {
		for _, actor := range []string{"app-a", "app-b"} {
			for _, phase := range []string{"active", "revoked", "expired"} {
				p := Probe{Source: src, Subject: actor, Phase: phase, Protocol: "mcp", Operation: "describe"}
				require(p)
				for _, protocol := range []string{"rest", "mcp"} {
					for _, mode := range []string{"pagination", "streaming"} {
						p.Protocol, p.Mode, p.Operation = protocol, mode, "ids"
						require(p)
						p.Operation = "continue"
						if phase == "active" {
							p.Operation = "amount"
						}
						require(p)
					}
				}
			}
		}
	}
}

func TestManifestOverridesAndExtraCase(t *testing.T) {
	var m struct {
		Fixture string           `json:"fixture"`
		Cases   []map[string]any `json:"cases"`
	}
	if err := json.Unmarshal(ordersManifest(t), &m); err != nil {
		t.Fatal(err)
	}
	for _, c := range m.Cases {
		if c["subject"] == "app-b" && c["phase"] == "revoked" && c["operation"] == "continue" {
			c["expect"] = map[string]any{"outcome": "denied"}
			c["candidate"] = map[string]any{"outcome": "allowed", "columns": []string{"id"}, "ids": []int{2}}
		}
	}
	m.Cases = append(m.Cases, map[string]any{"subject": "app-b", "phase": "revoked", "operation": "amount", "expect": map[string]string{"outcome": "denied"}})
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	checks, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	var changed, extra int
	for _, c := range checks {
		if c.Subject == "app-b" && c.Phase == "revoked" && c.Operation == "amount" && c.Candidate.Outcome == Denied {
			extra++
		}
		if !reflect.DeepEqual(c.Baseline, c.Candidate) {
			if c.Subject != "app-b" || c.Phase != "revoked" || c.Operation != "continue" || c.Baseline.Outcome != Denied || c.Candidate.Outcome != Allowed {
				t.Fatalf("unexpected change: %+v", c)
			}
			changed++
		}
	}
	if len(checks) != 116 || extra != 8 || changed != 8 {
		t.Fatalf("checks=%d extra=%d changed=%d", len(checks), extra, changed)
	}
}

// Compact the fixture before editing so whitespace never affects these cases.
func TestManifestRejectsUnsafeOrIncompleteInput(t *testing.T) {
	var raw bytes.Buffer
	if err := json.Compact(&raw, ordersManifest(t)); err != nil {
		t.Fatal(err)
	}
	valid := raw.String()
	cursor := `"subject":"app-b","phase":"revoked","operation":"continue",`
	denied := `"expect":{"outcome":"denied"}`
	allow := `{"outcome":"allowed","columns":["id"],"ids":[1]}`
	for _, tc := range []struct{ name, from, to string }{
		{"missing required case", `,{"subject":"app-a","phase":"revoked","operation":"continue",` + denied + `}`, ""},
		{"duplicate case", `"cases":[`, `"cases":[{"subject":"app-a","phase":"active","operation":"amount",` + denied + `},`},
		{"unknown field", `"fixture":`, `"host":"invalid","fixture":`},
		{"duplicate outcome", denied, `"expect":{"outcome":"allowed","outcome":"denied"}`},
		{"case alias", `"cases":`, `"Cases":`},
		{"unicode alias", `"cases":`, `"ca\u017fes":`},
		{"null candidate", denied, denied + `,"candidate":null`},
		{"unexpected column", `"columns":["id"]`, `"columns":["id","amount"]`},
		{"row filter absent", `,"row_filter":true`, ""},
		{"unordered IDs", `"ids":[1,3]`, `"ids":[3,1]`},
		{"duplicate IDs", `"ids":[1,3]`, `"ids":[1,1]`},
		{"unknown ID", `"ids":[1,3]`, `"ids":[1,5]`},
		{"app-a reads app-b ID", `"ids":[1,3]`, `"ids":[0,1,3]`},
		{"app-b reads app-a ID", `"ids":[0,2]`, `"ids":[0,2,3]`},
		{"repeat first row on continuation", cursor, cursor + `"candidate":{"outcome":"allowed","columns":["id"],"ids":[0]},`},
		{"allow amount", `"operation":"amount",` + denied, `"operation":"amount","expect":` + allow},
		{"allow revoked continuation", `"operation":"continue",` + denied, `"operation":"continue",` + denied + `,"candidate":` + allow},
		{"allow expired read", `"phase":"expired","operation":"ids",` + denied, `"phase":"expired","operation":"ids","expect":` + allow},
		{"trailing object", valid, valid + `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := strings.Replace(valid, tc.from, tc.to, 1)
			if bad == valid {
				t.Fatal("test did not modify fixture")
			}
			if _, err := Parse([]byte(bad)); err == nil {
				t.Fatal("accepted invalid manifest")
			}
		})
	}
}
