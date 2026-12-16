package restapi

import (
	auth "main/internal/usecase/auth"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/compress"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"github.com/gofiber/fiber/v2/middleware/limiter"
	"github.com/gofiber/fiber/v2/middleware/logger"
	"github.com/gofiber/fiber/v2/middleware/recover"

	"main/config"
	"main/internal/controller/restapi/middleware"
	v1 "main/internal/controller/restapi/v1"
	"main/internal/usecase"
	"main/internal/usecase/recognition"
)

func NewRouter(
	app *fiber.App,
	cfg *config.Config,
	userUC usecase.UserUseCase,
	wishlistUC usecase.WishlistUseCase,
	presentUC usecase.PresentUseCase,
	uploadUC usecase.UploadUseCase,
	guestDataUC usecase.GuestDataUseCase,
	templateUC usecase.TemplateUseCase,
	santaUC usecase.SantaUseCase,
	authService *auth.Service,
) {
	// Do not log URLs/query strings: personal invitation links may contain secrets.
	app.Use(logger.New(logger.Config{Format: "${time} ${method} ${status} ${latency}\n"}))
	app.Use(func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "private, no-store")
		c.Set("Referrer-Policy", "no-referrer")
		return c.Next()
	})
	app.Use(compress.New())
	app.Use(cors.New(cors.Config{
		AllowOrigins: cfg.App.CORSOrigin,
		// If-Match несёт версию вишлиста при сохранении блоков и метаданных.
		// Без него браузер отрезает заголовок на preflight, и проверка версии
		// перестаёт работать именно там, где она нужна: фронт живёт на другом
		// поддомене, а падает это молча — запрос проходит, конфликт не ловится.
		// X-Santa-Token — секрет участника Тайного Санты без аккаунта.
		AllowHeaders:     "Origin, Content-Type, Accept, Authorization, X-Custom-Header, If-Match, X-Santa-Token, X-CSRF-Token, X-Expected-User-ID",
		AllowMethods:     "GET, POST, PUT, DELETE, OPTIONS, PATCH",
		AllowCredentials: true,
		ExposeHeaders:    "Content-Length, X-Knowledge-Base",
		MaxAge:           3600,
	}))
	app.Use(recover.New())
	app.Use(limiter.New(limiter.Config{
		Max:        10,
		Expiration: 1 * time.Second,
		// Вебхук бота защищён секретом; апдейты Telegram идут с немногих IP.
		Next: func(c *fiber.Ctx) bool { return c.Path() == "/api/v1/telegram/webhook" },
	}))
	app.Use("/api/v1", middleware.BrowserCSRF(authService, strings.Split(cfg.App.CORSOrigin, ",")))

	app.Get("/health", func(c *fiber.Ctx) error {
		return c.JSON(fiber.Map{"status": "ok"})
	})

	// До основного роутера: см. комментарий у NewSantaRouter.
	v1.NewAuthRouter(app, authService, cfg.Auth.CookieDomain, cfg.App.Env == "production")
	v1.NewSantaRouter(app, cfg.Auth.JWTSecret, cfg.Notify.TelegramWebhookSecret, santaUC, authService)
	// Наличие настройки проверяется при запуске API. В браузер передаём только флаг.
	recognitionEnabled := cfg.CloudflareAccountID != "" && cfg.CloudflareAPIToken != ""
	app.Get("/api/v1/features/gift-recognition", func(c *fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		return c.JSON(fiber.Map{"enabled": recognitionEnabled})
	})
	if recognitionEnabled {
		client := recognition.New(cfg.CloudflareAccountID, cfg.CloudflareAPIToken)
		v1.NewRecognitionRouter(app, authService, client.Recognize)
	}
	v1.NewRouter(app, cfg.Auth.JWTSecret, cfg.Auth.CookieDomain, cfg.App.Env == "production", userUC, wishlistUC, presentUC, uploadUC, guestDataUC, templateUC, authService)
}
