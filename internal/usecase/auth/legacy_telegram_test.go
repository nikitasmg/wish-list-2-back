package auth

import (
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"main/internal/entity"
)

func TestLegacyProofRequiresSignedUnexpiredMatchingSession(t *testing.T) {
	now := time.Now()
	u := entity.User{ID: uuid.New(), Username: "12345"}
	for _, tc := range []struct {
		name     string
		id       uuid.UUID
		username string
		expires  int64
		method   jwt.SigningMethod
		key      string
		valid    bool
	}{
		{"valid", u.ID, u.Username, now.Add(time.Hour).Unix(), jwt.SigningMethodHS256, "test-secret", true},
		{"expired", u.ID, u.Username, now.Add(-time.Hour).Unix(), jwt.SigningMethodHS256, "test-secret", false},
		{"missing expiry", u.ID, u.Username, 0, jwt.SigningMethodHS256, "test-secret", false},
		{"overlong expiry", u.ID, u.Username, now.Add(31 * 24 * time.Hour).Unix(), jwt.SigningMethodHS256, "test-secret", false},
		{"different account", uuid.New(), u.Username, now.Add(time.Hour).Unix(), jwt.SigningMethodHS256, "test-secret", false},
		{"different name", u.ID, "other", now.Add(time.Hour).Unix(), jwt.SigningMethodHS256, "test-secret", false},
		{"different key", u.ID, u.Username, now.Add(time.Hour).Unix(), jwt.SigningMethodHS256, "wrong-secret", false},
		{"different algorithm", u.ID, u.Username, now.Add(time.Hour).Unix(), jwt.SigningMethodHS384, "test-secret", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := legacySessionClaims{ID: tc.id, Username: tc.username, StandardClaims: jwt.StandardClaims{ExpiresAt: tc.expires}}
			raw, err := jwt.NewWithClaims(tc.method, claims).SignedString([]byte(tc.key))
			require.NoError(t, err)
			require.Equal(t, tc.valid, validLegacyProof(raw, "test-secret", u, now))
		})
	}
	for _, raw := range []string{"", "malformed", strings.Repeat("a", 8193)} {
		require.False(t, validLegacyProof(raw, "test-secret", u, now))
	}
}

func TestLegacyMigrationRequiresExplicitConfigAndKeys(t *testing.T) {
	_, err := New(nil, Config{AppURL: "http://localhost:3000"})
	require.NoError(t, err)
	for _, cfg := range []Config{
		{LegacyTelegramMigration: true},
		{LegacyTelegramMigration: true, LegacyJWTSecret: "secret"},
		{LegacyTelegramMigration: true, BotToken: "bot"},
	} {
		cfg.AppURL = "http://localhost:3000"
		_, err := New(nil, cfg)
		require.Error(t, err)
	}
}
