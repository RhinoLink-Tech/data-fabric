package domestic

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// DaMengFlashbackHandler handles DaMeng flashback features
type DaMengFlashbackHandler struct {
	driver *DaMengDriver
}

// NewDaMengFlashbackHandler creates a new flashback handler
func NewDaMengFlashbackHandler(driver *DaMengDriver) *DaMengFlashbackHandler {
	return &DaMengFlashbackHandler{
		driver: driver,
	}
}

// QueryAtTimestamp always returns an error matching errors.ErrUnsupported and
// never contacts the database. Running the statement as written would return
// current rows as if they were historical, so it must fail until DaMeng's own
// temporal semantics are implemented.
func (f *DaMengFlashbackHandler) QueryAtTimestamp(ctx context.Context, db *sql.DB, sql string, timestamp time.Time) (*DaMengQueryResult, error) {
	return nil, fmt.Errorf("QueryAtTimestamp: historical queries are not implemented for DaMeng: %w", errors.ErrUnsupported)
}

// QueryAtSCN always returns an error matching errors.ErrUnsupported and never
// contacts the database, for the same reason as QueryAtTimestamp.
func (f *DaMengFlashbackHandler) QueryAtSCN(ctx context.Context, db *sql.DB, sql string, scn int64) (*DaMengQueryResult, error) {
	return nil, fmt.Errorf("QueryAtSCN: historical queries are not implemented for DaMeng: %w", errors.ErrUnsupported)
}

// FlashbackTable flashes back a table to a specific timestamp
func (f *DaMengFlashbackHandler) FlashbackTable(ctx context.Context, db *sql.DB, tableName string, timestamp time.Time) error {
	// Flashback DDL is database-specific and may not be supported by DaMeng
	// in the same way as Oracle. Do not attempt destructive DDL here.
	return fmt.Errorf("FlashbackTable: not implemented for DaMeng — requires DB-specific support")
}

// FlashbackTableToSCN flashes back a table to a specific SCN
func (f *DaMengFlashbackHandler) FlashbackTableToSCN(ctx context.Context, db *sql.DB, tableName string, scn int64) error {
	// Flashback by SCN is not implemented generically.
	return fmt.Errorf("FlashbackTableToSCN: not implemented for DaMeng — requires DB-specific support")
}

// GetCurrentSCN retrieves the current SCN
func (f *DaMengFlashbackHandler) GetCurrentSCN(ctx context.Context, db *sql.DB) (int64, error) {
	return 0, fmt.Errorf("GetCurrentSCN: not implemented for DaMeng — requires DB-specific view")
}

// GetTableSCN retrieves the current SCN for a table
func (f *DaMengFlashbackHandler) GetTableSCN(ctx context.Context, db *sql.DB, tableName string) (int64, error) {
	return 0, fmt.Errorf("GetTableSCN: not implemented for DaMeng — requires DB-specific view")
}

// EnableFlashback enables flashback for a table
func (f *DaMengFlashbackHandler) EnableFlashback(ctx context.Context, db *sql.DB, tableName string) error {
	return fmt.Errorf("EnableFlashback: not implemented for DaMeng — requires DB-specific DDL")
}

// DisableFlashback disables flashback for a table
func (f *DaMengFlashbackHandler) DisableFlashback(ctx context.Context, db *sql.DB, tableName string) error {
	return fmt.Errorf("DisableFlashback: not implemented for DaMeng — requires DB-specific DDL")
}

// GetFlashbackInfo retrieves flashback information for a table
func (f *DaMengFlashbackHandler) GetFlashbackInfo(ctx context.Context, db *sql.DB, tableName string) (*DaMengFlashbackInfo, error) {
	return nil, fmt.Errorf("GetFlashbackInfo: not implemented for DaMeng — requires DB-specific system tables")
}

// DaMengFlashbackInfo represents flashback information
type DaMengFlashbackInfo struct {
	TableName           string
	FlashbackEnabled    bool
	OldestFlashbackSCN  int64
	OldestFlashbackTime time.Time
}
