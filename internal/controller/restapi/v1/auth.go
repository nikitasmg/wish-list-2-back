package v1

import (
	"errors"
	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/limiter"
	"github.com/google/uuid"
	"main/internal/controller/restapi/middleware"
	"main/internal/entity"
	"main/internal/repo"
	"main/internal/usecase"
	authUC "main/internal/usecase/auth"
	"strconv"
	"strings"
	"time"
)

type authHandler struct {
	service *authUC.Service
	domain  string
	secure  bool
}
type authBody struct {
	TermsAccepted          bool   `json:"termsAccepted"`
	Next                   string `json:"next"`
	Method                 string `json:"method"`
	Identifier             string `json:"identifier"`
	Password               string `json:"password"`
	DisplayName            string `json:"displayName"`
	Email                  string `json:"email"`
	Token                  string `json:"token"`
	ReauthToken            string `json:"reauthToken"`
	Purpose                string `json:"purpose"`
	Operation              string `json:"operation"`
	State                  string `json:"state"`
	GiftEmailNotifications *bool  `json:"giftEmailNotifications"`
	Version                *int   `json:"version"`
	ID                     int64  `json:"id"`
	FirstName              string `json:"first_name"`
	LastName               string `json:"last_name"`
	PhotoURL               string `json:"photo_url"`
	Username               string `json:"username"`
	AuthDate               int64  `json:"auth_date"`
	Hash                   string `json:"hash"`
}

