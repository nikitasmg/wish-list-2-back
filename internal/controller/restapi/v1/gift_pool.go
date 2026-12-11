package v1

import (
	"errors"
	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"main/internal/controller/restapi/middleware"
	"main/internal/entity"
	"main/internal/repo/persistent"
)

func NewGiftRouter(router fiber.Router, store *persistent.GiftStore, session middleware.SessionAuthenticator) {
	r := router.Group("/api/v1/gifts")
	r.Use(func(c *fiber.Ctx) error { c.Set("Cache-Control", "private, no-store"); return c.Next() })
	fail := func(c *fiber.Ctx, err error) error {
		status, message := 503, "сервис временно недоступен"
		switch {
		case errors.Is(err, persistent.ErrGiftHidden):
			status, message = 404, persistent.ErrGiftHidden.Error()
		case errors.Is(err, persistent.ErrGiftConflict):
			status, message = 409, err.Error()
		case errors.Is(err, persistent.ErrGiftInvalid):
			status, message = 422, err.Error()
		}
		return c.Status(status).JSON(fiber.Map{"error": message})
	}
	r.Use(middleware.SessionRequired(session))
	r.Get("/:id/config", func(c *fiber.Ctx) error {
		id, e := uuid.Parse(c.Params("id"))
		if e != nil {
			return fail(c, persistent.ErrGiftHidden)
		}
		enabled, target, e := store.Configuration(c.Context(), id, c.Locals("authUser").(entity.User).ID)
		if e != nil {
			return fail(c, e)
		}
		return c.JSON(fiber.Map{"enabled": enabled, "target": target})
	})
	r.Put("/:id/config", func(c *fiber.Ctx) error {
		id, e := uuid.Parse(c.Params("id"))
		if e != nil {
			return fail(c, persistent.ErrGiftHidden)
		}
		var b struct {
			Enabled bool  `json:"enabled"`
			Target  int64 `json:"target"`
		}
		if c.BodyParser(&b) != nil {
			return fail(c, persistent.ErrGiftInvalid)
		}
		e = store.Configure(c.Context(), id, c.Locals("authUser").(entity.User).ID, b.Enabled, b.Target)
		if e != nil {
			return fail(c, e)
		}
		return c.JSON(fiber.Map{"ok": true})
	})
	handle := func(c *fiber.Ctx) error {
		id, e := uuid.Parse(c.Params("id"))
		if e != nil {
			return fail(c, persistent.ErrGiftHidden)
		}
		action := "read"
		var b struct {
			Amount  int64     `json:"amount"`
			UserID  uuid.UUID `json:"userId"`
			ChatURL string    `json:"chatUrl"`
		}
		if c.Method() != "GET" {
			action = c.Params("action")
			if c.BodyParser(&b) != nil {
				return fail(c, persistent.ErrGiftInvalid)
			}
		}
		room, e := store.Act(c.Context(), id, c.Locals("authUser").(entity.User).ID, action, b.Amount, b.UserID, b.ChatURL)
		if e != nil {
			return fail(c, e)
		}
		return c.JSON(fiber.Map{"data": room})
	}
	r.Get("/:id", handle)
	r.Post("/:id/:action", handle)
}
