package security

import (
	"reflect"
	"strings"
	"testing"
)

const directoryBindingExample = `{
    "tenant_id":"tenant-a","manager":"operator","members":{"小王":"app-a"},
    "tables":{"订单":{"source":"orders-db","schema":"public","table":"orders",
        "columns":{"编号":"id","金额":"amount"},
        "rows":{"已发货":[{"column":"status","from":"fixed","value":"shipped"}]}}}
}`

func testGrantDirectory(t *testing.T, bindings ...string) *GrantDirectory {
	t.Helper()
	d, err := ParseGrantDirectory([]byte(`{"bindings":[` + strings.Join(bindings, ",") + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestGrantDirectoryResolve(t *testing.T) {
	other := strings.NewReplacer("tenant-a", "tenant-b", "app-a", "app-b", "orders-db", "other-db").Replace(directoryBindingExample)
	d := testGrantDirectory(t, directoryBindingExample, other)
	want := MemberGrantTarget{Source: "orders-db", Rule: TableAccessRule{TenantID: "tenant-a", UserID: "app-a",
		Read:     []TableScope{{Schema: "public", Table: "orders", Columns: []string{"id"}}},
		Metadata: []TableScope{{Schema: "public", Table: "orders", Columns: []string{"id"}}},
		Filters:  []RowFilter{{Column: "status", From: "fixed", Value: "shipped"}}}}
	for range 2 {
		got, err := d.Resolve("tenant-a", "operator", "小王", "订单", []string{"编号"}, "已发货")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%+v, %v", got, err)
		}
		got.Rule.Read[0].Columns[0] = "amount"
		if got.Rule.Metadata[0].Columns[0] != "id" {
			t.Fatal("read columns alias metadata")
		}
		got.Rule.Filters[0].Value = "other"
	}
	b, err := d.Resolve("tenant-b", "operator", "小王", "订单", []string{"金额", "编号"}, "已发货")
	if err != nil || b.Source != "other-db" || b.Rule.UserID != "app-b" || !reflect.DeepEqual(b.Rule.Read[0].Columns, []string{"amount", "id"}) {
		t.Fatalf("%+v, %v", b, err)
	}
}

func TestGrantDirectoryRejectsUnassigned(t *testing.T) {
	d := testGrantDirectory(t, directoryBindingExample)
	for _, tc := range []struct{ tenant, manager, member, table, columns, row string }{
		{"tenant-b", "operator", "小王", "订单", "编号", "已发货"},
		{"tenant-a", "admin", "小王", "订单", "编号", "已发货"},
		{"tenant-a", "app-a", "小王", "订单", "编号", "已发货"},
		{"tenant-a", "operator", "app-a", "订单", "编号", "已发货"},
		{"tenant-a", "operator", "小李", "订单", "编号", "已发货"},
		{"tenant-a", "operator", "小王", "orders", "编号", "已发货"},
		{"tenant-a", "operator", "小王", "订单", "id", "已发货"},
		{"tenant-a", "operator", "小王", "订单", "编号 编号", "已发货"},
		{"tenant-a", "operator", "小王", "订单", "", "已发货"},
		{"tenant-a", "operator", "小王", "订单", "编号", "shipped"},
		{"tenant-a", "operator", "小王", "订单", "编号", ""},
	} {
		got, err := d.Resolve(tc.tenant, tc.manager, tc.member, tc.table, strings.Fields(tc.columns), tc.row)
		if err != errGrantTarget || !reflect.DeepEqual(got, MemberGrantTarget{}) {
			t.Errorf("unexpected resolution for %+v", tc)
		}
	}
}

func TestGrantDirectoryUnfilteredOptIn(t *testing.T) {
	cfg, _, _ := strings.Cut(directoryBindingExample, `"rows"`)
	d := testGrantDirectory(t, cfg+`"allow_unfiltered":true}}}`)
	got, err := d.Resolve("tenant-a", "operator", "小王", "订单", []string{"编号"}, "")
	if err != nil || got.Rule.Filters != nil {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err = d.Resolve("tenant-a", "operator", "小王", "订单", []string{"编号"}, "未知"); err == nil {
		t.Fatal("unknown row was treated as unfiltered")
	}
}

func TestGrantDirectoryRejectsInvalid(t *testing.T) {
	valid := `{"bindings":[` + directoryBindingExample + `]}`
	for _, tc := range [][2]string{
		{"bindings", "Bindings"}, {"source", "ſource"}, {"bindings", "invalid"}, {`"manager"`, `"manager":"other","manager"`},
		{`"小王"`, `"operator"`}, {`"小王"`, `"小王":"other","\u5c0f王"`},
		{`"小王":"app-a"`, `"小王":"app-a","王同学":"app-a"`},
		{`"已发货"`, `"已发货":[],"其他"`},
		{directoryBindingExample, directoryBindingExample + "," + directoryBindingExample},
		{`"小王"`, `"小王":"other","小王"`}, {`"小王"`, `"app-a"`},
		{`"app-a"`, `"operator"`}, {`"app-a"`, `""`}, {`"app-a"`, `null`},
		{`"编号"`, `"编号":"other","编号"`}, {`"amount"`, `"id"`},
		{`"rows"`, `"allow_unfiltered":null,"rows"`}, {`"rows"`, `"rowz"`},
		{`"fixed"`, `"untrusted"`}, {`"shipped"`, `""`}, {`"public"`, `"*"`},
		{`"members"`, `"members":{},"other"`}, {valid, valid + "{}"}, {valid, ""}, {valid, "{}"},
	} {
		if _, err := ParseGrantDirectory([]byte(strings.Replace(valid, tc[0], tc[1], 1))); err == nil {
			t.Errorf("accepted replacement %q", tc)
		}
	}
}
