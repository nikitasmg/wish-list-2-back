package postgres

import (
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"main/config"
	"net"
	"net/url"
)

// NewReadOnly enforces read-only sessions at connection level, including metadata reads.
// URI encoding prevents credentials from being interpreted as connection options.
func NewReadOnly(cfg config.DBConfig) (*gorm.DB, error) {
	u := url.URL{Scheme: "postgresql", Host: net.JoinHostPort(cfg.Host, cfg.Port), Path: "/" + cfg.DBName, User: url.UserPassword(cfg.User, cfg.Password)}
	q := u.Query()
	q.Set("sslmode", cfg.SSLMode)
	q.Set("connect_timeout", "10")
	q.Set("default_transaction_read_only", "on")
	q.Set("statement_timeout", "15000")
	q.Set("application_name", "auth_migration_audit")
	u.RawQuery = q.Encode()
	return gorm.Open(postgres.Open(u.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
}
