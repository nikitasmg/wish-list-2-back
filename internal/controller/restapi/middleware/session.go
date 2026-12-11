package middleware

import (
	"context"
	"crypto/subtle"
	"errors"
	"github.com/gofiber/fiber/v2"
	"main/internal/entity"
	auth "main/internal/usecase/auth"
	"strings"
)

const SessionCookie = "auth_session"
const ContextCookie = "auth_context"
const ExpectedUserHeader = "X-Expected-User-ID"

func checkExpectedUser(c *fiber.Ctx, current string) (bool, error) {
	expected := c.Get(ExpectedUserHeader)
	if expected == "" || expected == current {
		return true, nil
	}
	if current == "" {
		return false, c.Status(401).JSON(fiber.Map{"error": "требуется вход", "code": "unauthenticated"})
	}
	return false, c.Status(409).JSON(fiber.Map{"error": "в браузере открыт другой аккаунт", "code": "account_changed"})
}

type SessionAuthenticator interface {
	Authenticate(context.Context, string) (entity.User, entity.AuthSession, error)
}

func SessionRequired(service SessionAuthenticator) fiber.Handler {
	return sessionHandler(service, true)
}
func SessionOptional(service SessionAuthenticator) fiber.Handler {
	return sessionHandler(service, false)
}
func sessionHandler(service SessionAuthenticator, required bool) fiber.Handler {
	return func(c *fiber.Ctx) error {
		raw := c.Cookies(SessionCookie)
		if raw != "" && service != nil {
			u, session, err := service.Authenticate(c.Context(), raw)
			if err == nil {
				c.Locals("authUser", u)
				c.Locals("authSession", session)
				return c.Next()
			}
			if !errors.Is(err, auth.ErrCredentials) {
				return c.Status(503).JSON(fiber.Map{"error": "сервис временно недоступен", "code": "unavailable"})
			}
		}
		if required {
			return c.Status(401).JSON(fiber.Map{"error": "требуется вход", "code": "unauthenticated"})
		}
		return c.Next()
	}
}
func BrowserCSRF(service *auth.Service, origins []string) fiber.Handler {
	allowed := map[string]bool{}
	for _, o := range origins {
		allowed[strings.TrimSpace(o)] = true
	}
	denied := func(c *fiber.Ctx) error {
		return c.Status(403).JSON(fiber.Map{"error": "обновите страницу и повторите действие", "code": "csrf"})
	}
	return func(c *fiber.Ctx) error {
		if c.Method() == "GET" || c.Method() == "HEAD" || c.Method() == "OPTIONS" || c.Path() == "/api/v1/telegram/webhook" {
			return c.Next()
		}
		if !allowed[c.Get("Origin")] {
			return denied(c)
		}
		raw := c.Cookies(SessionCookie)
		header := c.Get("X-CSRF-Token")
		isLogout := c.Path() == "/api/v1/auth/logout"
		currentUser := ""
		chosen := ""
		if raw != "" {
			session, err := service.Session(c.Context(), raw)
			if err == nil && session.UserID != nil {
				chosen = raw
				currentUser = session.UserID.String()
			} else if err != nil && !errors.Is(err, auth.ErrCredentials) {
				return c.Status(503).JSON(fiber.Map{"error": "сервис временно недоступен", "code": "unavailable"})
			}
		}
		if chosen == "" && isLogout && raw != "" && subtle.ConstantTimeCompare([]byte(auth.CSRF(raw)), []byte(header)) == 1 {
			c.Locals("csrfRaw", raw)
			return c.Next()
		}
		if ok, err := checkExpectedUser(c, currentUser); !ok {
			return err
		}
		if chosen == "" {
			candidate := c.Cookies(ContextCookie)
			if candidate != "" {
				session, err := service.Session(c.Context(), candidate)
				if err == nil && session.UserID == nil {
					chosen = candidate
				} else if err != nil && !errors.Is(err, auth.ErrCredentials) {
					return c.Status(503).JSON(fiber.Map{"error": "сервис временно недоступен", "code": "unavailable"})
				}
			}
		}
		if chosen == "" || subtle.ConstantTimeCompare([]byte(auth.CSRF(chosen)), []byte(header)) != 1 {
			return denied(c)
		}
		c.Locals("csrfRaw", chosen)
		return c.Next()
	}
}
