package santa

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"main/internal/entity"
	"main/internal/repo"
	"main/internal/usecase"
	mockrepo "main/mock/repo"
	"main/pkg/telegram"
)

type fakeMailer struct {
	to, subject, text string
	err               error
	calls             int
	// hook видит контекст отправки (дедлайн, отмена).
	hook func(context.Context)
}

func (f *fakeMailer) Send(ctx context.Context, to, subject, _, text string) error {
	if f.hook != nil {
		f.hook(ctx)
	}
	f.calls++
	f.to, f.subject, f.text = to, subject, text
	return f.err
}

type fakeTG struct {
	chatID int64
	text   string
	calls  int
	err    error
	// msgID — что SendMessage вернёт как message_id.
	msgID int64
}

func (f *fakeTG) SendMessage(_ context.Context, chatID int64, text string, _ []telegram.Button) (int64, error) {
	f.calls++
	f.chatID, f.text = chatID, text
	return f.msgID, f.err
}

var chNow = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

// channelUC — use case с фиксированным временем, комнатой slug "abcdefgh" и
// участником по токену "tok".
func channelUC(t *testing.T) (*santaUseCase, *mockrepo.MockSantaRepo, *fakeMailer, *fakeTG, entity.SantaRoom, entity.SantaParticipant) {
	t.Helper()
	sr := new(mockrepo.MockSantaRepo)
	ur := new(mockrepo.MockUserRepo)
	ml := &fakeMailer{}
	tg := &fakeTG{}
	uc := New(sr, ur, WithMailer(ml), WithTelegram(tg, "santa_namekni_bot")).(*santaUseCase)
	uc.now = func() time.Time { return chNow }
	room := entity.SantaRoom{ID: uuid.New(), Slug: "abcdefgh", Title: "Офис", Status: entity.SantaRoomOpen}
	p := entity.SantaParticipant{ID: uuid.New(), RoomID: room.ID, Name: "Аня", TokenHash: hashToken("tok")}
	sr.On("GetRoomBySlug", mock.Anything, "abcdefgh").Return(room, nil)
	sr.On("GetParticipantByToken", mock.Anything, room.ID, hashToken("tok")).Return(p, nil)
	return uc, sr, ml, tg, room, p
}

var tokAuth = usecase.SantaAuth{Token: "tok"}

func TestRequestEmailCode_SendsCodeAndStoresHash(t *testing.T) {
	uc, sr, ml, _, _, p := channelUC(t)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(entity.SantaEmailCode{}, repo.ErrNotFound)
	var stored entity.SantaEmailCode
	sr.On("SetEmail", mock.Anything, p.ID, "anna@example.com", mock.Anything).Run(func(a mock.Arguments) {
		stored = a.Get(3).(entity.SantaEmailCode)
	}).Return(nil)

	require.NoError(t, uc.RequestEmailCode(context.Background(), "abcdefgh", tokAuth, "  Anna@Example.COM "))
	assert.Equal(t, 1, ml.calls)
	assert.Equal(t, "anna@example.com", ml.to, "адрес хранится и используется в нижнем регистре")
	code := ml.subject[len(ml.subject)-6:]
	assert.Regexp(t, `^\d{6}$`, code)
	assert.Equal(t, hashEmailCode(p.ID, code), stored.CodeHash, "в базе хэш, а не код")
	assert.NotContains(t, stored.CodeHash, code)
	assert.Equal(t, chNow.Add(emailCodeTTL), stored.ExpiresAt)
	assert.Equal(t, chNow, stored.SentAt)
}

