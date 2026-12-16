package v1

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/limiter"

	"main/internal/controller/restapi/middleware"
	"main/internal/controller/restapi/v1/response"
	"main/internal/usecase/recognition"
)

func NewRecognitionRouter(router fiber.Router, auth middleware.SessionAuthenticator, recognize func(context.Context, []byte) (recognition.Gift, error)) {
	router.Post("/api/v1/presents/recognize", middleware.SessionRequired(auth), func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		if !c.Is("jpeg") || c.Get("Content-Encoding") != "" {
			return c.Status(415).JSON(response.Error("Нужен скриншот в формате JPEG"))
		}
		return c.Next()
	}, limiter.New(limiter.Config{
		Max: 20, Expiration: 24 * time.Hour,
		KeyGenerator: func(c *fiber.Ctx) string {
			id, _ := getUserID(c)
			return id.String()
		},
		LimitReached: func(c *fiber.Ctx) error {
			return c.Status(429).JSON(response.Error("Достигнут лимит в 20 распознаваний за сутки"))
		},
	}), func(c *fiber.Ctx) error {
		gift, err := recognize(c.UserContext(), c.BodyRaw())
		switch {
		case errors.Is(err, recognition.ErrImage):
			return c.Status(400).JSON(response.Error("Не удалось прочитать скриншот. Попробуйте уменьшить область"))
		case errors.Is(err, recognition.ErrNoProduct):
			return c.Status(422).JSON(response.Error("Выделите одну карточку с названием товара и повторите"))
		case errors.Is(err, recognition.ErrBusy):
			return c.Status(503).JSON(response.Error("Сервис распознавания занят. Попробуйте позже"))
		case err != nil:
			return c.Status(502).JSON(response.Error("Не получилось распознать товар. Повторите попытку или заполните поля вручную"))
		default:
			return c.JSON(response.Data(gift))
		}
	})
}
