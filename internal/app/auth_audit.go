package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"gorm.io/gorm"
	"io"
	"main/config"
	"main/internal/repo/persistent"
	"main/pkg/postgres"
	"time"
)

// WriteAuthAudit performs only read-only queries and emits aggregate counts.
// It runs before production readiness checks and never invokes schema migration,
// identity mapping, HTTP, SMTP, S3, or the ordinary application startup.
func WriteAuthAudit(ctx context.Context, cfg config.DBConfig, out io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	db, err := postgres.NewReadOnly(cfg)
	if err != nil {
		return errors.New("auth audit: database unavailable")
	}
	pool, err := db.DB()
	if err != nil {
		return errors.New("auth audit: database unavailable")
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	var report persistent.AuthAudit
	err = db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var e error
		report, e = persistent.ReadAuthAudit(tx)
		return e
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return errors.New("auth audit: could not read account counts")
	}
	if err = json.NewEncoder(out).Encode(report); err != nil {
		return errors.New("auth audit: could not write aggregate report")
	}
	return nil
}
