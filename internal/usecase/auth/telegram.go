package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	tgverifier "github.com/electrofocus/telegram-auth-verifier"
	"github.com/google/uuid"
	"main/internal/entity"
	"main/internal/repo"
	"main/internal/usecase"
	"strconv"
	"time"
)

func (s *Service) StartTelegram(ctx context.Context, raw, purpose, operation, grant string, termsAccepted ...bool) (string, error) {
	if s.cfg.BotToken == "" {
		return "", ErrUnavailable
	}
	if purpose != "login" && purpose != "link" && purpose != "reauth" {
		return "", ErrInvalid
	}
	var out string
	err := s.store.Transact(ctx, func(tx repo.AuthStore) error {
		session, err := tx.Session(SecretHash(raw))
		if errors.Is(err, repo.ErrNotFound) {
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		if !SessionValid(session.LastSeenAt, session.ExpiresAt, session.RevokedAt, time.Now(), s.cfg.Idle) {
			return ErrCredentials
		}
		version := 0
		var userID *uuid.UUID
		target := ""
		if purpose == "login" {
			if len(termsAccepted) > 0 && termsAccepted[0] {
				target = "consent/v1"
			}
		} else {
			u, a, current, err := s.authorized(tx, raw)
			if err != nil {
				return err
			}
			if a.RegistrationPending {
				return ErrUnverified
			}
			version = a.Version
			userID = &u.ID
			if purpose == "link" {
				if err = checkReauthHash(tx, SecretHash(grant), "telegram_link", u, a, current, false); err != nil {
					return err
				}
				target = SecretHash(grant)
			} else {
				if !validPurpose(operation) {
					return ErrInvalid
				}
				target = operation
			}
		}
		out, err = s.action(tx, userID, session.ID, "telegram/"+purpose, target, version, 5*time.Minute)
		return err
	})
	return out, err
}
func (s *Service) Telegram(ctx context.Context, raw, state string, input usecase.TelegramAuthInput, browser string, legacyProof ...string) (Result, error) {
	var out Result
	if s.cfg.BotToken == "" {
		return out, ErrUnavailable
	}
	now := time.Now()
	when := time.Unix(input.AuthDate, 0)
	if input.ID <= 0 || when.After(now) || now.Sub(when) > 5*time.Minute {
		return out, ErrInvalid
	}
	creds := tgverifier.Credentials{ID: input.ID, FirstName: input.FirstName, LastName: input.LastName, PhotoURL: input.PhotoURL, Username: input.Username, AuthDate: input.AuthDate, Hash: input.Hash}
	key := sha256.Sum256([]byte(s.cfg.BotToken))
	mac := hmac.New(sha256.New, key[:])
	mac.Write([]byte(creds.String()))
	signature, err := hex.DecodeString(input.Hash)
	if err != nil || !hmac.Equal(mac.Sum(nil), signature) {
		return out, ErrInvalid
	}
	err = s.store.Transact(ctx, func(tx repo.AuthStore) error {
		session, err := tx.Session(SecretHash(raw))
		if errors.Is(err, repo.ErrNotFound) {
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		if !SessionValid(session.LastSeenAt, session.ExpiresAt, session.RevokedAt, now, s.cfg.Idle) {
			return ErrCredentials
		}
		action, err := tx.Action(SecretHash(state))
		if errors.Is(err, repo.ErrNotFound) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
		if action.SessionID != session.ID || input.AuthDate < action.ExpiresAt.Add(-5*time.Minute).Unix() {
			return ErrInvalid
		}
		if action.Purpose != "telegram/login" && action.Purpose != "telegram/link" && action.Purpose != "telegram/reauth" {
			return ErrInvalid
		}
		action, err = consume(tx, state, action.Purpose, now)
		if err != nil {
			return err
		}
		// The provider response is one-time too, not just the local challenge.
		proof := entity.AuthAction{ID: uuid.New(), Hash: SecretHash("telegram/proof/" + hex.EncodeToString(signature)), Purpose: "telegram/proof", SessionID: session.ID, ExpiresAt: when.Add(5 * time.Minute), UsedAt: &now}
		if err = tx.SaveAction(proof); errors.Is(err, repo.ErrDuplicate) {
			return ErrInvalid
		} else if err != nil {
			return err
		}
		subject := strconv.FormatInt(input.ID, 10)
		if action.Purpose == "telegram/login" {
			identity, err := tx.Identity(subject)
			var u entity.User
			if errors.Is(err, repo.ErrNotFound) {
				if !s.cfg.LegacyTelegramMigration && action.Target != "consent/v1" {
					return ErrConsentRequired
				}
				legacy, e := tx.LegacyUser(subject)
				claimed := false
				if e == nil && legacy.ID != uuid.Nil {
					decision, e := tx.MigrationDecision(legacy.ID)
					if errors.Is(e, repo.ErrNotFound) && s.cfg.LegacyTelegramMigration {
						rawJWT := ""
						if len(legacyProof) > 0 {
							rawJWT = legacyProof[0]
						}
						if e = s.claimLegacyTelegram(tx, legacy, subject, rawJWT, input.Hash, now); e != nil {
							return e
						}
						u = legacy
						u.Password = ""
						claimed = true
					} else if errors.Is(e, repo.ErrNotFound) {
						return ErrConflict
					} else if e != nil {
						return e
					} else if decision.Kind != "password" {
						return ErrConflict
					}
				} else if e != nil && !errors.Is(e, repo.ErrNotFound) {
					return e
				}
				if !claimed {
					if action.Target != "consent/v1" {
						return ErrConsentRequired
					}
					u = entity.User{ID: uuid.New(), Username: "user_" + uuid.NewString(), DisplayName: input.FirstName}
					if err = tx.CreateUser(u); err != nil {
						return err
					}
					if err = tx.SaveAccount(entity.AuthAccount{UserID: u.ID, Origin: "telegram", TermsAcceptedAt: &now}); err != nil {
						return err
					}
					if err = tx.PutIdentity(entity.AuthIdentity{Subject: subject, UserID: u.ID}); errors.Is(err, repo.ErrDuplicate) {
						return ErrConflict
					} else if err != nil {
						return err
					}
				}
			} else if err != nil {
				return err
			} else {
				u, err = tx.User(identity.UserID)
				if err != nil {
					return err
				}
			}
			secret, err := s.issue(tx, &u.ID, browser)
			out = Result{Secret: secret, User: u, Purpose: "login"}
			return err
		}
		u, a, current, err := s.authorized(tx, raw)
		if err != nil {
			return err
		}
		if action.UserID == nil || *action.UserID != u.ID || action.Version != a.Version || a.RegistrationPending {
			return ErrInvalid
		}
		if action.Purpose == "telegram/reauth" {
			identity, err := tx.Identity(subject)
			if errors.Is(err, repo.ErrNotFound) {
				return ErrReauth
			}
			if err != nil {
				return err
			}
			if identity.UserID != u.ID {
				return ErrReauth
			}
			token, err := s.action(tx, &u.ID, current.ID, "reauth/"+action.Target, "", a.Version, 10*time.Minute)
			out = Result{ReauthToken: token, Purpose: "reauth"}
			return err
		}
		if err = checkReauthHash(tx, action.Target, "telegram_link", u, a, current, true); err != nil {
			return err
		}
		if _, err = tx.Identity(subject); err == nil {
			return ErrConflict
		} else if !errors.Is(err, repo.ErrNotFound) {
			return err
		}
		if _, err = tx.UserIdentity(u.ID); err == nil {
			return ErrConflict
		} else if !errors.Is(err, repo.ErrNotFound) {
			return err
		}
		if err = tx.PutIdentity(entity.AuthIdentity{Subject: subject, UserID: u.ID}); errors.Is(err, repo.ErrDuplicate) {
			return ErrConflict
		} else if err != nil {
			return err
		}
		a.Version++
		if err = tx.SaveAccount(a); err != nil {
			return err
		}
		out = Result{Secret: raw, User: u, Purpose: "link"}
		return nil
	})
	return out, err
}
func (s *Service) UnlinkTelegram(ctx context.Context, raw, grant string) error {
	return s.store.Transact(ctx, func(tx repo.AuthStore) error {
		u, a, current, err := s.authorized(tx, raw)
		if err != nil {
			return err
		}
		if a.Email == nil || a.RegistrationPending || !PasswordConfigured(u.Password) {
			return ErrUnverified
		}
		if err = useReauth(tx, grant, "telegram_unlink", u, a, current); err != nil {
			return err
		}
		if err = tx.RemoveIdentity(u.ID); err != nil {
			return err
		}
		a.Version++
		if err = tx.SaveAccount(a); err != nil {
			return err
		}
		return tx.InvalidateActions(u.ID, "", time.Now())
	})
}
