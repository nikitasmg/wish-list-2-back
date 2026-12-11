//go:build integration

package persistent_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"main/internal/entity"
	"main/internal/repo"
	"main/internal/repo/persistent"
)

func TestAuthMappingReplayLeavesUnlinkedTelegramUnchanged(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	id := uuid.New()
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: id, Username: "12345", Password: "12345"}))
	mapping := []persistent.AuthMapping{{UserID: id, Kind: "telegram", TelegramID: "12345", Evidence: "operator reviewed original Telegram ownership"}}
	require.NoError(t, persistent.ValidateAuthMappings(ctx, db, mapping, true))
	store := persistent.NewAuthStore(db)
	require.NoError(t, store.RemoveIdentity(id))

	require.NoError(t, persistent.ValidateAuthMappings(ctx, db, mapping, true))
	_, err := store.UserIdentity(id)
	require.ErrorIs(t, err, repo.ErrNotFound)

	require.NoError(t, store.PutIdentity(entity.AuthIdentity{UserID: id, Subject: "56789"}))
	require.NoError(t, persistent.ValidateAuthMappings(ctx, db, mapping, true))
	identity, err := store.UserIdentity(id)
	require.NoError(t, err)
	require.Equal(t, "56789", identity.Subject)
}

func TestAuthClaimMailSkipsStaleRowsWithoutCleaningThem(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	store := persistent.NewAuthStore(db)
	now := time.Now().UTC().Truncate(time.Microsecond)
	past, future := now.Add(-time.Minute), now.Add(time.Minute)
	userID := uuid.New()
	used := entity.AuthAction{ID: uuid.New(), Hash: "used", ExpiresAt: future, UsedAt: &past}
	expired := entity.AuthAction{ID: uuid.New(), Hash: "expired", ExpiresAt: past}
	require.NoError(t, store.SaveAction(used))
	require.NoError(t, store.SaveAction(expired))
	stale := []entity.AuthMail{
		{ID: uuid.New(), UserID: userID, Recipient: "test@example.test", Payload: []byte("mail"), ExpiresAt: past, NextAttemptAt: past},
		{ID: uuid.New(), UserID: userID, ActionID: &used.ID, Recipient: "test@example.test", Payload: []byte("mail"), ExpiresAt: future, NextAttemptAt: past},
		{ID: uuid.New(), UserID: userID, ActionID: &expired.ID, Recipient: "test@example.test", Payload: []byte("mail"), ExpiresAt: future, NextAttemptAt: past},
	}
	for _, mail := range stale {
		require.NoError(t, store.QueueMail(mail))
	}
	valid := entity.AuthMail{ID: uuid.New(), UserID: userID, Recipient: "test@example.test", Payload: []byte("mail"), ExpiresAt: future, NextAttemptAt: now}
	require.NoError(t, store.QueueMail(valid))

	claimed, err := store.ClaimMail(now)
	require.NoError(t, err)
	require.Equal(t, valid.ID, claimed.ID)
	_, err = store.ClaimMail(now)
	require.ErrorIs(t, err, repo.ErrNotFound)
	for _, mail := range stale {
		var actual entity.AuthMail
		require.NoError(t, db.First(&actual, "id = ?", mail.ID).Error)
		require.Equal(t, mail.Recipient, actual.Recipient)
		require.Equal(t, mail.Payload, actual.Payload)
		require.True(t, mail.ExpiresAt.Equal(actual.ExpiresAt))
	}
	require.NoError(t, store.CleanupMail(context.Background(), now))
	versions := make(map[uuid.UUID]string, len(stale))
	for _, mail := range stale {
		var actual entity.AuthMail
		require.NoError(t, db.First(&actual, "id = ?", mail.ID).Error)
		require.Empty(t, actual.Recipient)
		require.Empty(t, actual.Payload)
		require.False(t, actual.ExpiresAt.After(now))
		// xmin identifies the PostgreSQL transaction that last wrote the row.
		var version string
		require.NoError(t, db.Raw("SELECT xmin::text FROM auth_mails WHERE id = ?", mail.ID).Scan(&version).Error)
		versions[mail.ID] = version
	}
	require.NoError(t, store.CleanupMail(context.Background(), now.Add(time.Second)))
	for id, previous := range versions {
		var version string
		require.NoError(t, db.Raw("SELECT xmin::text FROM auth_mails WHERE id = ?", id).Scan(&version).Error)
		require.Equal(t, previous, version, "already scrubbed mail must not be rewritten")
	}
}
