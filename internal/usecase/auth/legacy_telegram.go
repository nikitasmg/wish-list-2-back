package auth

import (
	"errors"
	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"main/internal/entity"
	"main/internal/repo"
	"time"
)

var ErrLegacyMigrationProof = errors.New("Для переноса старого Telegram-аккаунта откройте сайт в браузере, где вы входили раньше, и подтвердите вход через Telegram. Если прежний вход утрачен, нужно восстановление доступа владельцем сервиса.")

type legacySessionClaims struct {
	ID       uuid.UUID `json:"id"`
	Username string    `json:"username"`
	jwt.StandardClaims
}

// These JWTs are proof for a single provider-verified migration only. They are
// never accepted by session middleware or as access to normal application APIs.
func validLegacyProof(raw, key string, user entity.User, now time.Time) bool {
	if raw == "" || key == "" || len(raw) > 8192 {
		return false
	}
	c := &legacySessionClaims{}
	parser := jwt.NewParser(jwt.WithValidMethods([]string{"HS256"}))
	token, err := parser.ParseWithClaims(raw, c, func(t *jwt.Token) (interface{}, error) { return []byte(key), nil })
	return err == nil && token.Valid && c.VerifyExpiresAt(now.Unix(), true) && c.ExpiresAt <= now.Add(30*24*time.Hour).Unix() && c.ID == user.ID && c.Username == user.Username
}

type migrationRecorder interface {
	RecordMigrationDecision(entity.AuthMigrationDecision) error
}

// The caller has already checked the Telegram HMAC, freshness, browser-bound
// challenge and one-time provider proof. A numeric username alone never suffices.
func (s *Service) claimLegacyTelegram(tx repo.AuthStore, u entity.User, subject, rawJWT, providerProof string, now time.Time) error {
	if !s.cfg.LegacyTelegramMigration || u.Username != subject || u.Password != subject || !validLegacyProof(rawJWT, s.cfg.LegacyJWTSecret, u, now) {
		return ErrLegacyMigrationProof
	}
	account, err := tx.Account(u.ID)
	if err != nil {
		return err
	}
	if account.RegistrationPending || account.Origin != "" {
		return ErrConflict
	}
	if _, err = tx.UserIdentity(u.ID); err == nil {
		return ErrConflict
	} else if !errors.Is(err, repo.ErrNotFound) {
		return err
	}
	recorder, ok := tx.(migrationRecorder)
	if !ok {
		return ErrUnavailable
	}
	evidence := "Verified historical session and fresh Telegram HMAC; session_sha256=" + SecretHash(rawJWT) + "; provider_sha256=" + SecretHash(providerProof)
	if err = recorder.RecordMigrationDecision(entity.AuthMigrationDecision{UserID: u.ID, Kind: "telegram", Subject: subject, Evidence: evidence, ReviewedAt: now}); err != nil {
		return err
	}
	if err = tx.PutIdentity(entity.AuthIdentity{UserID: u.ID, Subject: subject}); err != nil {
		return err
	}
	if err = tx.SetPassword(u.ID, ""); err != nil {
		return err
	}
	if err = tx.RevokeSessions(u.ID, uuid.Nil, now); err != nil {
		return err
	}
	return tx.InvalidateActions(u.ID, "", now)
}
