package warehouses

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

// Sweep D3: configureConnection swallowed ALTER SESSION failures with a bare
// continue, so a session parameter that could not be applied (unsupported
// option, missing role) silently changed query behavior. The failure must be
// logged while the connection stays usable.

// cannedFailingExecConn is a driver.Conn whose ExecContext always fails, so
// every ALTER SESSION hits the error path without a live Snowflake.
type cannedFailingExecConn struct{}

func (cannedFailingExecConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("prepare unused; ExecContext covers the ALTER SESSION")
}
func (cannedFailingExecConn) Close() error { return nil }
func (cannedFailingExecConn) Begin() (driver.Tx, error) {
	return nil, errors.New("transactions unused")
}
func (cannedFailingExecConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	return nil, errors.New("simulated ALTER SESSION failure")
}

type cannedFailingExecConnector struct{}

func (cannedFailingExecConnector) Connect(context.Context) (driver.Conn, error) {
	return cannedFailingExecConn{}, nil
}
func (cannedFailingExecConnector) Driver() driver.Driver { return cannedFailingExecDriver{} }

type cannedFailingExecDriver struct{}

func (cannedFailingExecDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("open via connector only")
}

func TestConfigureConnectionLogsSwallowedSessionParameterError(t *testing.T) {
	db := sql.OpenDB(cannedFailingExecConnector{})
	t.Cleanup(func() { _ = db.Close() })

	// Swap the default slog handler so the warning is observable.
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })

	d := &SnowflakeDriver{config: &SnowflakeConfig{}, typeMapper: NewSnowflakeTypeMapper()}
	if err := d.configureConnection(db); err != nil {
		t.Fatalf("configureConnection() = %v, want nil: a session parameter failure must not fail the connection", err)
	}
	if !strings.Contains(logs.String(), "could not apply Snowflake session parameter") {
		t.Fatalf("configureConnection() logged nothing about the failed ALTER SESSION; got:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "simulated ALTER SESSION failure") {
		t.Fatalf("configureConnection() warning does not carry the underlying error; got:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "CLIENT_SESSION_KEEP_ALIVE") {
		t.Fatalf("configureConnection() warning does not name the failing parameter; got:\n%s", logs.String())
	}
}
