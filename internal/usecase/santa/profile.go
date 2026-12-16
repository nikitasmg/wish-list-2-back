package santa

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"main/internal/entity"
	"main/internal/repo"
	"main/internal/usecase"
)

func profileHash(userID uuid.UUID, p entity.SantaParticipant, code string) string {
	return hashToken(strings.Join([]string{"profile", userID.String(), p.ID.String(), p.TokenHash, p.Email, code}, ":"))
}

func (uc *santaUseCase) RequestProfileCode(ctx context.Context, slug string, userID uuid.UUID) error {
	room, err := uc.roomBySlug(ctx, slug)
	if err != nil {
		return err
	}
	p, err := uc.santa.ProfileGuest(ctx, room.ID, userID)
	if errors.Is(err, repo.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if uc.mailer == nil {
		return unavailable("отправка почты временно недоступна")
	}
	now := uc.now()
	if !uc.recoveryQuota.take(p.Email, now) {
		return usecase.ErrSantaRecoveryLimit
	}
	if !uc.emailQuota.take(p.Email, now) {
		return usecase.ErrSantaEmailLimit
	}
	raw, _, err := newToken()
	if err != nil {
		return err
	}
	code := raw[:12]
	if err = uc.santa.SaveProfileCode(ctx, p, profileHash(userID, p, code), now.Add(emailCodeTTL)); err != nil {
		return mapRoomWriteErr(err)
	}
	msg := compose("Тайный Санта — привязка игры к профилю", emailView{
		Heading: "Сохранить игру в профиле",
		Lines:   []string{"Комната «" + room.Title + "». Введите код в комнате в течение 15 минут. После привязки старая личная ссылка перестанет работать."},
		Quote:   code, Footer: "Никому не сообщайте код. Если вы не запрашивали привязку, проигнорируйте письмо.",
	}, "")
	if err = uc.mailer.Send(ctx, p.Email, msg.Subject, msg.HTML, msg.Text); err != nil {
		return unavailable("не удалось отправить письмо — попробуйте через минуту")
	}
	return nil
}

func (uc *santaUseCase) LinkProfile(ctx context.Context, slug string, auth usecase.SantaAuth, participantID uuid.UUID, code string) error {
	if auth.UserID == nil {
		return usecase.ErrSantaNotFound
	}
	room, err := uc.roomBySlug(ctx, slug)
	if err != nil {
		return err
	}
	var p entity.SantaParticipant
	var codeHash string
	code = strings.TrimSpace(code)
	switch {
	case code != "":
		p, err = uc.santa.ProfileGuest(ctx, room.ID, *auth.UserID)
		codeHash = profileHash(*auth.UserID, p, code)
	case auth.Token != "" && participantID != uuid.Nil:
		p, err = uc.santa.GetParticipantByToken(ctx, room.ID, hashToken(auth.Token))
		if err == nil && p.ID != participantID {
			return usecase.ErrSantaNotFound
		}
	default:
		return usecase.ErrSantaNotFound
	}
	if err != nil {
		return mapRoomWriteErr(err)
	}
	if p.UserID != nil {
		return usecase.ErrSantaAlreadyJoined
	}
	_, next, err := newToken()
	if err != nil {
		return err
	}
	err = uc.santa.LinkProfile(ctx, p, *auth.UserID, codeHash, next, uc.now())
	if errors.Is(err, repo.ErrDuplicate) {
		return usecase.ErrSantaAlreadyJoined
	}
	return mapRoomWriteErr(err)
}
