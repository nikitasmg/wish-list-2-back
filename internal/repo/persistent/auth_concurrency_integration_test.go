//go:build integration

package persistent_test

import (
	"bytes"
	"context"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"main/internal/entity"
	"main/internal/repo/persistent"
	auth "main/internal/usecase/auth"
	"sync"
	"testing"
	"time"
)

func TestAuthConcurrentActivationAndExpiry(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	sender := &captureAuthMail{}
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", MailKey: bytes.Repeat([]byte{7}, 32), Mailer: sender})
	require.NoError(t, err)
	ctx := context.Background()
	initial, err := service.Register(ctx, "Owner", "owner@example.org", "Original long password", "test", "/s/example")
	require.NoError(t, err)
	require.NoError(t, service.DeliverOne(ctx))
	token := authLinkToken(t, sender.bodies[0])
	require.Contains(t, sender.bodies[0], "next=%2Fs%2Fexample")
	var successes int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := service.ConfirmEmail(ctx, token, "New password for the owner")
			if err == nil {
				mu.Lock()
				successes++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, successes)
	login, err := service.Login(ctx, "email", "owner@example.org", "New password for the owner", "test")
	require.NoError(t, err)
	grant, err := service.ReauthPassword(ctx, login.Secret, "New password for the owner", "email")
	require.NoError(t, err)
	require.NoError(t, service.BeginEmail(ctx, login.Secret, "second@example.org", grant))
	require.NoError(t, service.DeliverOne(ctx))
	second := authLinkToken(t, sender.bodies[1])
	require.NoError(t, db.Model(&entity.AuthAction{}).Where("hash = ?", auth.SecretHash(second)).Update("expires_at", time.Now().Add(-time.Minute)).Error)
	require.Error(t, service.ConfirmEmail(ctx, second, ""))
	settings, err := service.Settings(ctx, login.Secret)
	require.NoError(t, err)
	require.Equal(t, "owner@example.org", *settings.Email)
	_, _, err = service.Authenticate(ctx, initial.Secret)
	require.Error(t, err)
}
func TestAuthMappingIsReadOnlyUntilExplicitApply(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	id := uuid.New()
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: id, Username: "777", Password: "777"}))
	mapping := []persistent.AuthMapping{{UserID: id, TelegramID: "777", Evidence: "operator reviewed independent ownership evidence"}}
	require.NoError(t, persistent.ValidateAuthMappings(ctx, db, mapping, false))
	require.False(t, db.Migrator().HasTable(&entity.AuthIdentity{}))
	require.NoError(t, persistent.ValidateAuthMappings(ctx, db, mapping, true))
	require.NoError(t, persistent.CheckAuthMigration(db))
	stored, err := persistent.NewUserRepo(db).GetByID(ctx, id)
	require.NoError(t, err)
	require.Empty(t, stored.Password)
	require.Error(t, persistent.ValidateAuthMappings(ctx, db, []persistent.AuthMapping{{UserID: uuid.New(), TelegramID: "777", Evidence: mapping[0].Evidence}}, false))
}
