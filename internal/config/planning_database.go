package config

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// OpenPlanningDatabase opens a bounded, silent MySQL connection for an
// advisory operator plan. Callers must use a read-only transaction; this
// function does not itself constrain what SQL the database account may run.
func OpenPlanningDatabase(ctx context.Context, cfg *Config) (*gorm.DB, error) {
	if ctx == nil || cfg == nil || (strings.TrimSpace(cfg.Database.Driver) != "" && !strings.EqualFold(strings.TrimSpace(cfg.Database.Driver), "mysql")) {
		return nil, errors.New("metadata unavailable")
	}
	if _, ok := ctx.Deadline(); !ok {
		return nil, errors.New("metadata unavailable")
	}
	driverConfig, err := metadataDBConfig(cfg)
	if err != nil {
		return nil, errors.New("metadata unavailable")
	}
	driverConfig.Timeout = 3 * time.Second
	driverConfig.ReadTimeout = 3 * time.Second
	driverConfig.WriteTimeout = 3 * time.Second
	db, err := gorm.Open(mysql.New(mysql.Config{DSNConfig: driverConfig, SkipInitializeWithVersion: true}), &gorm.Config{Logger: metadataLogger(logger.Silent), DisableAutomaticPing: true})
	if err != nil {
		return nil, errors.New("metadata unavailable")
	}
	sqlDB, err := db.DB()
	if err != nil {
		return nil, errors.New("metadata unavailable")
	}
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(0)
	if err = sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close()
		return nil, errors.New("metadata unavailable")
	}
	return db, nil
}
