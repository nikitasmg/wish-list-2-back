//go:build integration

package persistent_test

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"github.com/stretchr/testify/require"
	"main/internal/entity"
	"main/internal/repo/persistent"
	"main/internal/usecase"
	auth "main/internal/usecase/auth"
	"strconv"
	"testing"
	"time"
)

func TestAuthTelegramCreationRequiresConsentAndProviderProofIsOneTime(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", BotToken: "test-bot"})
	require.NoError(t, err)
	ctx := context.Background()
	raw, err := service.EnsureContext(ctx, "", "test")
	require.NoError(t, err)
	sign := func() usecase.TelegramAuthInput {
		in := usecase.TelegramAuthInput{ID: 777, FirstName: "Friend", AuthDate: time.Now().Unix()}
		key := sha256.Sum256([]byte("test-bot"))
		mac := hmac.New(sha256.New, key[:])
		mac.Write([]byte("auth_date=" + strconv.FormatInt(in.AuthDate, 10) + "\nfirst_name=Friend\nid=777"))
		in.Hash = hex.EncodeToString(mac.Sum(nil))
		return in
	}
	state, err := service.StartTelegram(ctx, raw, "login", "", "")
	require.NoError(t, err)
	_, err = service.Telegram(ctx, raw, state, sign(), "test")
	require.ErrorIs(t, err, auth.ErrConsentRequired)
	state, err = service.StartTelegram(ctx, raw, "login", "", "", true)
	require.NoError(t, err)
	proof := sign()
	result, err := service.Telegram(ctx, raw, state, proof, "test")
	require.NoError(t, err)
	var account entity.AuthAccount
	require.NoError(t, db.First(&account, "user_id = ?", result.User.ID).Error)
	require.NotNil(t, account.TermsAcceptedAt)
	fresh, err := service.StartTelegram(ctx, raw, "login", "", "")
	require.NoError(t, err)
	// Keep this test about replay, independently of the separate challenge-time guard.
	require.NoError(t, db.Model(&entity.AuthAction{}).Where("hash = ?", auth.SecretHash(fresh)).Update("expires_at", time.Unix(proof.AuthDate, 0).Add(5*time.Minute)).Error)
	_, err = service.Telegram(ctx, raw, fresh, proof, "test")
	require.ErrorIs(t, err, auth.ErrInvalid)
}
