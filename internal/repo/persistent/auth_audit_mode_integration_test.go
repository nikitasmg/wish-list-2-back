//go:build integration

package persistent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	gormpostgres "gorm.io/driver/postgres"
	"main/config"
	"main/internal/app"
	"main/internal/entity"
	"main/internal/repo/persistent"
	"main/pkg/postgres"
)

func TestAuthAuditOnlyReadsLegacyDatabase(t *testing.T) {
	db := setupDB(t)
	parsed, err := pgx.ParseConfig(db.Dialector.(*gormpostgres.Dialector).DSN)
	require.NoError(t, err)
	cfg := config.DBConfig{Host: parsed.Host, Port: strconv.Itoa(int(parsed.Port)), User: parsed.User, Password: parsed.Password, DBName: parsed.Database, SSLMode: "disable"}
	users := []persistent.UserModel{
		{ID: uuid.New(), Username: "legacy-password", Password: "$2a$synthetic-hash"},
		{ID: uuid.New(), Username: "123456789", Password: "123456789"},
		{ID: uuid.New(), Username: "legacy-unknown-account", Password: "unrecognized-value"},
	}
	require.NoError(t, db.Create(&users).Error)
	wid := uuid.New()
	require.NoError(t, db.Create(&persistent.WishlistModel{ID: wid, Title: "Synthetic preserved wishlist", UserID: users[1].ID}).Error)
	require.False(t, db.Migrator().HasTable(&entity.AuthAccount{}))
	var output bytes.Buffer
	require.NoError(t, app.WriteAuthAudit(context.Background(), cfg, &output))
	var report persistent.AuthAudit
	require.NoError(t, json.Unmarshal(output.Bytes(), &report))
	require.Equal(t, persistent.AuthAudit{PasswordAccounts: 1, TelegramCandidates: 1, Ambiguous: 1, UnmappedNumeric: 1}, report)
	for _, u := range users {
		require.NotContains(t, output.String(), u.ID.String())
		require.NotContains(t, output.String(), u.Username)
		require.NotContains(t, output.String(), u.Password)
		var stored persistent.UserModel
		require.NoError(t, db.First(&stored, "id = ?", u.ID).Error)
		require.Equal(t, u, stored)
	}
	require.False(t, db.Migrator().HasTable(&entity.AuthAccount{}), "audit must not create auth schema")
	require.False(t, db.Migrator().HasTable(&entity.AuthIdentity{}))
	var wishlist persistent.WishlistModel
	require.NoError(t, db.First(&wishlist, "id = ?", wid).Error)
	require.Equal(t, users[1].ID, wishlist.UserID)
	require.Equal(t, "Synthetic preserved wishlist", wishlist.Title)
	// The connection itself refuses accidental writes, outside the audit transaction too.
	ro, err := postgres.NewReadOnly(cfg)
	require.NoError(t, err)
	pool, err := ro.DB()
	require.NoError(t, err)
	defer pool.Close()
	err = ro.Exec("UPDATE users SET username = ? WHERE id = ?", "must-not-write", users[0].ID).Error
	var pg *pgconn.PgError
	require.True(t, errors.As(err, &pg))
	require.Equal(t, "25006", pg.Code)
}
