package onboardinghttp

import (
	"context"
	"github.com/RhinoLink-Tech/data-fabric/internal/database"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"net/netip"
	"testing"
)

type fixedPublicResolver []netip.Addr

func (r fixedPublicResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return r, nil
}

func TestPublicProbePinsOnlyTLSAndPublicAddresses(t *testing.T) {
	p, err := NewAllowedProbe([]string{"10.254.81.10/32"}, []int{5432}, 1)
	if err != nil {
		t.Fatal(err)
	}
	policy, err := database.NewFixedIPEgressPolicy([]string{"10.254.81.10/32"}, []int{5432})
	if err != nil {
		t.Fatal(err)
	}
	policy.EnablePublicDatabaseEndpoints()
	p.SetPublicPolicy(policy)
	p.resolver = fixedPublicResolver{netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("8.8.8.8")}
	c := model.DataSourceConfig{Host: "db.example.com", Port: 5432, Database: "orders", Username: "reader", Password: "example", SSL: true}
	pinned, err := p.Pin(context.Background(), model.DatabaseTypePostgreSQL, c)
	if err != nil || pinned.Host != "8.8.8.8" || pinned.TLSServerName != "db.example.com" {
		t.Fatalf("public endpoint not safely pinned: %+v %v", pinned, err)
	}
	if err := policy.Check(&model.DataSource{Type: model.DatabaseTypePostgreSQL, Config: pinned}); err != nil {
		t.Fatal(err)
	}
	c.SSL = false
	if _, err = p.Pin(context.Background(), model.DatabaseTypePostgreSQL, c); err == nil {
		t.Fatal("unencrypted endpoint accepted")
	}
	c.SSL = true
	p.resolver = fixedPublicResolver{netip.MustParseAddr("169.254.169.254"), netip.MustParseAddr("192.168.1.1")}
	if _, err = p.Pin(context.Background(), model.DatabaseTypePostgreSQL, c); err == nil {
		t.Fatal("internal endpoint accepted")
	}
}
