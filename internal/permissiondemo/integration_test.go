package permissiondemo

import (
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

// This test never provisions, mutates or cleans up a database. Supply only
// the isolated synthetic fixture's reader DSN.
func TestPermissionDemoPostgreSQL(t *testing.T) {
	dsn := os.Getenv("DF_PERMISSION_DEMO_TEST_DSN")
	if dsn == "" {
		t.Skip("DF_PERMISSION_DEMO_TEST_DSN is unset")
	}
	e, err := Open(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	ctx := security.NewTableAuthorizer(security.TableAuthorizationConfig{}).PinRequest(t.Context())
	all := []string{"id", "region", "customer", "amount"}
	allowed := []string{"id", "customer"}
	for _, tc := range []struct {
		region      string
		grant, cols []string
		want        []map[string]any
	}{
		{"", all, []string{"id"}, []map[string]any{{"id": 1001}, {"id": 1002}, {"id": 1003}}},
		{"华东", allowed, allowed, []map[string]any{{"id": 1001, "customer": "张三"}, {"id": 1003, "customer": "王五"}}},
		{"华南", all, []string{"amount"}, []map[string]any{{"amount": 6000}}},
	} {
		got, err := e.Read(ctx, "demo", "member", Policy{Region: tc.region, Columns: tc.grant}, tc.cols)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("incorrect projection for %q: %v", tc.region, err)
		}
	}
	for _, region := range []string{"", "华东", "华南"} {
		got, err := e.Read(ctx, "demo", "member", Policy{Region: region, Columns: allowed}, []string{"id", "amount"})
		if !errors.Is(err, security.ErrTableAccessDenied) || got != nil {
			t.Error("unauthorized projection accepted")
		}
	}
}
