package permissiondemo

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/security"
)

func TestDatasetLabels(t *testing.T) {
	maxFields := make([]string, 24)
	for i := range maxFields {
		maxFields[i] = fmt.Sprintf("字段%d", i)
	}
	maxName := strings.Repeat("界", 48)
	for _, ds := range []*Dataset{
		{Name: maxName, Fields: maxFields, Filter: maxFields[23]},
		{Name: "部门_2", Fields: []string{"业务线", "classB_03"}, Filter: "业务线"},
	} {
		if err := ds.Validate(); err != nil {
			t.Errorf("valid labels rejected: %v", err)
		}
	}
	for _, ds := range []*Dataset{
		nil, {Name: "表", Fields: []string{"组"}, Filter: "组"},
		{Name: "表", Fields: []string{"组", "组"}, Filter: "组"},
		{Name: "表", Fields: []string{"一", "二"}, Filter: "三"},
		{Name: "表", Fields: append(maxFields, "超出"), Filter: "超出"},
		{Name: maxName + "界", Fields: []string{"一", "二"}, Filter: "一"},
		{Name: "表", Fields: []string{"一", "引号'"}, Filter: "一"},
		{Name: "表", Fields: []string{"一", ""}, Filter: "一"},
		{Name: "", Fields: []string{"一", "二"}, Filter: "一"},
		{Name: "a; SELECT", Fields: []string{"一", "二"}, Filter: "一"},
	} {
		if ds.Validate() == nil {
			t.Error("accepted an invalid dataset")
		}
	}
}

func TestDatasetPlanContainsNoBusinessLabels(t *testing.T) {
	ctx := security.NewTableAuthorizer(security.TableAuthorizationConfig{}).PinRequest(t.Context())
	ds := &Dataset{Name: "设备盘点", Fields: []string{"负责人", "部门", "未授权总价"}, Filter: "部门"}
	for _, region := range []string{"", "A组", "B组"} {
		p := Policy{Dataset: ds, Region: region, Columns: []string{"负责人"}}
		stmt, args, err := plan(ctx, "演示租户", "演示成员", p, p.Columns)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(stmt, "FROM (VALUES ") || strings.Contains(stmt, "orders") || !strings.Contains(stmt, "ORDER BY") ||
			strings.Contains(stmt, "虚构样本") || strings.Contains(stmt, "组") {
			t.Fatal("unexpected synthetic statement")
		}
		for _, label := range []string{ds.Name, ds.Fields[0], ds.Fields[1], ds.Fields[2], "演示租户", "演示成员"} {
			if strings.Contains(stmt, label) || strings.Contains(fmt.Sprint(args), label) {
				t.Error("label was sent to the database")
			}
		}
		if region == "" {
			if len(args) != 12 || strings.Contains(stmt, " WHERE ") {
				t.Error("invalid baseline")
			}
		} else if len(args) != 13 || args[0] != region || !strings.Contains(stmt, `WHERE CAST("f1" AS text) COLLATE "C" = $1 ORDER BY "row_index"`) {
			t.Error("missing planned filter")
		}
		for _, bad := range [][]string{nil, {"部门"}, {"未授权总价"}, {"负责人", "负责人"}, {"f0"}, {"row_index"}, {"负责人;SELECT"}} {
			got, err := (*Engine)(nil).Read(ctx, "tenant", "actor", p, bad)
			if got != nil || !errors.Is(err, security.ErrTableAccessDenied) {
				t.Error("denied projection reached database")
			}
		}
		p.Region = "华东"
		if _, _, err := plan(ctx, "tenant", "actor", p, p.Columns); !errors.Is(err, security.ErrTableAccessDenied) {
			t.Error("accepted unsupported group")
		}
	}
}

func TestPermissionDemoPostgreSQLCustom(t *testing.T) {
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
	ds := &Dataset{Name: "入职登记", Fields: []string{"岗位", "部门", "amount"}, Filter: "部门"}
	for _, tc := range []struct {
		region string
		cols   []string
		want   []map[string]any
	}{
		{"", []string{"部门"}, []map[string]any{{"部门": "A组"}, {"部门": "B组"}, {"部门": "A组"}}},
		{"A组", []string{"岗位"}, []map[string]any{{"岗位": "虚构样本01_字段01"}, {"岗位": "虚构样本03_字段01"}}},
		{"B组", []string{"amount", "岗位"}, []map[string]any{{"岗位": "虚构样本02_字段01", "amount": "¥6,000.00"}}},
	} {
		p := Policy{Columns: tc.cols, Dataset: ds, Region: tc.region}
		got, err := e.Read(ctx, "team", "actor", p, tc.cols)
		if err != nil || !reflect.DeepEqual(tc.want, got) {
			t.Errorf("incorrect custom projection for %q: %v", tc.region, err)
		}
	}
	ds.Fields = make([]string, 24)
	for i := range ds.Fields {
		ds.Fields[i] = fmt.Sprintf("字段%d", i)
	}
	ds.Filter = ds.Fields[23]
	p := Policy{Dataset: ds, Region: "B组", Columns: ds.Fields}
	got, err := e.Read(ctx, "team", "actor", p, []string{ds.Filter, ds.Fields[17]})
	if err != nil || len(got) != 1 || got[0][ds.Filter] != "B组" || got[0][ds.Fields[17]] != "虚构样本02_字段18" {
		t.Fatal("24-field result failed", err)
	}
}

func TestDatasetReadableSyntheticValues(t *testing.T) {
	ds := &Dataset{Name: "人员样例", Filter: "业务组", Fields: []string{"工号", "编号", "库存数量", "薪资", "金额", "姓名", "客户", "商品", "日期", "电话", "EMAIL", "未知", "业务组"}}
	if err := ds.Validate(); err != nil {
		t.Fatal(err)
	}
	expected := []string{"DEMO-E001", "DEMO-001", "15", "¥8,000.00", "¥8,000.00", "模拟员工甲", "模拟客户甲", "示例产品·便携灯", "2030-03-01", "138****0001", "demo01@example.invalid", "虚构样本01_字段12", "A组"}
	for i, want := range expected {
		if got := ds.value(0, i); got != want {
			t.Errorf("field %d = %q, expected %q", i, got, want)
		}
	}
	// A label colliding with a sample cannot be echoed to the database.
	ds.Fields[11] = "模拟员工甲"
	if ds.value(0, 5) == "模拟员工甲" {
		t.Error("label leaked into sample value")
	}
}
