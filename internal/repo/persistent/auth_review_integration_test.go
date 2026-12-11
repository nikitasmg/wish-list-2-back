//go:build integration

package persistent_test

import (
	"bytes"
	"context"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"main/internal/entity"
	"main/internal/repo"
	"main/internal/repo/persistent"
	auth "main/internal/usecase/auth"
	"testing"
	"time"
)

func TestAuthLegacyCaseAndPendingIsolation(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	sender := &captureAuthMail{}
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", MailKey: bytes.Repeat([]byte{7}, 32), Mailer: sender})
	require.NoError(t, err)
	ctx := context.Background()
	hash, _ := bcrypt.GenerateFromPassword([]byte("old"), bcrypt.DefaultCost)
	original := entity.User{ID: uuid.New(), Username: " Legacy ", Password: string(hash)}
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, original))
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: uuid.New(), Username: "legacy", Password: string(hash)}))
	result, err := service.Login(ctx, "legacy", " Legacy ", "old", "test")
	require.NoError(t, err)
	require.Equal(t, original.ID, result.User.ID)
	pending, err := service.Register(ctx, "Pending", "pending@example.org", "Original long password", "test")
	require.NoError(t, err)
	_, err = service.Login(ctx, "legacy", pending.User.Username, "Original long password", "test")
	require.ErrorIs(t, err, auth.ErrCredentials)
}
func TestAuthPendingLinkDoesNotReserveAnAddress(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	sender := &captureAuthMail{}
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", MailKey: bytes.Repeat([]byte{7}, 32), Mailer: sender})
	require.NoError(t, err)
	ctx := context.Background()
	hash, _ := bcrypt.GenerateFromPassword([]byte("old"), bcrypt.DefaultCost)
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: uuid.New(), Username: "legacy", Password: string(hash)}))
	login, err := service.Login(ctx, "legacy", "legacy", "old", "test")
	require.NoError(t, err)
	grant, err := service.ReauthPassword(ctx, login.Secret, "old", "email")
	require.NoError(t, err)
	require.NoError(t, service.BeginEmail(ctx, login.Secret, "victim@example.org", grant))
	_, err = service.Register(ctx, "Actual owner", "victim@example.org", "Actual owner's password", "test")
	require.NoError(t, err)
}
func TestAuthRevokedSessionCannotConfirmEmailLink(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	sender := &captureAuthMail{}
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", MailKey: bytes.Repeat([]byte{7}, 32), Mailer: sender})
	require.NoError(t, err)
	ctx := context.Background()
	hash, _ := bcrypt.GenerateFromPassword([]byte("old"), bcrypt.DefaultCost)
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: uuid.New(), Username: "legacy", Password: string(hash)}))
	login, err := service.Login(ctx, "legacy", "legacy", "old", "test")
	require.NoError(t, err)
	grant, err := service.ReauthPassword(ctx, login.Secret, "old", "email")
	require.NoError(t, err)
	require.NoError(t, service.BeginEmail(ctx, login.Secret, "owner@example.org", grant))
	require.NoError(t, service.DeliverOne(ctx))
	token := authLinkToken(t, sender.bodies[0])
	require.NoError(t, service.Logout(ctx, login.Secret))
	require.ErrorIs(t, service.ConfirmEmail(ctx, token, ""), auth.ErrInvalid)
}
func TestAuthResendCancelsOldDeliveryAndExpiredPayload(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	sender := &captureAuthMail{}
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", MailKey: bytes.Repeat([]byte{7}, 32), Mailer: sender})
	require.NoError(t, err)
	ctx := context.Background()
	_, err = service.Register(ctx, "Owner", "owner@example.org", "Original long password", "test")
	require.NoError(t, err)
	var first entity.AuthMail
	require.NoError(t, db.First(&first).Error)
	lease, e := persistent.NewAuthStore(db).ClaimMail(time.Now())
	require.NoError(t, e)
	require.NoError(t, service.Resend(ctx, "owner@example.org"))
	require.NoError(t, persistent.NewAuthStore(db).SaveMail(lease))
	require.NoError(t, db.First(&first, "id = ?", first.ID).Error)
	require.Zero(t, len(first.Payload))
	require.Empty(t, first.Recipient)
	require.NoError(t, db.Model(&entity.AuthMail{}).Where("sent_at IS NULL").Update("expires_at", time.Now().Add(-time.Minute)).Error)
	require.Error(t, service.DeliverOne(ctx))
	require.NoError(t, persistent.NewAuthStore(db).CleanupMail(ctx, time.Now()))
	var count int64
	require.NoError(t, db.Model(&entity.AuthMail{}).Where("payload IS NOT NULL AND expires_at <= ?", time.Now()).Count(&count).Error)
	require.Zero(t, count)
}
func TestAuthTransactionRetriesOnlyRolledBackWork(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	store := persistent.NewAuthStore(db)
	attempts := 0
	id := uuid.New()
	err := store.Transact(context.Background(), func(tx repo.AuthStore) error {
		attempts++
		if err := tx.CreateUser(entity.User{ID: id, Username: "retry", Password: ""}); err != nil {
			return err
		}
		if attempts == 1 {
			return &pgconn.PgError{Code: "40P01"}
		}
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, 2, attempts)
	var count int64
	require.NoError(t, db.Model(&persistent.UserModel{}).Where("id = ?", id).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestAuthMigrationDecisionSurvivesUnlinkAndPasswordOnly(t *testing.T) {
	db := setupDB(t)
	ctx := context.Background()
	first, second := uuid.New(), uuid.New()
	hash, _ := bcrypt.GenerateFromPassword([]byte("old password"), bcrypt.DefaultCost)
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: first, Username: "12345", Password: "12345"}))
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: second, Username: "67890", Password: string(hash)}))
	mappings := []persistent.AuthMapping{{UserID: first, Kind: "telegram", TelegramID: "12345", Evidence: "independently reviewed original Telegram ownership"}, {UserID: second, Kind: "password", Evidence: "independently reviewed ordinary password account"}}
	require.NoError(t, persistent.ValidateAuthMappings(ctx, db, mappings, true))
	require.NoError(t, db.Where("user_id = ?", first).Delete(&entity.AuthIdentity{}).Error)
	require.NoError(t, persistent.CheckAuthMigration(db))
}

func TestAuthTelegramLinkStartKeepsGrantUntilCompletion(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	ctx := context.Background()
	hash, _ := bcrypt.GenerateFromPassword([]byte("old"), bcrypt.DefaultCost)
	uid := uuid.New()
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: uid, Username: "legacy", Password: string(hash)}))
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", BotToken: "test-bot"})
	require.NoError(t, err)
	login, err := service.Login(ctx, "legacy", "legacy", "old", "test")
	require.NoError(t, err)
	grant, err := service.ReauthPassword(ctx, login.Secret, "old", "telegram_link")
	require.NoError(t, err)
	first, err := service.StartTelegram(ctx, login.Secret, "link", "", grant)
	require.NoError(t, err)
	second, err := service.StartTelegram(ctx, login.Secret, "link", "", grant)
	require.NoError(t, err)
	require.NotEqual(t, first, second)
	var action entity.AuthAction
	require.NoError(t, db.First(&action, "hash = ?", auth.SecretHash(grant)).Error)
	require.Nil(t, action.UsedAt)
}
