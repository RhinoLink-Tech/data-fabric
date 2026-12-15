package database

import (
	"context"
	"database/sql/driver"
	"errors"
	"io"
	"regexp"
	"strings"
)

// TiDB has no effective session READ ONLY setting. For this connector every
// physical connection must authenticate as an account with only USAGE/SELECT
// grants. Role grants and unrecognized syntax are rejected, not guessed safe.
type tiDBReadOnlyConnector struct{ inner driver.Connector }

var tiDBReadGrant = regexp.MustCompile(`(?i)^GRANT\s+(USAGE|SELECT)\s+ON\s+.+\s+TO\s+.+$`)

func (c tiDBReadOnlyConnector) Driver() driver.Driver { return c.inner.Driver() }

func (c tiDBReadOnlyConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.inner.Connect(ctx)
	if err != nil {
		return nil, err
	}
	fail := func() (driver.Conn, error) {
		_ = conn.Close()
		return nil, errors.New("TiDB requires an account with only direct SELECT and USAGE privileges")
	}
	q, ok := conn.(driver.QueryerContext)
	if !ok {
		return fail()
	}
	rows, err := q.QueryContext(ctx, "SHOW GRANTS FOR CURRENT_USER()", nil)
	if err != nil {
		return fail()
	}
	defer rows.Close()
	if len(rows.Columns()) != 1 {
		return fail()
	}
	value := make([]driver.Value, 1)
	count := 0
	for {
		err = rows.Next(value)
		if err == io.EOF {
			break
		}
		if err != nil {
			return fail()
		}
		var grant string
		switch v := value[0].(type) {
		case string:
			grant = v
		case []byte:
			grant = string(v)
		default:
			return fail()
		}
		upper := strings.ToUpper(grant)
		if !tiDBReadGrant.MatchString(grant) || strings.Contains(upper, "WITH GRANT OPTION") {
			return fail()
		}
		count++
	}
	if count == 0 {
		return fail()
	}
	return conn, nil
}
