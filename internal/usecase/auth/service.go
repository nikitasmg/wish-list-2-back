package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"log"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"
	"main/internal/entity"
	"main/internal/repo"
	"main/internal/usecase"
	"main/pkg/mailer"
)

type Config struct {
	LegacyTelegramMigration bool
	LegacyJWTSecret         string
	AppURL                  string
	ReturnOrigins           []string
	MailKey                 []byte
	Mailer                  usecase.Mailer
	BotToken                string
	Absolute                time.Duration
	Idle                    time.Duration
}
type Service struct {
	store repo.AuthStore
	cfg   Config
	dummy []byte
}
type Result struct {
	Secret      string
	User        entity.User
	ReauthToken string
	Purpose     string
}
type Settings struct {
	UserID                 uuid.UUID `json:"userId"`
	LegacyLogin            string    `json:"legacyLogin,omitempty"`
	RegistrationPending    bool      `json:"registrationPending"`
	Email                  *string   `json:"email"`
	PendingEmail           *string   `json:"pendingEmail"`
	EmailVerified          bool      `json:"emailVerified"`
	HasPassword            bool      `json:"hasPassword"`
	TelegramLinked         bool      `json:"telegramLinked"`
	GiftEmailNotifications bool      `json:"giftEmailNotifications"`
	SecurityNoticeVersion  int       `json:"securityNoticeVersion"`
}
type SessionView struct {
	ID         uuid.UUID `json:"id"`
	Current    bool      `json:"current"`
	Browser    string    `json:"browser"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

func New(store repo.AuthStore, cfg Config) (*Service, error) {
	if cfg.LegacyTelegramMigration && (cfg.LegacyJWTSecret == "" || cfg.BotToken == "") {
		return nil, errors.New("legacy Telegram migration requires existing JWT_SECRET and BOT_TOKEN")
	}
	u, err := url.Parse(cfg.AppURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, errors.New("invalid auth application URL")
	}
	cfg.AppURL = strings.TrimRight(cfg.AppURL, "/")
	if cfg.Absolute == 0 {
		cfg.Absolute = 30 * 24 * time.Hour
	}
	if cfg.Idle == 0 {
		cfg.Idle = 14 * 24 * time.Hour
	}
	if cfg.Absolute < time.Hour || cfg.Idle < time.Minute || cfg.Idle > cfg.Absolute {
		return nil, errors.New("invalid session lifetime")
	}
	if len(cfg.MailKey) != 0 && len(cfg.MailKey) != 32 {
		return nil, errors.New("AUTH_MAIL_KEY must decode to 32 bytes")
	}
	dummy, err := bcrypt.GenerateFromPassword([]byte("dummy password for unknown accounts"), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	return &Service{store: store, cfg: cfg, dummy: dummy}, nil
}
func CSRF(secret string) string { return SecretHash("auth/csrf/" + secret) }
func (s *Service) issue(tx repo.AuthStore, user *uuid.UUID, browser string) (string, error) {
	raw, err := NewSecret()
	if err != nil {
		return "", err
	}
	now := time.Now()
	life := s.cfg.Absolute
	if user == nil {
		life = time.Hour
	}
	if len(browser) > 300 {
		browser = browser[:300]
	}
	row := entity.AuthSession{ID: uuid.New(), UserID: user, SecretHash: SecretHash(raw), CSRFHash: SecretHash(CSRF(raw)), CreatedAt: now, LastSeenAt: now, ExpiresAt: now.Add(life), Browser: browser}
	return raw, tx.SaveSession(row)
}
func (s *Service) Session(ctx context.Context, raw string) (entity.AuthSession, error) {
	var session entity.AuthSession
	err := s.store.Transact(ctx, func(tx repo.AuthStore) error {
		var err error
		session, err = tx.Session(SecretHash(raw))
		if errors.Is(err, repo.ErrNotFound) {
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		if !SessionValid(session.LastSeenAt, session.ExpiresAt, session.RevokedAt, time.Now(), s.cfg.Idle) {
			return ErrCredentials
		}
		if time.Since(session.LastSeenAt) > time.Minute {
			session.LastSeenAt = time.Now()
			return tx.SaveSession(session)
		}
		return nil
	})
	return session, err
}
func (s *Service) EnsureContext(ctx context.Context, raw, browser string) (string, error) {
	if raw != "" {
		row, err := s.Session(ctx, raw)
		if err == nil && row.UserID == nil {
			return raw, nil
		}
		if err != nil && !errors.Is(err, ErrCredentials) {
			return "", err
		}
	}
	var out string
	err := s.store.Transact(ctx, func(tx repo.AuthStore) error { var err error; out, err = s.issue(tx, nil, browser); return err })
	return out, err
}
func (s *Service) SessionLifetime() time.Duration { return s.cfg.Absolute }
func (s *Service) Authenticate(ctx context.Context, raw string) (entity.User, entity.AuthSession, error) {
	session, err := s.Session(ctx, raw)
	if err != nil {
		return entity.User{}, session, err
	}
	if session.UserID == nil {
		return entity.User{}, session, ErrCredentials
	}
	var user entity.User
	err = s.store.Transact(ctx, func(tx repo.AuthStore) error { var e error; user, e = tx.User(*session.UserID); return e })
	return user, session, err
}
func (s *Service) authorized(tx repo.AuthStore, raw string) (entity.User, entity.AuthAccount, entity.AuthSession, error) {
	session, err := tx.Session(SecretHash(raw))
	if errors.Is(err, repo.ErrNotFound) {
		return entity.User{}, entity.AuthAccount{}, session, ErrCredentials
	}
	if err != nil {
		return entity.User{}, entity.AuthAccount{}, session, err
	}
	if session.UserID == nil || !SessionValid(session.LastSeenAt, session.ExpiresAt, session.RevokedAt, time.Now(), s.cfg.Idle) {
		return entity.User{}, entity.AuthAccount{}, session, ErrCredentials
	}
	user, err := tx.User(*session.UserID)
	if err != nil {
		return user, entity.AuthAccount{}, session, err
	}
	a, err := tx.Account(user.ID)
	return user, a, session, err
}
func (s *Service) Login(ctx context.Context, method, identifier, password, browser string) (Result, error) {
	var out Result
	err := s.store.Transact(ctx, func(tx repo.AuthStore) error {
		var user entity.User
		var err error
		switch method {
		case "legacy":
			user, err = tx.LegacyUser(identifier)
			// Preserve exact historical values. The previous browser form lowercased input.
			if lower := strings.ToLower(identifier); errors.Is(err, repo.ErrNotFound) && lower != identifier {
				user, err = tx.LegacyUser(lower)
			}
		case "email":
			var email string
			email, err = NormalizeEmail(identifier)
			if err != nil {
				err = repo.ErrNotFound
			} else {
				var a entity.AuthAccount
				a, err = tx.EmailAccount(email, false)
				if err == nil {
					user, err = tx.User(a.UserID)
				}
			}
		default:
			return ErrCredentials
		}
		if errors.Is(err, repo.ErrNotFound) {
			_ = bcrypt.CompareHashAndPassword(s.dummy, []byte(password))
			return ErrCredentials
		}
		if err != nil {
			return err
		}
		if bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password)) != nil {
			return ErrCredentials
		}
		account, err := tx.Account(user.ID)
		if err != nil {
			return err
		}
		if method == "legacy" && (account.RegistrationPending || account.Origin != "") {
			return ErrCredentials
		}
		raw, err := s.issue(tx, &user.ID, browser)
		out = Result{Secret: raw, User: user}
		return err
	})
	return out, err
}
func (s *Service) Logout(ctx context.Context, raw string) error {
	return s.store.Transact(ctx, func(tx repo.AuthStore) error {
		session, err := tx.Session(SecretHash(raw))
		if errors.Is(err, repo.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		now := time.Now()
		session.RevokedAt = &now
		return tx.SaveSession(session)
	})
}
func (s *Service) Sessions(ctx context.Context, raw string) ([]SessionView, error) {
	out := []SessionView{}
	err := s.store.Transact(ctx, func(tx repo.AuthStore) error {
		user, _, current, err := s.authorized(tx, raw)
		if err != nil {
			return err
		}
		rows, err := tx.Sessions(user.ID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if SessionValid(row.LastSeenAt, row.ExpiresAt, row.RevokedAt, time.Now(), s.cfg.Idle) {
				out = append(out, SessionView{ID: row.ID, Current: row.ID == current.ID, Browser: row.Browser, CreatedAt: row.CreatedAt, LastSeenAt: row.LastSeenAt, ExpiresAt: row.ExpiresAt})
			}
		}
		return nil
	})
	return out, err
}
func (s *Service) Revoke(ctx context.Context, raw string, id uuid.UUID, others bool) error {
	return s.store.Transact(ctx, func(tx repo.AuthStore) error {
		user, _, current, err := s.authorized(tx, raw)
		if err != nil {
			return err
		}
		now := time.Now()
		if others {
			return tx.RevokeSessions(user.ID, current.ID, now)
		}
		rows, err := tx.Sessions(user.ID)
		if err != nil {
			return err
		}
		for _, row := range rows {
			if row.ID == id {
				row.RevokedAt = &now
				return tx.SaveSession(row)
			}
		}
		return ErrInvalid
	})
}
func (s *Service) settings(tx repo.AuthStore, user entity.User, a entity.AuthAccount) (Settings, error) {
	_, err := tx.UserIdentity(user.ID)
	if err != nil && !errors.Is(err, repo.ErrNotFound) {
		return Settings{}, err
	}
	legacyLogin := ""
	if a.Origin == "" && !a.RegistrationPending && PasswordConfigured(user.Password) {
		legacyLogin = user.Username
	}
	return Settings{UserID: user.ID, LegacyLogin: legacyLogin, RegistrationPending: a.RegistrationPending, Email: a.Email, PendingEmail: a.PendingEmail, EmailVerified: a.Email != nil, HasPassword: PasswordConfigured(user.Password), TelegramLinked: err == nil, GiftEmailNotifications: a.GiftEmailNotifications, SecurityNoticeVersion: a.SecurityNoticeVersion}, nil
}
func (s *Service) Settings(ctx context.Context, raw string) (Settings, error) {
	var out Settings
	err := s.store.Transact(ctx, func(tx repo.AuthStore) error {
		u, a, _, err := s.authorized(tx, raw)
		if err != nil {
			return err
		}
		out, err = s.settings(tx, u, a)
		return err
	})
	return out, err
}
func (s *Service) Preferences(ctx context.Context, raw string, notify *bool, notice *int) (Settings, error) {
	var out Settings
	err := s.store.Transact(ctx, func(tx repo.AuthStore) error {
		u, a, _, err := s.authorized(tx, raw)
		if err != nil {
			return err
		}
		if notify != nil {
			if *notify && a.Email == nil {
				return ErrUnverified
			}
			a.GiftEmailNotifications = *notify
		}
		if notice != nil {
			if *notice != 1 {
				return ErrInvalid
			}
			a.SecurityNoticeVersion = 1
		}
		if err = tx.SaveAccount(a); err != nil {
			return err
		}
		out, err = s.settings(tx, u, a)
		return err
	})
	return out, err
}
func validPurpose(p string) bool {
	return p == "email" || p == "password" || p == "telegram_link" || p == "telegram_unlink"
}
func (s *Service) action(tx repo.AuthStore, user *uuid.UUID, session uuid.UUID, purpose, target string, version int, life time.Duration) (string, error) {
	raw, err := NewSecret()
	if err != nil {
		return "", err
	}
	a := entity.AuthAction{ID: uuid.New(), UserID: user, SessionID: session, Hash: SecretHash(raw), Purpose: purpose, Target: target, Version: version, ExpiresAt: time.Now().Add(life)}
	return raw, tx.SaveAction(a)
}
func consume(tx repo.AuthStore, raw, purpose string, now time.Time) (entity.AuthAction, error) {
	a, err := tx.Action(SecretHash(raw))
	if errors.Is(err, repo.ErrNotFound) {
		return a, ErrInvalid
	}
	if err != nil {
		return a, err
	}
	if a.Purpose != purpose || a.UsedAt != nil || !now.Before(a.ExpiresAt) {
		return a, ErrInvalid
	}
	a.UsedAt = &now
	return a, tx.SaveAction(a)
}
func (s *Service) ReauthPassword(ctx context.Context, raw, password, purpose string) (string, error) {
	if !validPurpose(purpose) {
		return "", ErrInvalid
	}
	var out string
	err := s.store.Transact(ctx, func(tx repo.AuthStore) error {
		u, a, session, err := s.authorized(tx, raw)
		if err != nil {
			return err
		}
		if a.RegistrationPending {
			return ErrUnverified
		}
		if bcrypt.CompareHashAndPassword([]byte(u.Password), []byte(password)) != nil {
			return ErrCredentials
		}
		out, err = s.action(tx, &u.ID, session.ID, "reauth/"+purpose, "", a.Version, 10*time.Minute)
		return err
	})
	return out, err
}
func checkReauthHash(tx repo.AuthStore, hash, purpose string, u entity.User, a entity.AuthAccount, session entity.AuthSession, spend bool) error {
	grant, err := tx.Action(hash)
	if errors.Is(err, repo.ErrNotFound) {
		return ErrReauth
	}
	if err != nil {
		return err
	}
	if grant.Purpose != "reauth/"+purpose || grant.UsedAt != nil || !time.Now().Before(grant.ExpiresAt) || grant.UserID == nil || *grant.UserID != u.ID || grant.SessionID != session.ID || grant.Version != a.Version {
		return ErrReauth
	}
	if spend {
		now := time.Now()
		grant.UsedAt = &now
		return tx.SaveAction(grant)
	}
	return nil
}
func useReauth(tx repo.AuthStore, token, purpose string, u entity.User, a entity.AuthAccount, session entity.AuthSession) error {
	return checkReauthHash(tx, SecretHash(token), purpose, u, a, session, true)
}
func (s *Service) mailReady() bool { return s.cfg.Mailer != nil && len(s.cfg.MailKey) == 32 }

type mailPayload struct {
	Subject string
	Text    string
}

func (s *Service) encrypt(payload mailPayload) ([]byte, error) {
	block, err := aes.NewCipher(s.cfg.MailKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return nil, err
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(nonce, nonce, data, []byte("auth-mail-v1")), nil
}
func (s *Service) decrypt(data []byte) (mailPayload, error) {
	var p mailPayload
	block, err := aes.NewCipher(s.cfg.MailKey)
	if err != nil {
		return p, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return p, err
	}
	if len(data) < gcm.NonceSize() {
		return p, ErrInvalid
	}
	clear, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], []byte("auth-mail-v1"))
	if err != nil {
		return p, err
	}
	err = json.Unmarshal(clear, &p)
	return p, err
}
func (s *Service) queue(tx repo.AuthStore, user uuid.UUID, to, subject, text string, expiry time.Time, actionIDs ...uuid.UUID) error {
	if !s.mailReady() {
		return ErrUnavailable
	}
	payload, err := s.encrypt(mailPayload{subject, text})
	if err != nil {
		return err
	}
	row := entity.AuthMail{ID: uuid.New(), UserID: user, Recipient: to, Payload: payload, ExpiresAt: expiry, NextAttemptAt: time.Now()}
	if len(actionIDs) > 0 {
		row.ActionID = &actionIDs[0]
	}
	return tx.QueueMail(row)
}
func (s *Service) queueAction(tx repo.AuthStore, u entity.User, a entity.AuthAccount, session uuid.UUID, purpose, email string) error {
	if err := tx.InvalidateActions(u.ID, purpose, time.Now()); err != nil {
		return err
	}
	life := 24 * time.Hour
	path := "/verify-email"
	subject := "Подтвердите почту — Просто намекни"
	if purpose == "password_reset" {
		life = 30 * time.Minute
		path = "/reset-password"
		subject = "Восстановление доступа — Просто намекни"
	}
	token, err := s.action(tx, &u.ID, session, purpose, email, a.Version, life)
	if err != nil {
		return err
	}
	action, err := tx.Action(SecretHash(token))
	if err != nil {
		return err
	}
	return s.queue(tx, u.ID, email, subject, "Если вы запросили это действие, откройте ссылку и подтвердите его:\n"+s.cfg.AppURL+path+"#token="+(url.QueryEscape(token)+"&purpose="+purpose+"&next="+url.QueryEscape(a.RegistrationReturnTo))+"\nЕсли вы ничего не запрашивали, проигнорируйте письмо.", time.Now().Add(life), action.ID)
}
func (s *Service) Register(ctx context.Context, name, email, password, browser string, returnTo ...string) (Result, error) {
	var out Result
	email, err := NormalizeEmail(email)
	if err != nil {
		return out, err
	}
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 100 {
		return out, ErrInvalid
	}
	if err = ValidatePassword(password); err != nil {
		return out, err
	}
	if !s.mailReady() {
		return out, ErrUnavailable
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return out, err
	}
	err = s.store.Transact(ctx, func(tx repo.AuthStore) error {
		for _, pending := range []bool{false, true} {
			_, e := tx.EmailAccount(email, pending)
			if e == nil {
				return ErrConflict
			}
			if !errors.Is(e, repo.ErrNotFound) {
				return e
			}
		}
		u := entity.User{ID: uuid.New(), Username: "user_" + uuid.NewString(), Password: string(hash), DisplayName: name}
		if err := tx.CreateUser(u); err != nil {
			return err
		}
		now := time.Now()
		a := entity.AuthAccount{UserID: u.ID, Origin: "email", TermsAcceptedAt: &now, PendingEmail: &email, RegistrationPending: true}
		if len(returnTo) > 0 {
			a.RegistrationReturnTo = s.safeReturnTo(returnTo[0])
		}
		if err := tx.SaveAccount(a); err != nil {
			return err
		}
		raw, err := s.issue(tx, &u.ID, browser)
		if err != nil {
			return err
		}
		session, err := tx.Session(SecretHash(raw))
		if err != nil {
			return err
		}
		if err = s.queueAction(tx, u, a, session.ID, "registration", email); err != nil {
			return err
		}
		out = Result{Secret: raw, User: u}
		return nil
	})
	return out, err
}
func (s *Service) Resend(ctx context.Context, email string) error {
	email, err := NormalizeEmail(email)
	if err != nil {
		return nil
	}
	if !s.mailReady() {
		return ErrUnavailable
	}
	return s.store.Transact(ctx, func(tx repo.AuthStore) error {
		a, err := tx.EmailAccount(email, true)
		if errors.Is(err, repo.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if !a.RegistrationPending {
			return nil
		}
		u, err := tx.User(a.UserID)
		if err != nil {
			return err
		}
		return s.queueAction(tx, u, a, uuid.Nil, "registration", email)
	})
}
func (s *Service) BeginEmail(ctx context.Context, raw, email, grant string) error {
	email, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	if !s.mailReady() {
		return ErrUnavailable
	}
	return s.store.Transact(ctx, func(tx repo.AuthStore) error {
		u, a, session, err := s.authorized(tx, raw)
		if err != nil {
			return err
		}
		if a.RegistrationPending {
			a.PendingEmail = &email
			a.Version++
			if err = tx.SaveAccount(a); err != nil {
				return err
			}
			return s.queueAction(tx, u, a, session.ID, "registration", email)
		}
		if err = useReauth(tx, grant, "email", u, a, session); err != nil {
			return err
		}
		existing, e := tx.EmailAccount(email, false)
		if e == nil && existing.UserID != u.ID {
			return ErrConflict
		}
		if e != nil && !errors.Is(e, repo.ErrNotFound) {
			return e
		}
		if a.Email != nil && *a.Email == email {
			return ErrInvalid
		}
		a.PendingEmail = &email
		a.Version++
		if err = tx.SaveAccount(a); err != nil {
			return err
		}
		return s.queueAction(tx, u, a, session.ID, "email_link", email)
	})
}
func (s *Service) ConfirmEmail(ctx context.Context, token, password string) error {
	return s.store.Transact(ctx, func(tx repo.AuthStore) error {
		action, err := tx.Action(SecretHash(token))
		if errors.Is(err, repo.ErrNotFound) {
			return ErrInvalid
		}
		if err != nil {
			return err
		}
		if action.UserID == nil || (action.Purpose != "registration" && action.Purpose != "email_link") {
			return ErrInvalid
		}
		u, err := tx.User(*action.UserID)
		if err != nil {
			return err
		}
		a, err := tx.Account(u.ID)
		if err != nil {
			return err
		}
		action, err = consume(tx, token, action.Purpose, time.Now())
		if err != nil {
			return err
		}
		if a.PendingEmail == nil || *a.PendingEmail != action.Target || a.Version != action.Version {
			return ErrInvalid
		}
		if action.Purpose == "email_link" {
			source, e := tx.SessionByID(action.SessionID)
			if errors.Is(e, repo.ErrNotFound) {
				return ErrInvalid
			}
			if e != nil {
				return e
			}
			if source.UserID == nil || *source.UserID != u.ID || !SessionValid(source.LastSeenAt, source.ExpiresAt, source.RevokedAt, time.Now(), s.cfg.Idle) {
				return ErrInvalid
			}
		}
		old := a.Email
		if action.Purpose == "registration" {
			if !a.RegistrationPending {
				return ErrInvalid
			}
			if err = ValidatePassword(password); err != nil {
				return err
			}
			hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
			if err != nil {
				return err
			}
			if err = tx.SetPassword(u.ID, string(hash)); err != nil {
				return err
			}
			if err = tx.RevokeSessions(u.ID, uuid.Nil, time.Now()); err != nil {
				return err
			}
			if err = tx.RemoveIdentity(u.ID); err != nil {
				return err
			}
		} else if password != "" {
			return ErrInvalid
		}
		a.Email = &action.Target
		a.PendingEmail = nil
		a.RegistrationPending = false
		a.Version++
		if err = tx.SaveAccount(a); err != nil {
			if errors.Is(err, repo.ErrDuplicate) {
				return ErrConflict
			}
			return err
		}
		if err = tx.InvalidateActions(u.ID, "", time.Now()); err != nil {
			return err
		}
		if old != nil && *old != action.Target {
			return s.queue(tx, u.ID, *old, "Почта аккаунта изменена", "В вашем аккаунте Просто намекни изменён адрес почты. Если это сделали не вы, восстановите доступ через доступный способ входа.", time.Now().Add(24*time.Hour))
		}
		return nil
	})
}
func (s *Service) Forgot(ctx context.Context, email string) error {
	email, err := NormalizeEmail(email)
	if err != nil {
		return nil
	}
	if !s.mailReady() {
		return ErrUnavailable
	}
	return s.store.Transact(ctx, func(tx repo.AuthStore) error {
		a, err := tx.EmailAccount(email, false)
		if errors.Is(err, repo.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		u, err := tx.User(a.UserID)
		if err != nil {
			return err
		}
		if !PasswordConfigured(u.Password) {
			return nil
		}
		return s.queueAction(tx, u, a, uuid.Nil, "password_reset", email)
	})
}
func (s *Service) ResetPassword(ctx context.Context, token, password string) error {
	if err := ValidatePassword(password); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	return s.store.Transact(ctx, func(tx repo.AuthStore) error {
		action, err := consume(tx, token, "password_reset", time.Now())
		if err != nil {
			return err
		}
		if action.UserID == nil {
			return ErrInvalid
		}
		u, err := tx.User(*action.UserID)
		if err != nil {
			return err
		}
		a, err := tx.Account(u.ID)
		if err != nil {
			return err
		}
		if a.Email == nil || *a.Email != action.Target || a.Version != action.Version || !PasswordConfigured(u.Password) {
			return ErrInvalid
		}
		if err = tx.SetPassword(u.ID, string(hash)); err != nil {
			return err
		}
		a.Version++
		a.PendingEmail = nil
		if err = tx.SaveAccount(a); err != nil {
			return err
		}
		if err = tx.RevokeSessions(u.ID, uuid.Nil, time.Now()); err != nil {
			return err
		}
		if err = tx.InvalidateActions(u.ID, "", time.Now()); err != nil {
			return err
		}
		return s.queue(tx, u.ID, *a.Email, "Пароль изменён", "Пароль вашего аккаунта Просто намекни изменён. Все прежние сессии завершены.", time.Now().Add(24*time.Hour))
	})
}
func (s *Service) ChangePassword(ctx context.Context, raw, password, grant string) (Result, error) {
	var out Result
	if err := ValidatePassword(password); err != nil {
		return out, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return out, err
	}
	err = s.store.Transact(ctx, func(tx repo.AuthStore) error {
		u, a, current, err := s.authorized(tx, raw)
		if err != nil {
			return err
		}
		if a.Email == nil {
			return ErrUnverified
		}
		if err = useReauth(tx, grant, "password", u, a, current); err != nil {
			return err
		}
		if err = tx.SetPassword(u.ID, string(hash)); err != nil {
			return err
		}
		a.Version++
		a.PendingEmail = nil
		if err = tx.SaveAccount(a); err != nil {
			return err
		}
		if err = tx.InvalidateActions(u.ID, "", time.Now()); err != nil {
			return err
		}
		if err = tx.RevokeSessions(u.ID, uuid.Nil, time.Now()); err != nil {
			return err
		}
		secret, err := s.issue(tx, &u.ID, current.Browser)
		if err != nil {
			return err
		}
		if err = s.queue(tx, u.ID, *a.Email, "Пароль изменён", "Пароль аккаунта Просто намекни изменён. Остальные устройства вышли из аккаунта.", time.Now().Add(24*time.Hour)); err != nil {
			return err
		}
		out = Result{Secret: secret, User: u}
		return nil
	})
	return out, err
}
func (s *Service) DeliverOne(ctx context.Context) error {
	if !s.mailReady() {
		return ErrUnavailable
	}
	m, err := s.store.ClaimMail(time.Now())
	if err != nil {
		if !errors.Is(err, repo.ErrNotFound) {
			log.Print("auth_mail event=failed stage=claim")
		}
		return err
	}
	if m.GiftPresentID != nil {
		recipients, ok := s.store.(giftRecipients)
		if !ok {
			log.Print("auth_mail event=failed stage=gift_recipient")
			return ErrUnavailable
		}
		to, e := recipients.GiftMailRecipient(m)
		if e != nil {
			log.Print("auth_mail event=failed stage=gift_recipient")
			return e
		}
		if to == "" {
			now := time.Now()
			m.SentAt = &now
			m.Payload = nil
			if err := s.store.SaveMail(m); err != nil {
				log.Print("auth_mail event=failed stage=save")
				return err
			}
			log.Print("auth_mail event=skipped stage=gift_recipient")
			return nil
		}
		m.Recipient = to
	}
	p, err := s.decrypt(m.Payload)
	stage, code, timeout := "decrypt", 0, false
	if err == nil {
		err = s.cfg.Mailer.Send(ctx, m.Recipient, p.Subject, "<p>"+strings.ReplaceAll(html.EscapeString(p.Text), "\n", "<br>")+"</p>", p.Text)
		stage, code, timeout = mailer.FailureInfo(err)
	}
	if err != nil {
		log.Printf("auth_mail event=failed stage=%s smtp_code=%d timeout=%t attempt=%d exhausted=%t", stage, code, timeout, m.Attempts, m.Attempts >= 8)
	} else {
		// SMTP acceptance is not proof of inbox delivery.
		log.Print("auth_mail event=smtp_accepted")
	}
	now := time.Now()
	if err == nil {
		m.SentAt = &now
		m.Payload = nil
	} else {
		delay := time.Minute * time.Duration(1<<min(m.Attempts, 8))
		m.NextAttemptAt = now.Add(delay)
		if m.Attempts >= 8 {
			m.ExpiresAt = now
			m.Payload = nil
		}
	}
	if e := s.store.SaveMail(m); e != nil {
		log.Print("auth_mail event=failed stage=save")
		return e
	}
	return err
}
func (s *Service) RunMailer(ctx context.Context) {
	if !s.mailReady() {
		log.Printf("auth_mail event=disabled smtp_configured=%t key_configured=%t", s.cfg.Mailer != nil, len(s.cfg.MailKey) == 32)
	} else {
		log.Print("auth_mail event=worker_started")
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-tick.C:
			// Cleanup has its own budget so delivering mail does not repeatedly scan expired rows.
			if err := s.store.CleanupMail(ctx, now); err != nil {
				log.Print("auth_mail event=failed stage=cleanup")
			}
			for i := 0; i < 20; i++ {
				if err := s.DeliverOne(ctx); err != nil {
					break
				}
			}
		}
	}
}
func (s *Service) String() string { return fmt.Sprintf("auth service (session %s)", s.cfg.Absolute) }

func validTemplateID(id string) bool {
	if len(id) == 0 || len(id) > 80 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

func (s *Service) safeReturnTo(raw string) string {
	if raw == "" || strings.ContainsAny(raw, "\\\r\n\t") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return ""
	}
	base, err := url.Parse(s.cfg.AppURL)
	if err != nil {
		return ""
	}
	template := ""
	if u.Path == "/wishlist/create" {
		values := u.Query()["template"]
		if len(values) == 1 && validTemplateID(values[0]) {
			template = url.Values{"template": values}.Encode()
		}
	}
	if strings.HasPrefix(raw, "/") {
		if strings.HasPrefix(raw, "//") || strings.HasPrefix(u.Path, "//") {
			return ""
		}
		resolved := base.ResolveReference(u)
		if resolved.Host != base.Host || resolved.Scheme != base.Scheme {
			return ""
		}
		u.RawQuery = template
		u.ForceQuery = false
		u.Fragment = ""
		u.RawFragment = ""
		return u.String()
	}
	for _, allowed := range append([]string{s.cfg.AppURL}, s.cfg.ReturnOrigins...) {
		v, err := url.Parse(strings.TrimSpace(allowed))
		if err == nil && u.Scheme == v.Scheme && u.Host == v.Host && u.Host != "" {
			u.RawQuery = template
			u.ForceQuery = false
			u.Fragment = ""
			u.RawFragment = ""
			return u.String()
		}
	}
	return ""
}
