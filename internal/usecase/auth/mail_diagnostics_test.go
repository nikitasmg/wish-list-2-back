package auth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/textproto"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"main/internal/entity"
	"main/internal/repo"
)

type diagnosticsStore struct {
	repo.AuthStore
	row      entity.AuthMail
	saved    entity.AuthMail
	claimErr error
	saveErr  error
}

func (s *diagnosticsStore) ClaimMail(time.Time) (entity.AuthMail, error) { return s.row, s.claimErr }
func (s *diagnosticsStore) SaveMail(row entity.AuthMail) error           { s.saved = row; return s.saveErr }

type diagnosticsSender struct {
	err   error
	calls int
}

func (s *diagnosticsSender) Send(context.Context, string, string, string, string) error {
	s.calls++
	return s.err
}

func TestMailDiagnosticsDoNotLeakAndPreserveDeliveryState(t *testing.T) {
	var output bytes.Buffer
	var allOutput bytes.Buffer
	previous := log.Writer()
	log.SetOutput(io.MultiWriter(&output, &allOutput))
	t.Cleanup(func() { log.SetOutput(previous) })
	store := &diagnosticsStore{}
	sender := &diagnosticsSender{}
	service := &Service{store: store, cfg: Config{MailKey: bytes.Repeat([]byte{7}, 32), Mailer: sender}}
	payload, err := service.encrypt(mailPayload{Subject: "Private subject", Text: "https://example.org/#token=private-token"})
	require.NoError(t, err)
	store.row = entity.AuthMail{Recipient: "private@example.org", Payload: payload, Attempts: 1}
	ctx := context.Background()
	t.Run("SMTP refusal", func(t *testing.T) {
		output.Reset()
		sender.err = &textproto.Error{Code: 535, Msg: "private@example.org password=private-secret\ninjected"}
		require.Error(t, service.DeliverOne(ctx))
		require.Contains(t, output.String(), "smtp_code=535")
		require.Contains(t, output.String(), "attempt=1")
		require.Nil(t, store.saved.SentAt)
		require.NotEmpty(t, store.saved.Payload)
		require.True(t, store.saved.NextAttemptAt.After(time.Now()))
	})
	t.Run("accepted", func(t *testing.T) {
		sender.err = nil
		require.NoError(t, service.DeliverOne(ctx))
		require.Contains(t, output.String(), "event=smtp_accepted")
		require.NotNil(t, store.saved.SentAt)
		require.Empty(t, store.saved.Payload)
	})
	t.Run("wrong encryption key", func(t *testing.T) {
		output.Reset()
		service.cfg.MailKey = bytes.Repeat([]byte{8}, 32)
		calls := sender.calls
		require.Error(t, service.DeliverOne(ctx))
		require.Equal(t, calls, sender.calls)
		require.Contains(t, output.String(), "stage=decrypt")
	})
	t.Run("storage error", func(t *testing.T) {
		store.claimErr = errors.New("query includes private@example.org private-token")
		require.Error(t, service.DeliverOne(ctx))
		require.Contains(t, output.String(), "stage=claim")
	})
	t.Run("idle queue", func(t *testing.T) {
		output.Reset()
		store.claimErr = repo.ErrNotFound
		require.ErrorIs(t, service.DeliverOne(ctx), repo.ErrNotFound)
		require.Empty(t, output.String())
	})
	t.Run("disabled worker", func(t *testing.T) {
		service.cfg.MailKey = nil
		stopped, cancel := context.WithCancel(ctx)
		cancel()
		service.RunMailer(stopped)
		require.Contains(t, output.String(), "event=disabled")
	})
	for _, value := range []string{"private@example.org", "private-token", "Private subject", "private-secret", "injected"} {
		require.NotContains(t, allOutput.String(), value)
	}
}
