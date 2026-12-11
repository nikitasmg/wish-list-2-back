//go:build integration

package persistent_test

import (
	"bytes"
	"context"
	"github.com/stretchr/testify/require"
	"main/internal/entity"
	"main/internal/repo/persistent"
	auth "main/internal/usecase/auth"
	"strings"
	"sync"
	"testing"
)

type captureAuthMail struct {
	mu     sync.Mutex
	bodies []string
}

func (m *captureAuthMail) Send(_ context.Context, to, subject, html, plain string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bodies = append(m.bodies, plain)
	return nil
}
func TestAuthRegistrationActivationRevokesInitialAccess(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	sender := &captureAuthMail{}
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", MailKey: bytes.Repeat([]byte{7}, 32), Mailer: sender})
	require.NoError(t, err)
	ctx := context.Background()
	initial, err := service.Register(ctx, "Owner", "owner@example.org", "Original long password", "test")
	require.NoError(t, err)
	require.NoError(t, service.DeliverOne(ctx))
	require.Len(t, sender.bodies, 1)
	token := strings.Split(strings.Split(strings.Split(sender.bodies[0], "token=")[1], "\n")[0], "&")[0]
	require.NoError(t, service.ConfirmEmail(ctx, token, "NewPassw"))
	_, _, err = service.Authenticate(ctx, initial.Secret)
	require.Error(t, err)
	_, err = service.Login(ctx, "email", "owner@example.org", "Original long password", "test")
	require.Error(t, err)
	logged, err := service.Login(ctx, "email", "owner@example.org", "NewPassw", "test")
	require.NoError(t, err)
	require.NoError(t, service.Logout(ctx, logged.Secret))
	_, _, err = service.Authenticate(ctx, logged.Secret)
	require.Error(t, err)
	require.Error(t, service.ConfirmEmail(ctx, token, "Another long password"))
	var count int64
	require.NoError(t, db.Model(&entity.AuthAccount{}).Where("email = ?", "owner@example.org").Count(&count).Error)
	require.EqualValues(t, 1, count)
}
