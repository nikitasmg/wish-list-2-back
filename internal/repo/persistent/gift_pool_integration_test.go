//go:build integration

package persistent_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	v1 "main/internal/controller/restapi/v1"
	"main/internal/entity"
	"main/internal/repo"
	"main/internal/repo/persistent"
	auth "main/internal/usecase/auth"
)

type giftSender struct {
	to, body []string
	fail     bool
}

func (s *giftSender) Send(_ context.Context, to, subject, html, plain string) error {
	if s.fail {
		return errors.New("synthetic SMTP failure")
	}
	s.to = append(s.to, to)
	s.body = append(s.body, plain)
	return nil
}

type giftFixture struct {
	db                             *gorm.DB
	store                          *persistent.GiftStore
	service                        *auth.Service
	sender                         *giftSender
	owner, a, b, c, outsider, p, w uuid.UUID
}

func newGiftFixture(t *testing.T) giftFixture {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	require.NoError(t, persistent.MigrateGifts(db))
	f := giftFixture{db: db, owner: uuid.New(), a: uuid.New(), b: uuid.New(), c: uuid.New(), outsider: uuid.New(), p: uuid.New(), w: uuid.New(), sender: &giftSender{}}
	for i, id := range []uuid.UUID{f.owner, f.a, f.b, f.c, f.outsider} {
		require.NoError(t, db.Create(&persistent.UserModel{ID: id, Username: id.String(), DisplayName: []string{"Получатель", "Аня", "Борис", "Вера", "Гость"}[i]}).Error)
		email := id.String() + "@example.org"
		a := entity.AuthAccount{UserID: id, Email: &email, GiftEmailNotifications: true}
		if id == f.c {
			a.Email = nil
		}
		require.NoError(t, db.Create(&a).Error)
	}
	require.NoError(t, db.Create(&persistent.WishlistModel{ID: f.w, UserID: f.owner, Title: "Synthetic"}).Error)
	require.NoError(t, db.Create(&persistent.PresentModel{ID: f.p, WishlistID: f.w, Title: "Synthetic present", Type: "single"}).Error)
	var err error
	f.service, err = auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", MailKey: bytes.Repeat([]byte{9}, 32), Mailer: f.sender})
	require.NoError(t, err)
	f.store = persistent.NewGiftStore(db, f.service.QueueGift)
	require.NoError(t, f.store.Configure(context.Background(), f.p, f.owner, true, 100000))
	return f
}
func (f giftFixture) act(t *testing.T, user uuid.UUID, action string, amount int64, other uuid.UUID, chat string) *entity.GiftRoom {
	t.Helper()
	g, e := f.store.Act(context.Background(), f.p, user, action, amount, other, chat)
	require.NoError(t, e)
	return g
}
func TestGiftRolesPrivacyConcurrencyAndAmounts(t *testing.T) {
	f := newGiftFixture(t)
	ctx := context.Background()
	initial, err := persistent.NewPresentRepo(f.db).GetByID(ctx, f.p)
	require.NoError(t, err)
	initialJSON, err := json.Marshal(initial)
	require.NoError(t, err)
	reserved, err := persistent.NewPresentRepo(f.db).Reserve(ctx, f.p, uuid.New(), "Friend")
	require.NoError(t, err)
	require.False(t, reserved)
	for _, id := range []uuid.UUID{f.a, f.b, f.c} {
		f.act(t, id, "join", 0, uuid.Nil, "")
	}
	for _, action := range []string{"read", "join", "claim", "pledge", "confirm", "offer", "accept", "chat", "complete", "cancel", "leave"} {
		_, err := f.store.Act(ctx, f.p, f.owner, action, 100, f.a, "https://t.me/abcd")
		require.ErrorIs(t, err, persistent.ErrGiftHidden)
	}
	_, err = f.store.Act(ctx, f.p, f.outsider, "read", 0, uuid.Nil, "")
	require.ErrorIs(t, err, persistent.ErrGiftHidden)
	_, err = f.store.Act(ctx, f.p, f.c, "claim", 0, uuid.Nil, "")
	require.ErrorIs(t, err, persistent.ErrGiftConflict)
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, id := range []uuid.UUID{f.a, f.b} {
		wg.Add(1)
		go func(user uuid.UUID) {
			defer wg.Done()
			_, err := f.store.Act(ctx, f.p, user, "claim", 0, uuid.Nil, "")
			results <- err
		}(id)
	}
	wg.Wait()
	close(results)
	successes := 0
	for err := range results {
		if err == nil {
			successes++
		} else {
			require.ErrorIs(t, err, persistent.ErrGiftConflict)
		}
	}
	require.Equal(t, 1, successes)
	room := f.act(t, f.a, "read", 0, uuid.Nil, "")
	org := *room.Organizer
	other := f.a
	if other == org {
		other = f.b
	}
	f.act(t, other, "pledge", 33333, uuid.Nil, "")
	f.act(t, f.c, "pledge", 22222, uuid.Nil, "")
	f.act(t, org, "confirm", 12345, other, "")
	room = f.act(t, org, "confirm", 10000, f.c, "")
	require.EqualValues(t, 22345, room.Total)
	room = f.act(t, other, "read", 0, uuid.Nil, "")
	for _, m := range room.Members {
		if m.UserID != other {
			require.Nil(t, m.Pledged)
			require.Nil(t, m.Received)
		}
	}
	before := len(room.Members)
	f.act(t, other, "join", 0, uuid.Nil, "")
	require.Len(t, f.act(t, other, "read", 0, uuid.Nil, "").Members, before)
	_, err = f.store.Act(ctx, f.p, other, "confirm", 1, f.c, "")
	require.ErrorIs(t, err, persistent.ErrGiftHidden)
	_, err = f.store.Act(ctx, f.p, org, "confirm", 999999, other, "")
	require.ErrorIs(t, err, persistent.ErrGiftInvalid)
	_, err = f.store.Act(ctx, f.p, other, "pledge", 1, uuid.Nil, "")
	require.ErrorIs(t, err, persistent.ErrGiftInvalid)
	f.act(t, org, "chat", 0, uuid.Nil, "https://t.me/+abcdefghijk")
	_, err = f.store.Act(ctx, f.p, org, "chat", 0, uuid.Nil, "https://t.me.evil.org/chat")
	require.ErrorIs(t, err, persistent.ErrGiftInvalid)
	f.act(t, org, "offer", 0, other, "")
	require.Equal(t, org, *f.act(t, other, "read", 0, uuid.Nil, "").Organizer)
	_, err = f.store.Act(ctx, f.p, f.c, "accept", 0, uuid.Nil, "")
	require.ErrorIs(t, err, persistent.ErrGiftConflict)
	room = f.act(t, other, "accept", 0, uuid.Nil, "")
	require.Equal(t, other, *room.Organizer)
	_, err = f.store.Act(ctx, f.p, org, "cancel", 0, uuid.Nil, "")
	require.ErrorIs(t, err, persistent.ErrGiftHidden)
	// The old organizer loses access to others' individual amounts immediately.
	for _, m := range f.act(t, org, "read", 0, uuid.Nil, "").Members {
		if m.UserID != org {
			require.Nil(t, m.Pledged)
		}
	}
	// The owner's configuration response remains identical whether a room exists or not.
	enabled, target, err := f.store.Configuration(ctx, f.p, f.owner)
	require.NoError(t, err)
	require.True(t, enabled)
	require.EqualValues(t, 100000, target)
	current, err := persistent.NewPresentRepo(f.db).GetByID(ctx, f.p)
	require.NoError(t, err)
	currentJSON, err := json.Marshal(current)
	require.NoError(t, err)
	require.JSONEq(t, string(initialJSON), string(currentJSON))
	require.NoError(t, f.store.Configure(ctx, f.p, f.owner, false, 200000))
	_, err = f.store.Act(ctx, f.p, f.outsider, "join", 0, uuid.Nil, "")
	require.ErrorIs(t, err, persistent.ErrGiftHidden)
	f.act(t, other, "complete", 0, uuid.Nil, "")
	_, err = f.store.Act(ctx, f.p, f.c, "pledge", 1, uuid.Nil, "")
	require.ErrorIs(t, err, persistent.ErrGiftConflict)
	require.Equal(t, "completed", f.act(t, f.c, "read", 0, uuid.Nil, "").Status)
	// Existing public/owner present serialization never receives a pool field or participant count.
	p, err := persistent.NewPresentRepo(f.db).GetByID(ctx, f.p)
	require.NoError(t, err)
	require.Zero(t, p.ParticipantsCount)
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "organizer")
	require.NotContains(t, string(raw), "22345")
	require.NotContains(t, string(raw), "t.me")
}
func TestGiftNotificationsEligibilityRetryAndUnsubscribe(t *testing.T) {
	f := newGiftFixture(t)
	ctx := context.Background()
	for _, id := range []uuid.UUID{f.a, f.b, f.c} {
		f.act(t, id, "join", 0, uuid.Nil, "")
	}
	f.act(t, f.a, "claim", 0, uuid.Nil, "")
	var before int64
	require.NoError(t, f.db.Model(&entity.AuthMail{}).Count(&before).Error)
	f.act(t, f.b, "pledge", 98765, uuid.Nil, "")
	f.act(t, f.a, "confirm", 54321, f.b, "")
	f.act(t, f.a, "chat", 0, uuid.Nil, "https://t.me/+superSecretChat")
	var after int64
	require.NoError(t, f.db.Model(&entity.AuthMail{}).Count(&after).Error)
	require.Equal(t, before, after)
	// Leave before delivery; neither the owner, unverified user nor the departed user gets email.
	f.act(t, f.a, "confirm", 0, f.b, "")
	f.act(t, f.b, "leave", 0, uuid.Nil, "")
	newEmail := "new-address@example.org"
	require.NoError(t, f.db.Model(&entity.AuthAccount{}).Where("user_id = ?", f.a).Update("email", newEmail).Error)
	require.NoError(t, f.db.Model(&entity.AuthMail{}).Where("sent_at IS NULL").Update("next_attempt_at", time.Now().Add(-time.Minute)).Error)
	f.sender.fail = true
	var smtpErr error
	for i := 0; i < int(after)+2; i++ {
		if smtpErr = f.service.DeliverOne(ctx); smtpErr != nil {
			break
		}
	}
	require.ErrorContains(t, smtpErr, "synthetic SMTP failure")
	require.Empty(t, f.sender.to)
	f.sender.fail = false
	require.NoError(t, f.db.Model(&entity.AuthMail{}).Where("sent_at IS NULL").Update("next_attempt_at", time.Now().Add(-time.Minute)).Error)
	for i := 0; i < int(after)+10; i++ {
		if err := f.service.DeliverOne(ctx); err != nil {
			break
		}
	}
	require.NotEmpty(t, f.sender.to)
	for i, to := range f.sender.to {
		require.Equal(t, newEmail, to)
		require.NotContains(t, f.sender.body[i], "98765")
		require.NotContains(t, f.sender.body[i], "54321")
		require.NotContains(t, f.sender.body[i], "superSecretChat")
	}
	count := len(f.sender.to)
	require.Error(t, f.service.DeliverOne(ctx))
	require.Len(t, f.sender.to, count)
	token := strings.Split(strings.Split(f.sender.body[0], "#token=")[1], "\n")[0]
	f.act(t, f.c, "leave", 0, uuid.Nil, "") // queue one more event, then unsubscribe before delivery
	require.NoError(t, f.service.UnsubscribeGifts(ctx, token))
	require.NoError(t, f.service.UnsubscribeGifts(ctx, token))
	require.NoError(t, f.db.Model(&entity.AuthMail{}).Where("sent_at IS NULL").Update("next_attempt_at", time.Now().Add(-time.Minute)).Error)
	for i := 0; i < 10; i++ {
		if err := f.service.DeliverOne(ctx); err != nil {
			break
		}
	}
	require.Len(t, f.sender.to, count)
	// Cancellation is persisted even when the SMTP sender is failing.
	f.sender.fail = true
	require.Equal(t, "cancelled", f.act(t, f.a, "cancel", 0, uuid.Nil, "").Status)
}