func authError(c *fiber.Ctx, err error) error {
	status, code, message := 503, "unavailable", "сервис временно недоступен"
	switch {
	case errors.Is(err, authUC.ErrLegacyMigrationProof):
		status, code, message = 409, "legacy_migration_proof", authUC.ErrLegacyMigrationProof.Error()
	case errors.Is(err, authUC.ErrCredentials):
		status, code, message = 401, "credentials", authUC.ErrCredentials.Error()
	case errors.Is(err, authUC.ErrPasswordPolicy):
		status, code, message = 422, "invalid", authUC.PasswordPolicyMessage
	case errors.Is(err, authUC.ErrInvalid):
		status, code, message = 422, "invalid", authUC.ErrInvalid.Error()
	case errors.Is(err, authUC.ErrConflict) || errors.Is(err, repo.ErrDuplicate):
		status, code, message = 409, "conflict", authUC.ErrConflict.Error()
	case errors.Is(err, authUC.ErrReauth):
		status, code, message = 403, "reauth", authUC.ErrReauth.Error()
	case errors.Is(err, authUC.ErrConsentRequired):
		status, code, message = 403, "consent_required", authUC.ErrConsentRequired.Error()
	case errors.Is(err, authUC.ErrUnverified):
		status, code, message = 403, "email_unverified", authUC.ErrUnverified.Error()
	}
	return c.Status(status).JSON(fiber.Map{"error": message, "code": code})
}
func authUser(u entity.User) fiber.Map {
	return fiber.Map{"id": u.ID, "username": u.Username, "displayName": u.DisplayName, "avatar": u.Avatar}
}
func (h *authHandler) cookie(c *fiber.Ctx, name, value string, expiry time.Time) {
	c.Cookie(&fiber.Cookie{Name: name, Value: value, Path: "/", Domain: h.domain, Secure: h.secure, HTTPOnly: true, SameSite: "Lax", Expires: expiry})
}
func (h *authHandler) result(c *fiber.Ctx, r authUC.Result) error {
	if r.ReauthToken != "" {
		return c.JSON(fiber.Map{"reauthToken": r.ReauthToken, "purpose": r.Purpose})
	}
	h.cookie(c, middleware.SessionCookie, r.Secret, time.Now().Add(h.service.SessionLifetime()))
	h.cookie(c, "token", "", time.Now().Add(-time.Hour))
	h.cookie(c, middleware.ContextCookie, "", time.Now().Add(-time.Hour))
	return c.JSON(fiber.Map{"user": authUser(r.User), "csrfToken": authUC.CSRF(r.Secret), "purpose": r.Purpose})
}
func parseAuth(c *fiber.Ctx) (authBody, error) {
	var b authBody
	err := c.BodyParser(&b)
	if err != nil {
		return b, authUC.ErrInvalid
	}
	return b, nil
}
func authLimit(max int, period time.Duration, identity bool) fiber.Handler {
	return limiter.New(limiter.Config{Max: max, Expiration: period, KeyGenerator: func(c *fiber.Ctx) string {
		if !identity {
			return "auth/ip/" + c.IP()
		}
		b, _ := parseAuth(c)
		id := ""
		switch c.Route().Path {
		case "/api/v1/auth/login":
			id = b.Method + "/" + strings.ToLower(b.Identifier)
			if b.Method == "email" {
				id = b.Method + "/" + strings.ToLower(strings.TrimSpace(b.Identifier))
			}
		case "/api/v1/auth/register", "/api/v1/auth/email/resend", "/api/v1/auth/password/forgot", "/api/v1/users/me/email":
			id = strings.ToLower(strings.TrimSpace(b.Email))
		case "/api/v1/auth/email/confirm", "/api/v1/auth/password/reset":
			id = b.Token
		case "/api/v1/auth/telegram":
			id = strconv.FormatInt(b.ID, 10)
		default:
			if u, ok := c.Locals("authUser").(entity.User); ok {
				id = u.ID.String()
			} else {
				id = c.Cookies(middleware.SessionCookie)
				if id == "" {
					id = c.Cookies(middleware.ContextCookie)
				}
			}
		}
		if id == "" {
			id = c.IP()
		}
		return "auth/id/" + authUC.SecretHash(id)
	}, LimitReached: func(c *fiber.Ctx) error {
		return c.Status(429).JSON(fiber.Map{"error": "слишком много попыток — попробуйте позже", "code": "rate_limited"})
	}})
}
func authContext(c *fiber.Ctx) string {
	if raw, ok := c.Locals("csrfRaw").(string); ok {
		return raw
	}
	if raw := c.Cookies(middleware.SessionCookie); raw != "" {
		return raw
	}
	return c.Cookies(middleware.ContextCookie)
}
func NewAuthRouter(router fiber.Router, service *authUC.Service, domain string, secure bool) {
	h := &authHandler{service, domain, secure}
	a := router.Group("/api/v1/auth")
	a.Use(func(c *fiber.Ctx) error { c.Set("Cache-Control", "no-store"); return c.Next() })
	a.Get("/csrf", authLimit(60, time.Minute, false), func(c *fiber.Ctx) error {
		if raw := c.Cookies(middleware.SessionCookie); raw != "" {
			session, err := service.Session(c.Context(), raw)
			if err == nil && session.UserID != nil {
				return c.JSON(fiber.Map{"csrfToken": authUC.CSRF(raw)})
			}
			if err != nil && !errors.Is(err, authUC.ErrCredentials) {
				return authError(c, err)
			}
		}
		previous := c.Cookies(middleware.ContextCookie)
		raw, err := service.EnsureContext(c.Context(), previous, c.Get("User-Agent"))
		if err != nil {
			return authError(c, err)
		}
		if raw != previous {
			h.cookie(c, middleware.ContextCookie, raw, time.Now().Add(time.Hour))
		}
		return c.JSON(fiber.Map{"csrfToken": authUC.CSRF(raw)})
	})
	a.Post("/gift-unsubscribe", authLimit(30, time.Minute, false), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		if e = service.UnsubscribeGifts(c.Context(), b.Token); e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"ok": true})
	})
	a.Post("/login", authLimit(20, time.Minute, false), authLimit(10, 15*time.Minute, true), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		r, e := service.Login(c.Context(), b.Method, b.Identifier, b.Password, c.Get("User-Agent"))
		if e != nil {
			return authError(c, e)
		}
		return h.result(c, r)
	})
	a.Post("/register", authLimit(5, time.Hour, false), authLimit(3, 15*time.Minute, true), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		if !b.TermsAccepted {
			return authError(c, authUC.ErrConsentRequired)
		}
		r, e := service.Register(c.Context(), b.DisplayName, b.Email, b.Password, c.Get("User-Agent"), b.Next)
		if e != nil {
			return authError(c, e)
		}
		return h.result(c, r)
	})
	a.Post("/email/resend", authLimit(10, time.Hour, false), authLimit(3, 15*time.Minute, true), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		if e = service.Resend(c.Context(), b.Email); e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"message": "Если адрес ожидает подтверждения, письмо будет отправлено"})
	})
	a.Post("/email/confirm", authLimit(20, time.Minute, false), authLimit(20, 15*time.Minute, true), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		if e = service.ConfirmEmail(c.Context(), b.Token, b.Password); e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"message": "Почта подтверждена"})
	})
	a.Post("/password/forgot", authLimit(10, time.Hour, false), authLimit(3, 15*time.Minute, true), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		if e = service.Forgot(c.Context(), b.Email); e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"message": "Если для адреса доступно восстановление, письмо будет отправлено"})
	})
	a.Post("/password/reset", authLimit(20, time.Minute, false), authLimit(20, 15*time.Minute, true), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		if e = service.ResetPassword(c.Context(), b.Token, b.Password); e != nil {
			return authError(c, e)
		}
		h.cookie(c, middleware.SessionCookie, "", time.Now().Add(-time.Hour))
		return c.JSON(fiber.Map{"message": "Пароль изменён. Войдите заново"})
	})
	a.Post("/telegram/start", authLimit(20, time.Minute, false), authLimit(10, 15*time.Minute, true), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		state, e := service.StartTelegram(c.Context(), authContext(c), b.Purpose, b.Operation, b.ReauthToken, b.TermsAccepted)
		if e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"state": state})
	})
	a.Post("/telegram", authLimit(20, time.Minute, false), authLimit(10, 15*time.Minute, true), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		r, e := service.Telegram(c.Context(), authContext(c), b.State, usecase.TelegramAuthInput{ID: b.ID, FirstName: b.FirstName, LastName: b.LastName, PhotoURL: b.PhotoURL, Username: b.Username, AuthDate: b.AuthDate, Hash: b.Hash}, c.Get("User-Agent"), c.Cookies("token"))
		if e != nil {
			return authError(c, e)
		}
		return h.result(c, r)
	})
	a.Post("/logout", func(c *fiber.Ctx) error {
		if e := service.Logout(c.Context(), c.Cookies(middleware.SessionCookie)); e != nil {
			return authError(c, e)
		}
		h.cookie(c, middleware.SessionCookie, "", time.Now().Add(-time.Hour))
		h.cookie(c, "token", "", time.Now().Add(-time.Hour))
		h.cookie(c, middleware.ContextCookie, "", time.Now().Add(-time.Hour))
		return c.JSON(fiber.Map{"message": "Вы вышли из аккаунта"})
	})
	required := middleware.SessionRequired(service)
	a.Get("/sessions", required, func(c *fiber.Ctx) error {
		rows, e := service.Sessions(c.Context(), c.Cookies(middleware.SessionCookie))
		if e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"sessions": rows})
	})
	a.Delete("/sessions/:id", required, func(c *fiber.Ctx) error {
		id, e := uuid.Parse(c.Params("id"))
		if e != nil {
			return authError(c, authUC.ErrInvalid)
		}
		if e = service.Revoke(c.Context(), c.Cookies(middleware.SessionCookie), id, false); e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"message": "Сессия завершена"})
	})
	a.Post("/sessions/revoke-others", required, func(c *fiber.Ctx) error {
		if e := service.Revoke(c.Context(), c.Cookies(middleware.SessionCookie), uuid.Nil, true); e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"message": "Остальные сессии завершены"})
	})
	a.Post("/reauth/password", required, authLimit(10, 15*time.Minute, false), authLimit(10, 15*time.Minute, true), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		token, e := service.ReauthPassword(c.Context(), c.Cookies(middleware.SessionCookie), b.Password, b.Purpose)
		if e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"reauthToken": token})
	})
	a.Post("/telegram/unlink", required, func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		if e = service.UnlinkTelegram(c.Context(), c.Cookies(middleware.SessionCookie), b.ReauthToken); e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"message": "Telegram отвязан"})
	})
	p := router.Group("/api/v1/users/me", required)
	p.Use(func(c *fiber.Ctx) error { c.Set("Cache-Control", "no-store"); return c.Next() })
	p.Get("/security", func(c *fiber.Ctx) error {
		settings, e := service.Settings(c.Context(), c.Cookies(middleware.SessionCookie))
		if e != nil {
			return authError(c, e)
		}
		return c.JSON(settings)
	})
	p.Post("/email", authLimit(10, time.Hour, false), authLimit(3, 15*time.Minute, true), func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		if e = service.BeginEmail(c.Context(), c.Cookies(middleware.SessionCookie), b.Email, b.ReauthToken); e != nil {
			return authError(c, e)
		}
		return c.JSON(fiber.Map{"message": "Письмо подтверждения отправлено"})
	})
	p.Post("/password", func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		r, e := service.ChangePassword(c.Context(), c.Cookies(middleware.SessionCookie), b.Password, b.ReauthToken)
		if e != nil {
			return authError(c, e)
		}
		return h.result(c, r)
	})
	p.Patch("/notifications", func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		if b.GiftEmailNotifications == nil {
			return authError(c, authUC.ErrInvalid)
		}
		settings, e := service.Preferences(c.Context(), c.Cookies(middleware.SessionCookie), b.GiftEmailNotifications, nil)
		if e != nil {
			return authError(c, e)
		}
		return c.JSON(settings)
	})
	p.Post("/security-notice", func(c *fiber.Ctx) error {
		b, e := parseAuth(c)
		if e != nil {
			return authError(c, e)
		}
		if b.Version == nil {
			return authError(c, authUC.ErrInvalid)
		}
		settings, e := service.Preferences(c.Context(), c.Cookies(middleware.SessionCookie), nil, b.Version)
		if e != nil {
			return authError(c, e)
		}
		return c.JSON(settings)
	})
}
