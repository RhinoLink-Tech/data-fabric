package domestic

import (
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/lib/pq"
)

// Sweep D2: the domestic BuildDSN implementations concatenated host, database,
// user and password into a libpq conninfo with %s, so any value containing a
// space or an apostrophe was truncated or mis-parsed (libpq splits unquoted
// values at whitespace). Every user-supplied value must be single-quoted and
// backslash-escaped so libpq round-trips it. Assertions parse the produced DSN
// through libpq's real NewConfig parser rather than string-matching.

func trickyConfig() *model.DataSourceConfig {
	return &model.DataSourceConfig{
		Host:     "db host",
		Port:     8000,
		Database: "prod\\db",
		Username: "app user",
		Password: "p@ss 'quoted' \\x",
	}
}

func TestBuildDSNQuotesSpecialCharacters(t *testing.T) {
	cfg0 := trickyConfig()
	rows := []struct {
		name string
		dsn  string
	}{
		{"gaussdb", (&GaussDBDriver{}).BuildDSN(cfg0)},
		{"kingbasees", (&KingbaseESDriver{}).BuildDSN(cfg0)},
		{"oscar", (&OscarDriver{}).BuildDSN(cfg0)},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			parsed, err := pq.NewConfig(row.dsn)
			if err != nil {
				t.Fatalf("libpq rejected BuildDSN output %q: %v", row.dsn, err)
			}
			if parsed.Host != cfg0.Host || parsed.Port != uint16(cfg0.Port) ||
				parsed.Database != cfg0.Database || parsed.User != cfg0.Username ||
				parsed.Password != cfg0.Password {
				t.Fatalf("BuildDSN did not round-trip: got Host=%q Port=%d Database=%q User=%q Password=%q, want Host=%q Port=%d Database=%q User=%q Password=%q",
					parsed.Host, parsed.Port, parsed.Database, parsed.User, parsed.Password,
					cfg0.Host, cfg0.Port, cfg0.Database, cfg0.Username, cfg0.Password)
			}
		})
	}
}

func TestBuildDSNQuotesConstructorSearchPathAndCharset(t *testing.T) {
	cfg0 := trickyConfig()

	king := &KingbaseESDriver{config: &KingbaseESConfig{Schema: "sch one"}}
	parsed, err := pq.NewConfig(king.BuildDSN(cfg0))
	if err != nil {
		t.Fatalf("libpq rejected kingbasees BuildDSN with schema %q: %v", cfg0.Database, err)
	}
	if got := parsed.Runtime["search_path"]; got != "sch one" {
		t.Errorf("kingbasees search_path = %q, want escaped schema %q", got, "sch one")
	}

	// libpq only accepts client_encoding UTF8, so the constructor charset stays
	// on the default when it names a non-UTF8 encoding; the schema is what D2
	// must escape here.
	osc := &OscarDriver{config: &OscarConfig{Schema: "sch one"}}
	parsed2, err := pq.NewConfig(osc.BuildDSN(cfg0))
	if err != nil {
		t.Fatalf("libpq rejected oscar BuildDSN with schema %q: %v", cfg0.Database, err)
	}
	if got := parsed2.Runtime["search_path"]; got != "sch one" {
		t.Errorf("oscar search_path = %q, want escaped schema %q", got, "sch one")
	}
	if got := parsed2.ClientEncoding; got != "UTF8" {
		t.Errorf("oscar client_encoding = %q, want %q", got, "UTF8")
	}
}

func TestBuildConnectionFailoverQuotesSpecialCharacters(t *testing.T) {
	m := &GaussDBHAManager{driver: &GaussDBDriver{}}
	cfg := &GaussDBConfig{
		Host:         "primary host",
		Port:         8000,
		Database:     "prod\\db",
		Username:     "app user",
		Password:     "p@ss 'quoted' \\x",
		StandbyNodes: []string{"st by one", "st by \\ two"},
	}
	dsn := m.BuildConnectionFailover(cfg)

	// Each standby host gets its own escaped host= segment. (libpq collapses
	// repeated host= keys rather than load-balancing them; that multi-host
	// limitation predates D2 and is out of scope here.)
	for _, want := range cfg.StandbyNodes {
		if !strings.Contains(dsn, " host="+quoteDSNValue(want)) {
			t.Errorf("failover DSN %q missing quoted standby segment %q", dsn, want)
		}
	}

	single := &GaussDBConfig{
		Host: "primary host", Port: 8000, Database: "prod\\db",
		Username: "app user", Password: "p@ss 'quoted' \\x",
	}
	parsed, err := pq.NewConfig(m.BuildConnectionFailover(single))
	if err != nil {
		t.Fatalf("libpq rejected single-host failover DSN %q: %v", dsn, err)
	}
	if parsed.Host != single.Host {
		t.Errorf("primary host = %q, want %q", parsed.Host, single.Host)
	}
	if parsed.Port != uint16(single.Port) || parsed.Database != single.Database ||
		parsed.User != single.Username || parsed.Password != single.Password {
		t.Errorf("failover DSN did not round-trip: got Host=%q Port=%d Database=%q User=%q Password=%q, want Port=%d Database=%q User=%q Password=%q",
			parsed.Host, parsed.Port, parsed.Database, parsed.User, parsed.Password,
			single.Port, single.Database, single.Username, single.Password)
	}
}

func TestSubscriptionConninfoEncodesForSQL(t *testing.T) {
	host, user := "hd b", "rep 'user' \\x"
	literal := strings.TrimSpace(subscriptionConninfo(host, user))
	// Backslashes require an explicit escape string with doubled backslashes;
	// doubling only apostrophes is unsafe when standard_conforming_strings is off.
	if !strings.HasPrefix(literal, "E'") || !strings.HasSuffix(literal, "'") {
		t.Fatalf("subscription conninfo %q must be an explicit SQL escape string", literal)
	}

	// Decode the SQL escape string and use libpq's parser for the conninfo.
	conninfo := strings.NewReplacer("''", "'", "\\\\", "\\").Replace(literal[2 : len(literal)-1])
	parsed, err := pq.NewConfig(conninfo)
	if err != nil {
		t.Fatalf("libpq rejected subscription conninfo %q: %v", conninfo, err)
	}
	if parsed.Host != host || parsed.User != user {
		t.Errorf("subscription conninfo did not round-trip: got Host=%q User=%q, want Host=%q User=%q", parsed.Host, parsed.User, host, user)
	}
}
