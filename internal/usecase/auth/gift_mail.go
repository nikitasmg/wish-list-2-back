package auth

import (
	"context"
	"errors"
	"github.com/google/uuid"
	"main/internal/entity"
	"main/internal/repo"
	"time"
)

// GiftMailRecipient is implemented by the persistent store; delivery fails closed.
type giftRecipients interface {
	GiftMailRecipient(entity.AuthMail) (string, error)
}

func (s *Service) QueueGift(tx repo.AuthStore, user, present, event uuid.UUID, kind string) error {
	recipientStore, ok := tx.(giftRecipients)
	if !ok {
		return ErrUnavailable
	}
	row := entity.AuthMail{ID: uuid.New(), UserID: user, GiftPresentID: &present, GiftEventID: &event, ExpiresAt: time.Now().Add(48 * time.Hour), NextAttemptAt: time.Now().Add(time.Minute)}
	to, err := recipientStore.GiftMailRecipient(row)
	if err != nil {
		return err
	}
	if to == "" {
		return nil
	}
	if len(s.cfg.MailKey) != 32 {
		return ErrUnavailable
	} // Persist mail even while SMTP is temporarily unavailable.
	kinds := map[string]string{"member_joined": "В сборе появился участник.", "member_left": "Участник вышел из сбора.", "organizer_changed": "У сбора изменился организатор.", "goal_changed": "Цель подарка обновлена.", "completed": "Сбор завершён: подарок куплен.", "cancelled": "Сбор отменён. Обсудите возврат переводов с организатором."}
	text, ok := kinds[kind]
	if !ok {
		return ErrInvalid
	}
	secret, err := NewSecret()
	if err != nil {
		return err
	}
	action := entity.AuthAction{ID: uuid.New(), UserID: &user, Hash: SecretHash(secret), Purpose: "gift_unsubscribe", ExpiresAt: time.Now().Add(90 * 24 * time.Hour)}
	if err = tx.SaveAction(action); err != nil {
		return err
	}
	row.Recipient = to
	row.Payload, err = s.encrypt(mailPayload{"Событие складчины — Просто намекни", text + "\nОткрыть сбор: " + s.cfg.AppURL + "/gifts/" + present.String() + "\nОтключить письма: " + s.cfg.AppURL + "/gift-unsubscribe#token=" + secret})
	if err != nil {
		return err
	}
	return tx.QueueMail(row)
}

// GET never consumes this token. It only permits disabling this category of mail.
func (s *Service) UnsubscribeGifts(ctx context.Context, token string) error {
	return s.store.Transact(ctx, func(tx repo.AuthStore) error {
		// AuthStore retries deadlocks and serializes repeated use of this restricted token.
		a, err := tx.Action(SecretHash(token))
		if errors.Is(err, repo.ErrNotFound) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
		if a.Purpose != "gift_unsubscribe" || a.UserID == nil || time.Now().After(a.ExpiresAt) {
			return ErrInvalid
		}
		if a.UsedAt != nil {
			return nil
		}
		if _, err = tx.User(*a.UserID); err != nil {
			return err
		}
		account, err := tx.Account(*a.UserID)
		if err != nil {
			return err
		}
		account.GiftEmailNotifications = false
		if err = tx.SaveAccount(account); err != nil {
			return err
		}
		now := time.Now()
		a.UsedAt = &now
		return tx.SaveAction(a)
	})
}