type giftSession struct{ user uuid.UUID }

func (s giftSession) Authenticate(context.Context, string) (entity.User, entity.AuthSession, error) {
	return entity.User{ID: s.user}, entity.AuthSession{}, nil
}
func TestGiftHTTPRecipientCannotReadRoom(t *testing.T) {
	f := newGiftFixture(t)
	f.act(t, f.a, "join", 0, uuid.Nil, "")
	for _, user := range []uuid.UUID{f.owner, f.a} {
		app := fiber.New()
		v1.NewGiftRouter(app, f.store, giftSession{user})
		req := httptest.NewRequest("GET", "/api/v1/gifts/"+f.p.String(), nil)
		req.Header.Set("Cookie", "auth_session=synthetic")
		res, err := app.Test(req)
		require.NoError(t, err)
		if user == f.owner {
			require.Equal(t, 404, res.StatusCode)
		} else {
			require.Equal(t, 200, res.StatusCode)
		}
		require.Contains(t, res.Header.Get("Cache-Control"), "no-store")
		res.Body.Close()
	}
	app := fiber.New()
	v1.NewGiftRouter(app, f.store, nil)
	res, err := app.Test(httptest.NewRequest("GET", "/api/v1/gifts/"+f.p.String(), nil))
	require.NoError(t, err)
	require.Equal(t, 401, res.StatusCode)
	res.Body.Close()
}

func TestGiftQueueRollbackAndDeduplication(t *testing.T) {
	f := newGiftFixture(t)
	ctx := context.Background()
	broken := persistent.NewGiftStore(f.db, func(_ repo.AuthStore, _, _, _ uuid.UUID, _ string) error {
		return errors.New("synthetic queue failure")
	})
	_, err := broken.Act(ctx, f.p, f.a, "join", 0, uuid.Nil, "")
	require.Error(t, err)
	_, err = f.store.Act(ctx, f.p, f.a, "read", 0, uuid.Nil, "")
	require.ErrorIs(t, err, persistent.ErrGiftHidden)
	f.act(t, f.a, "join", 0, uuid.Nil, "")
	var row entity.AuthMail
	require.NoError(t, f.db.Where("gift_present_id = ?", f.p).First(&row).Error)
	row.ID = uuid.New()
	require.Error(t, f.db.Create(&row).Error)
	var count int64
	require.NoError(t, f.db.Model(&entity.AuthMail{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