func TestRequestEmailCode_Cooldown(t *testing.T) {
	uc, sr, ml, _, _, p := channelUC(t)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(entity.SantaEmailCode{SentAt: chNow.Add(-30 * time.Second)}, nil)
	err := uc.RequestEmailCode(context.Background(), "abcdefgh", tokAuth, "a@example.com")
	assert.ErrorIs(t, err, usecase.ErrSantaTooSoon)
	assert.Equal(t, 0, ml.calls)
	sr.AssertNotCalled(t, "SetEmail", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestRequestEmailCode_BadAddress(t *testing.T) {
	uc, sr, _, _, _, _ := channelUC(t)
	for _, bad := range []string{"", "не адрес", "Аня <a@example.com>", "a@"} {
		err := uc.RequestEmailCode(context.Background(), "abcdefgh", tokAuth, bad)
		assert.ErrorIs(t, err, usecase.ErrSantaInvalid, bad)
	}
	sr.AssertNotCalled(t, "SetEmail", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestRequestEmailCode_Taken(t *testing.T) {
	uc, sr, ml, _, _, p := channelUC(t)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(entity.SantaEmailCode{}, repo.ErrNotFound)
	sr.On("SetEmail", mock.Anything, p.ID, "a@example.com", mock.Anything).Return(repo.ErrDuplicate)
	err := uc.RequestEmailCode(context.Background(), "abcdefgh", tokAuth, "a@example.com")
	assert.ErrorIs(t, err, usecase.ErrSantaEmailTaken)
	assert.Equal(t, 0, ml.calls)
}

func TestRequestEmailCode_SendFailureDropsCode(t *testing.T) {
	uc, sr, ml, _, _, p := channelUC(t)
	ml.err = errors.New("smtp down")
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(entity.SantaEmailCode{}, repo.ErrNotFound)
	sr.On("SetEmail", mock.Anything, p.ID, "a@example.com", mock.Anything).Return(nil)
	sr.On("DeleteEmailCode", mock.Anything, p.ID).Return(nil)
	err := uc.RequestEmailCode(context.Background(), "abcdefgh", tokAuth, "a@example.com")
	// Почтовый сервис лежит — это 503 с понятным текстом, а не «внутренняя ошибка».
	assert.ErrorIs(t, err, usecase.ErrSantaUnavailable)
	assert.NotContains(t, err.Error(), "smtp down")
	sr.AssertCalled(t, "DeleteEmailCode", mock.Anything, p.ID)
}

func TestRequestEmailCode_NotParticipant(t *testing.T) {
	uc, sr, _, _, room, _ := channelUC(t)
	sr.On("GetParticipantByToken", mock.Anything, room.ID, hashToken("other")).Return(entity.SantaParticipant{}, repo.ErrNotFound)
	err := uc.RequestEmailCode(context.Background(), "abcdefgh", usecase.SantaAuth{Token: "other"}, "a@example.com")
	assert.ErrorIs(t, err, usecase.ErrSantaNotFound)
}

func validCode(p entity.SantaParticipant, code string, attempts int) entity.SantaEmailCode {
	return entity.SantaEmailCode{ParticipantID: p.ID, CodeHash: hashEmailCode(p.ID, code), ExpiresAt: chNow.Add(5 * time.Minute), Attempts: attempts, SentAt: chNow}
}

func TestVerifyEmail_Success(t *testing.T) {
	uc, sr, _, _, room, p := channelUC(t)
	p.PendingEmail = "a@example.com"
	sr.ExpectedCalls = nil // перенастроить участника с адресом
	sr.On("GetRoomBySlug", mock.Anything, "abcdefgh").Return(room, nil)
	sr.On("GetParticipantByToken", mock.Anything, room.ID, hashToken("tok")).Return(p, nil)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(validCode(p, "123456", 0), nil)
	sr.On("IncEmailCodeAttempts", mock.Anything, p.ID, emailCodeAttempts).Return(true, nil)
	sr.On("VerifyEmail", mock.Anything, p.ID, hashEmailCode(p.ID, "123456"), chNow, mock.MatchedBy(func(n entity.SantaNotification) bool {
		return n.ParticipantID == p.ID && n.Kind == entity.SantaNotifyWelcome
	})).Return(nil)
	sr.On("CountParticipants", mock.Anything, []uuid.UUID{room.ID}).Return(map[uuid.UUID]int{room.ID: 1}, nil)
	uc.users.(*mockrepo.MockUserRepo).On("GetByID", mock.Anything, mock.Anything).Return(entity.User{}, repo.ErrNotFound)

	me, err := uc.VerifyEmail(context.Background(), "abcdefgh", tokAuth, " 123456 ")
	require.NoError(t, err)
	assert.True(t, me.Notify.Ready)
	assert.True(t, me.Notify.EmailVerified)
	assert.Equal(t, entity.SantaChannelEmail, me.Notify.Channel)
	assert.Equal(t, "a@example.com", me.Notify.Email)
	assert.Empty(t, me.Notify.PendingEmail)
	assert.False(t, me.Notify.EmailPending)
}

func TestVerifyEmail_WrongCodeCountsAttempt(t *testing.T) {
	uc, sr, _, _, _, p := channelUC(t)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(validCode(p, "123456", 1), nil)
	sr.On("IncEmailCodeAttempts", mock.Anything, p.ID, emailCodeAttempts).Return(true, nil)
	_, err := uc.VerifyEmail(context.Background(), "abcdefgh", tokAuth, "654321")
	assert.ErrorIs(t, err, usecase.ErrSantaInvalid)
	sr.AssertCalled(t, "IncEmailCodeAttempts", mock.Anything, p.ID, emailCodeAttempts)
	sr.AssertNotCalled(t, "VerifyEmail", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestVerifyEmail_LockedAfterFiveAttempts(t *testing.T) {
	uc, sr, _, _, _, p := channelUC(t)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(validCode(p, "123456", emailCodeAttempts), nil)
	sr.On("IncEmailCodeAttempts", mock.Anything, p.ID, emailCodeAttempts).Return(false, nil)
	_, err := uc.VerifyEmail(context.Background(), "abcdefgh", tokAuth, "123456")
	assert.ErrorIs(t, err, usecase.ErrSantaInvalid, "даже верный код после 5 попыток не принимается")
	sr.AssertNotCalled(t, "VerifyEmail", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestVerifyEmail_CodeReplacedMeanwhile(t *testing.T) {
	uc, sr, _, _, _, p := channelUC(t)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(validCode(p, "123456", 0), nil)
	sr.On("IncEmailCodeAttempts", mock.Anything, p.ID, emailCodeAttempts).Return(true, nil)
	sr.On("VerifyEmail", mock.Anything, p.ID, hashEmailCode(p.ID, "123456"), chNow, mock.Anything).Return(repo.ErrNotFound)
	_, err := uc.VerifyEmail(context.Background(), "abcdefgh", tokAuth, "123456")
	assert.ErrorIs(t, err, usecase.ErrSantaInvalid)
}

func TestVerifyEmail_Expired(t *testing.T) {
	uc, sr, _, _, _, p := channelUC(t)
	code := validCode(p, "123456", 0)
	code.ExpiresAt = chNow.Add(-time.Second)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(code, nil)
	_, err := uc.VerifyEmail(context.Background(), "abcdefgh", tokAuth, "123456")
	assert.ErrorIs(t, err, usecase.ErrSantaInvalid)
}

func TestVerifyEmail_NoCode(t *testing.T) {
	uc, sr, _, _, _, p := channelUC(t)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(entity.SantaEmailCode{}, repo.ErrNotFound)
	_, err := uc.VerifyEmail(context.Background(), "abcdefgh", tokAuth, "123456")
	assert.ErrorIs(t, err, usecase.ErrSantaInvalid)
}

func TestTelegramLink(t *testing.T) {
	uc, sr, _, _, _, p := channelUC(t)
	var link entity.SantaTgLink
	sr.On("CreateTgLink", mock.Anything, mock.Anything).Run(func(a mock.Arguments) {
		link = a.Get(1).(entity.SantaTgLink)
	}).Return(nil)

	url, err := uc.TelegramLink(context.Background(), "abcdefgh", tokAuth)
	require.NoError(t, err)
	assert.Regexp(t, `^https://t\.me/santa_namekni_bot\?start=[A-Za-z0-9_-]{43}$`, url)
	raw := url[len("https://t.me/santa_namekni_bot?start="):]
	assert.Equal(t, hashToken(raw), link.TokenHash, "в базе хэш токена")
	assert.Equal(t, p.ID, link.ParticipantID)
	assert.Equal(t, chNow.Add(tgLinkTTL), link.ExpiresAt)
}

func TestTelegramLink_NotConfigured(t *testing.T) {
	sr := new(mockrepo.MockSantaRepo)
	uc := New(sr, new(mockrepo.MockUserRepo))
	_, err := uc.TelegramLink(context.Background(), "abcdefgh", tokAuth)
	assert.ErrorIs(t, err, usecase.ErrSantaUnavailable)
}

func TestTelegramStart_Links(t *testing.T) {
	uc, sr, _, tg, _, p := channelUC(t)
	sr.On("LinkTelegram", mock.Anything, hashToken("RAW"), int64(77), chNow, mock.Anything).Run(func(a mock.Arguments) {
		welcome := a.Get(4).(func(entity.SantaParticipant) entity.SantaNotification)
		n := welcome(p)
		assert.Equal(t, entity.SantaNotifyWelcome, n.Kind)
		assert.Equal(t, p.ID, n.ParticipantID)
	}).Return(p, nil)
	require.NoError(t, uc.TelegramStart(context.Background(), 77, "RAW"))
	assert.Equal(t, 0, tg.calls, "приветствие уйдёт через очередь, не напрямую")
}

func TestTelegramStart_ExpiredLink(t *testing.T) {
	uc, sr, _, tg, _, _ := channelUC(t)
	sr.On("LinkTelegram", mock.Anything, hashToken("OLD"), int64(77), chNow, mock.Anything).Return(entity.SantaParticipant{}, repo.ErrNotFound)
	require.NoError(t, uc.TelegramStart(context.Background(), 77, "OLD"))
	assert.Equal(t, 1, tg.calls)
	assert.Equal(t, botLinkExpiredText(), tg.text)
}

func TestTelegramStart_ReplyFailureIsNotAnError(t *testing.T) {
	uc, sr, _, tg, _, _ := channelUC(t)
	tg.err = errors.New("telegram down")
	sr.On("LinkTelegram", mock.Anything, hashToken("OLD"), int64(77), chNow, mock.Anything).Return(entity.SantaParticipant{}, repo.ErrNotFound)
	assert.NoError(t, uc.TelegramStart(context.Background(), 77, "OLD"), "вебхук не должен отвечать 500 и провоцировать повтор")
	assert.Equal(t, 1, tg.calls)
}

func TestTelegramStart_NoToken(t *testing.T) {
	uc, sr, _, tg, _, _ := channelUC(t)
	require.NoError(t, uc.TelegramStart(context.Background(), 77, ""))
	assert.Equal(t, botHelloText(), tg.text)
	sr.AssertNotCalled(t, "LinkTelegram", mock.Anything, mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

func TestRequestEmailCode_MailerNotConfigured(t *testing.T) {
	sr := new(mockrepo.MockSantaRepo)
	uc := New(sr, new(mockrepo.MockUserRepo))
	err := uc.RequestEmailCode(context.Background(), "abcdefgh", tokAuth, "a@example.com")
	assert.ErrorIs(t, err, usecase.ErrSantaUnavailable)
	assert.Contains(t, err.Error(), "отправка почты пока не настроена")
	sr.AssertNotCalled(t, "SetEmail", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}

// Кулдаун — на участника; предел на адрес держит рассылку через новые
// вступления в комнаты.
func TestRequestEmailCode_PerAddressLimit(t *testing.T) {
	uc, sr, ml, _, _, p := channelUC(t)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(entity.SantaEmailCode{}, repo.ErrNotFound)
	sr.On("SetEmail", mock.Anything, p.ID, mock.Anything, mock.Anything).Return(nil)
	for i := 0; i < emailCodesPerHour; i++ {
		require.NoError(t, uc.RequestEmailCode(context.Background(), "abcdefgh", tokAuth, "victim@example.com"), "код %d", i+1)
	}
	err := uc.RequestEmailCode(context.Background(), "abcdefgh", tokAuth, "Victim@Example.com")
	assert.ErrorIs(t, err, usecase.ErrSantaEmailLimit)
	assert.Equal(t, emailCodesPerHour, ml.calls)

	require.NoError(t, uc.RequestEmailCode(context.Background(), "abcdefgh", tokAuth, "other@example.com"), "другой адрес не задет")

	uc.now = func() time.Time { return chNow.Add(emailQuotaWindow + time.Second) }
	require.NoError(t, uc.RequestEmailCode(context.Background(), "abcdefgh", tokAuth, "victim@example.com"), "через час снова можно")
}

func TestEmailQuota_SlidingWindowAndSweep(t *testing.T) {
	q := newEmailQuota(2, time.Hour)
	assert.True(t, q.take("a", chNow))
	assert.True(t, q.take("a", chNow.Add(30*time.Minute)))
	assert.False(t, q.take("a", chNow.Add(59*time.Minute)))
	assert.True(t, q.take("a", chNow.Add(61*time.Minute)), "первая отметка вышла из окна")
	assert.True(t, q.take("b", chNow))
	q.take("c", chNow.Add(3*time.Hour)) // чистка: у b не осталось отметок в окне
	_, kept := q.sent["b"]
	assert.False(t, kept)
}

func TestVerifyEmail_AddressTakenMeanwhile(t *testing.T) {
	uc, sr, _, _, _, p := channelUC(t)
	sr.On("GetEmailCode", mock.Anything, p.ID).Return(validCode(p, "123456", 0), nil)
	sr.On("IncEmailCodeAttempts", mock.Anything, p.ID, emailCodeAttempts).Return(true, nil)
	sr.On("VerifyEmail", mock.Anything, p.ID, hashEmailCode(p.ID, "123456"), chNow, mock.Anything).Return(repo.ErrDuplicate)
	_, err := uc.VerifyEmail(context.Background(), "abcdefgh", tokAuth, "123456")
	assert.ErrorIs(t, err, usecase.ErrSantaEmailTaken)
}

func TestNotifyView_PendingEmailKeepsReady(t *testing.T) {
	at := chNow
	v := notifyView(entity.SantaParticipant{
		Channel: entity.SantaChannelEmail, Email: "old@example.com", EmailVerifiedAt: &at, PendingEmail: "new@example.com",
	})
	assert.True(t, v.Ready)
	assert.True(t, v.EmailVerified)
	assert.True(t, v.EmailPending)
	assert.Equal(t, "old@example.com", v.Email)
	assert.Equal(t, "new@example.com", v.PendingEmail)
}

func TestSendRecoveryLink(t *testing.T) {
	for _, tc := range []string{"open", "drawn", "wrong owner", "wrong room", "unverified", "mail failure", "stale"} {
		t.Run(tc, func(t *testing.T) {
			sr := &mockrepo.MockSantaRepo{}
			mail := &fakeMailer{}
			uc := New(sr, nil, WithMailer(mail), WithPublicURL("https://santa.example/"))
			ctx := context.Background()
			owner := uuid.New()
			room := entity.SantaRoom{ID: uuid.New(), OwnerID: owner, Slug: "abcdefgh", Status: entity.SantaRoomOpen}
			if tc == "drawn" {
				room.Status = entity.SantaRoomDrawn
			}
			p := entity.SantaParticipant{ID: uuid.New(), RoomID: room.ID, Email: "ok@example.com", PendingEmail: "pending@example.com", EmailVerifiedAt: &chNow, TokenHash: "old"}
			sr.On("GetRoomByID", mock.Anything, room.ID).Return(room, nil)
			if tc == "wrong owner" {
				owner = uuid.New()
			}
			if tc == "wrong room" {
				p.RoomID = uuid.New()
			}
			if tc == "unverified" {
				p.EmailVerifiedAt = nil
			}
			if tc == "mail failure" {
				mail.err = errors.New("smtp down")
			}
			if tc != "wrong owner" {
				sr.On("GetParticipant", mock.Anything, p.ID).Return(p, nil)
			}
			if tc == "open" || tc == "drawn" || tc == "stale" {
				var writeErr error
				if tc == "stale" {
					writeErr = repo.ErrNotFound
				}
				sr.On("RotateParticipantToken", mock.Anything, p, mock.Anything).Run(func(a mock.Arguments) {
					require.Equal(t, p.Email, mail.to)
					token := regexp.MustCompile(`https://santa.example/r/abcdefgh#t=([A-Za-z0-9_-]{43})`).FindStringSubmatch(mail.text)
					require.Len(t, token, 2)
					assert.Equal(t, hashToken(token[1]), a.String(2))
				}).Return(writeErr).Once()
			}
			err := uc.SendRecoveryLink(ctx, owner, room.ID, p.ID)
			switch tc {
			case "open", "drawn":
				require.NoError(t, err)
				require.ErrorIs(t, uc.SendRecoveryLink(ctx, owner, room.ID, p.ID), usecase.ErrSantaRecoveryLimit)
				assert.Equal(t, 1, mail.calls)
			case "mail failure":
				assert.ErrorIs(t, err, usecase.ErrSantaUnavailable)
			case "stale":
				assert.ErrorIs(t, err, usecase.ErrSantaNotFound)
			default:
				require.Error(t, err)
				assert.Zero(t, mail.calls)
			}
			sr.AssertExpectations(t)
		})
	}
}

func TestLinkProfileWithGuestToken(t *testing.T) {
	uc, sr, _, _, room, p := channelUC(t)
	ctx := context.Background()
	user := uuid.New()
	auth := usecase.SantaAuth{UserID: &user, Token: "tok"}
	require.ErrorIs(t, uc.LinkProfile(ctx, room.Slug, tokAuth, p.ID, ""), usecase.ErrSantaNotFound)
	require.ErrorIs(t, uc.LinkProfile(ctx, room.Slug, auth, uuid.New(), ""), usecase.ErrSantaNotFound)
	sr.On("LinkProfile", mock.Anything, p, user, "", mock.MatchedBy(func(h string) bool { return h != "" && h != p.TokenHash }), chNow).Return(nil).Once()
	require.NoError(t, uc.LinkProfile(ctx, room.Slug, auth, p.ID, ""))
	sr.AssertExpectations(t)
}

func TestLinkProfileByVerifiedEmail(t *testing.T) {
	uc, sr, mail, _, room, p := channelUC(t)
	ctx := context.Background()
	user := uuid.New()
	p.Email = "anna@example.org"
	p.EmailVerifiedAt = &chNow
	sr.On("ProfileGuest", mock.Anything, room.ID, user).Return(p, nil)
	var stored string
	sr.On("SaveProfileCode", mock.Anything, p, mock.Anything, chNow.Add(emailCodeTTL)).Run(func(a mock.Arguments) { stored = a.String(2) }).Return(nil).Once()
	require.NoError(t, uc.RequestProfileCode(ctx, room.Slug, user))
	require.Equal(t, p.Email, mail.to)
	code := regexp.MustCompile("(?m)^[a-zA-Z0-9_-]{12}$").FindString(mail.text)
	require.NotEmpty(t, code)
	require.Equal(t, profileHash(user, p, code), stored)
	require.ErrorIs(t, uc.RequestProfileCode(ctx, room.Slug, user), usecase.ErrSantaRecoveryLimit)
	sr.On("LinkProfile", mock.Anything, p, user, stored, mock.Anything, chNow).Return(nil).Once()
	require.NoError(t, uc.LinkProfile(ctx, room.Slug, usecase.SantaAuth{UserID: &user}, uuid.Nil, code))
	sr.AssertNumberOfCalls(t, "LinkProfile", 1)
}
