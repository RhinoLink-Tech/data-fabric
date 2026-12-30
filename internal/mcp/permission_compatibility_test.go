package mcp

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const fullViewCatalog = `{"jsonrpc":"2.0","id":"a","result":{"tools":[{"name":"list_data_sources"},{"name":"list_tables"},{"name":"describe_table"},{"name":"execute_sql_query"}]}}`

func TestPermissionRelayCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name, catalogue    string
		demo, enable, want bool
	}{
		{"current gateway, real data only", fullViewCatalog, false, true, true},
		{"current gateway, both tools", fullViewCatalog, true, true, true},
		{"demo only rollback", fullViewCatalog, true, false, false},
		{"discovery only legacy gateway", demoRelayCatalog, true, true, false},
		{"missing list_tables", strings.Replace(fullViewCatalog, "list_tables", "other", 1), false, true, false},
		{"missing describe_table", strings.Replace(fullViewCatalog, "describe_table", "other", 1), true, true, false},
		{"missing execute_sql_query", strings.Replace(fullViewCatalog, "execute_sql_query", "other", 1), false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d *demoService
			if tc.demo {
				d = contractServer(false).registerDemo(demoFakeDB{})
			}
			claims := demoTestClaims()
			var reads int
			backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				req := demoObjectOf(b)
				w.Header().Set("Content-Type", "application/json")
				if req.str("method") != "tools/list" {
					reads++
					w.WriteHeader(http.StatusNotImplemented)
					return
				}
				_, _ = io.WriteString(w, tc.catalogue)
			})
			h := relayRequest(permissionRelay(backend, staticMCPTokenValidator{claims: claims}, claims.Issuer, d, tc.enable))
			res := demoSend(h, "trusted-access-token", demoRelayList)
			var listing struct {
				Result struct{ Tools []struct{ Name string } }
			}
			if res.Code != 200 || json.Unmarshal(res.Body.Bytes(), &listing) != nil {
				t.Fatal("unreadable tool catalogue")
			}
			tools := map[string]int{}
			for _, item := range listing.Result.Tools {
				tools[item.Name]++
			}
			if (tools[relayViewName] == 1) != tc.want || (tools[demoToolName] == 1) != tc.demo || tools["list_data_sources"] != 1 {
				t.Fatalf("unexpected tool set: %v", tools)
			}
			for _, c := range []struct {
				available bool
				raw       string
			}{{tc.want, viewRelayPreview}, {tc.demo, demoRelayCall}} {
				if c.available {
					continue
				}
				got := demoSend(h, "trusted-access-token", c.raw)
				if got.Code < 400 || strings.Contains(got.Body.String(), "preview_id") || reads != 0 {
					t.Fatal("unavailable tool was forwarded or silently replaced")
				}
			}
		})
	}
}

func TestViewOnlyRelayUsesExistingSession(t *testing.T) {
	claims := demoTestClaims()
	verifier := staticMCPTokenValidator{claims: claims}
	backend := contractServer(true).StreamableHTTPHandlerWithLimits(verifier, nil, RemoteLimits{})
	h := relayRequest(permissionRelay(backend, verifier, claims.Issuer, nil, true))
	session := initializeTestOwner(t, h, "trusted-access-token")
	defer ownerHTTPCall(h, "DELETE", "trusted-access-token", "", session)
	w := ownerHTTPCall(h, "POST", "trusted-access-token", demoRelayList, session)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"permission_view"`) || strings.Contains(w.Body.String(), `"name":"permission_demo"`) {
		t.Errorf("expected real view on a live MCP catalogue without demo storage (status %d)", w.Code)
	}
}

// Compare complete tool definitions in live MCP sessions, including the
// onboarding and SQL translation workflows used by older Experts.
func TestPermissionRelayPreservesGatewayCatalog(t *testing.T) {
	claims := demoTestClaims()
	verifier := staticMCPTokenValidator{claims: claims}
	catalog := func(t *testing.T, demo, view bool) map[string]map[string]any {
		t.Helper()
		srv := contractServer(true)
		if err := srv.SetOnboardingCoordinator(&fakeOnboarding{}, "https://example.test"); err != nil {
			t.Fatal(err)
		}
		var h http.Handler = srv.StreamableHTTPHandlerWithLimits(verifier, nil, RemoteLimits{})
		var samples *demoService
		if demo {
			samples = contractServer(false).registerDemo(demoFakeDB{})
		}
		if demo || view {
			h = relayRequest(permissionRelay(h, verifier, claims.Issuer, samples, view))
		}
		const token = "trusted-access-token"
		session := initializeTestOwner(t, h, token)
		defer ownerHTTPCall(h, http.MethodDelete, token, "", session)
		w := ownerHTTPCall(h, http.MethodPost, token, demoRelayList, session)
		var reply struct {
			Result struct{ Tools []map[string]any }
		}
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatalf("invalid tools/list (status %d)", w.Code)
		}
		out := make(map[string]map[string]any)
		for _, tool := range reply.Result.Tools {
			name, _ := tool["name"].(string)
			if name == "" || out[name] != nil {
				t.Fatalf("missing or repeated tool name %q", name)
			}
			out[name] = tool
		}
		return out
	}
	original := catalog(t, false, false)
	for _, name := range []string{"begin_data_source_onboarding", "describe_table", "execute_sql_query", "fetch_next_batch", "get_data_source_info",
		"get_data_source_onboarding_status", "list_data_sources", "list_source_types", "list_supported_dialects", "list_tables",
		"search_schema", "translate_sql", "validate_sql_query"} {
		if original[name] == nil {
			t.Fatalf("missing legacy tool %q", name)
		}
	}
	for _, tc := range []struct {
		name       string
		demo, view bool
	}{{"demo", true, false}, {"real", false, true}, {"both", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			tools := catalog(t, tc.demo, tc.view)
			if (tools[demoToolName] != nil) != tc.demo || (tools[relayViewName] != nil) != tc.view {
				t.Fatal("incorrect permission tool selection")
			}
			delete(tools, demoToolName)
			delete(tools, relayViewName)
			if !reflect.DeepEqual(tools, original) {
				t.Fatal("relay changed the upstream tool definitions")
			}
		})
	}
}
