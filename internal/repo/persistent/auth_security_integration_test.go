//go:build integration

package persistent_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"main/internal/controller/restapi/middleware"
	v1 "main/internal/controller/restapi/v1"
	"main/internal/entity"
	"main/internal/repo/persistent"
	"main/internal/usecase"
	auth "main/internal/usecase/auth"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

func authLinkToken(t *testing.T, body string) string {
	t.Helper()
	parts := strings.Split(body, "#token=")
	require.Len(t, parts, 2)
	token, err := url.QueryUnescape(strings.Split(strings.Split(parts[1], "\n")[0], "&")[0])
	require.NoError(t, err)
	return token
}
func TestAuthSettingsReauthResetAndRevocation(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	sender := &captureAuthMail{}
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", MailKey: bytes.Repeat([]byte{7}, 32), Mailer: sender})
	require.NoError(t, err)
	ctx := context.Background()
	hash, err := bcrypt.GenerateFromPassword([]byte("old"), bcrypt.DefaultCost)
	require.NoError(t, err)
	uid := uuid.New()
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: uid, Username: "legacy", Password: string(hash)}))
	current, err := service.Login(ctx, "legacy", "legacy", "old", "device one")
	require.NoError(t, err)
	second, err := service.Login(ctx, "legacy", "legacy", "old", "device two")
	require.NoError(t, err)
	notify := true
	_, err = service.Preferences(ctx, current.Secret, &notify, nil)
	require.ErrorIs(t, err, auth.ErrUnverified)
	grant, err := service.ReauthPassword(ctx, current.Secret, "old", "email")
	require.NoError(t, err)
	err = service.BeginEmail(ctx, second.Secret, "owner@example.org", grant)
	require.ErrorIs(t, err, auth.ErrReauth)
	require.NoError(t, service.BeginEmail(ctx, current.Secret, "owner@example.org", grant))
	require.Error(t, service.BeginEmail(ctx, current.Secret, "other@example.org", grant))
	require.NoError(t, service.DeliverOne(ctx))
	token := authLinkToken(t, sender.bodies[0])
	require.Error(t, service.ConfirmEmail(ctx, token, "A long forbidden password"))
	require.NoError(t, service.ConfirmEmail(ctx, token, ""))
	settings, err := service.Settings(ctx, current.Secret)
	require.NoError(t, err)
	require.True(t, settings.EmailVerified)
	require.False(t, settings.GiftEmailNotifications)
	settings, err = service.Preferences(ctx, current.Secret, &notify, nil)
	require.NoError(t, err)
	require.True(t, settings.GiftEmailNotifications)
	grant, err = service.ReauthPassword(ctx, current.Secret, "old", "password")
	require.NoError(t, err)
	changed, err := service.ChangePassword(ctx, current.Secret, "A brand new passphrase", grant)
	require.NoError(t, err)
	_, _, err = service.Authenticate(ctx, current.Secret)
	require.Error(t, err)
	_, _, err = service.Authenticate(ctx, second.Secret)
	require.Error(t, err)
	_, _, err = service.Authenticate(ctx, changed.Secret)
	require.NoError(t, err)
	require.NoError(t, service.Forgot(ctx, "owner@example.org"))
	for i := 0; i < 2; i++ {
		require.NoError(t, service.DeliverOne(ctx))
	}
	resetToken := ""
	for _, body := range sender.bodies {
		if strings.Contains(body, "/reset-password") {
			resetToken = authLinkToken(t, body)
		}
	}
	require.NotEmpty(t, resetToken)
	require.NoError(t, service.ResetPassword(ctx, resetToken, "Replacement recovery password"))
	require.Error(t, service.ResetPassword(ctx, resetToken, "Another recovery password"))
	_, _, err = service.Authenticate(ctx, changed.Secret)
	require.Error(t, err)
	_, err = service.Login(ctx, "email", "owner@example.org", "Replacement recovery password", "device three")
	require.NoError(t, err)
}
func TestAuthTelegramIdentityCannotClaimNumericLegacyLogin(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	ctx := context.Background()
	hash, _ := bcrypt.GenerateFromPassword([]byte("legacy password"), bcrypt.DefaultCost)
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: uuid.New(), Username: "12345", Password: string(hash)}))
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", BotToken: "test-bot"})
	require.NoError(t, err)
	raw, err := service.EnsureContext(ctx, "", "test")
	require.NoError(t, err)
	state, err := service.StartTelegram(ctx, raw, "login", "", "", true)
	require.NoError(t, err)
	input := usecase.TelegramAuthInput{ID: 12345, FirstName: "Friend", AuthDate: time.Now().Unix()}
	signTelegram := func(in *usecase.TelegramAuthInput) {
		key := sha256.Sum256([]byte("test-bot"))
		mac := hmac.New(sha256.New, key[:])
		mac.Write([]byte("auth_date=" + strconv.FormatInt(in.AuthDate, 10) + "\nfirst_name=" + in.FirstName + "\nid=" + strconv.FormatInt(in.ID, 10)))
		in.Hash = hex.EncodeToString(mac.Sum(nil))
	}
	signTelegram(&input)
	_, err = service.Telegram(ctx, raw, state, input, "test")
	require.ErrorIs(t, err, auth.ErrConflict)
	input.ID = 987654
	signTelegram(&input)
	created, err := service.Telegram(ctx, raw, state, input, "test")
	require.NoError(t, err)
	_, err = service.Telegram(ctx, raw, state, input, "test")
	require.Error(t, err)
	settings, err := service.Settings(ctx, created.Secret)
	require.NoError(t, err)
	require.True(t, settings.TelegramLinked)
	fresh, err := service.StartTelegram(ctx, raw, "login", "", "", true)
	require.NoError(t, err)
	_, err = service.Telegram(ctx, raw, fresh, input, "test")
	require.ErrorIs(t, err, auth.ErrInvalid)
	require.False(t, settings.HasPassword)
	// Known new Telegram identities must not make every next production restart fail.
	require.NoError(t, db.Where("username = ?", "12345").Delete(&persistent.UserModel{}).Error)
	require.NoError(t, persistent.CheckAuthMigration(db))
}
func TestAuthHTTPRejectsCSRFAndRevokedSessions(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	sender := &captureAuthMail{}
	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", MailKey: bytes.Repeat([]byte{7}, 32), Mailer: sender})
	require.NoError(t, err)
	app := fiber.New()
	app.Use("/api/v1", middleware.BrowserCSRF(service, []string{"http://localhost:3000"}))
	v1.NewAuthRouter(app, service, "", false)
	v1.NewSantaRouter(app, "guest-signing-key", "", nil, service)
	app.Get("/api/v1/private", middleware.SessionRequired(service), func(c *fiber.Ctx) error { return c.SendStatus(200) })
	app.Get("/api/v1/optional", middleware.SessionOptional(service), func(c *fiber.Ctx) error { return c.JSON(fiber.Map{"authenticated": c.Locals("authUser") != nil}) })
	response, err := app.Test(httptest.NewRequest("GET", "/api/v1/auth/csrf", nil))
	require.NoError(t, err)
	defer response.Body.Close()
	var csrf map[string]string
	require.NoError(t, json.NewDecoder(response.Body).Decode(&csrf))
	cookie := response.Cookies()[0]
	require.Equal(t, middleware.ContextCookie, cookie.Name)
	anonCookie := cookie
	require.True(t, cookie.HttpOnly)
	request := func(path, origin, token string, cookie *http.Cookie, body string) *http.Response {
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)
		req.Header.Set("X-CSRF-Token", token)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := app.Test(req)
		require.NoError(t, err)
		return res
	}
	payload := `{"displayName":"Owner","email":"owner@example.org","password":"A sufficiently long password","termsAccepted":true}`
	require.Equal(t, 403, request("/api/v1/auth/register", "http://foreign.example", csrf["csrfToken"], cookie, payload).StatusCode)
	require.Equal(t, 403, request("/api/v1/auth/register", "http://localhost:3000", "", cookie, payload).StatusCode)
	weakPayload := strings.Replace(payload, "A sufficiently long password", "all lowercase", 1)
	weakResponse := request("/api/v1/auth/register", "http://localhost:3000", csrf["csrfToken"], cookie, weakPayload)
	defer weakResponse.Body.Close()
	require.Equal(t, 422, weakResponse.StatusCode)
	var weakError map[string]string
	require.NoError(t, json.NewDecoder(weakResponse.Body).Decode(&weakError))
	require.Equal(t, "invalid", weakError["code"])
	require.Contains(t, weakError["error"], "не менее 8 символов")
	require.Contains(t, weakError["error"], "заглавную и строчную латинские буквы")
	registered := request("/api/v1/auth/register", "http://localhost:3000", csrf["csrfToken"], cookie, payload)
	require.Equal(t, 200, registered.StatusCode)
	var authBody map[string]any
	require.NoError(t, json.NewDecoder(registered.Body).Decode(&authBody))
	require.NotContains(t, authBody, "token")
	cookie = registered.Cookies()[0]
	newCSRF := authBody["csrfToken"].(string)
	checkReq := httptest.NewRequest("GET", "/api/v1/auth/csrf", nil)
	checkReq.AddCookie(cookie)
	checkRes, e := app.Test(checkReq)
	require.NoError(t, e)
	for _, set := range checkRes.Cookies() {
		require.NotEqual(t, middleware.SessionCookie, set.Name, "GET csrf must not overwrite authentication from another tab")
	}
	require.Equal(t, 200, request("/api/v1/auth/logout", "http://localhost:3000", newCSRF, cookie, `{}`).StatusCode)
	for _, path := range []string{"/api/v1/private", "/api/v1/santa/rooms"} {
		req := httptest.NewRequest("GET", path, nil)
		req.AddCookie(cookie)
		res, e := app.Test(req)
		require.NoError(t, e)
		require.Equal(t, 401, res.StatusCode)
	}
	req := httptest.NewRequest("GET", "/api/v1/optional", nil)
	req.AddCookie(cookie)
	res, e := app.Test(req)
	require.NoError(t, e)
	var optional map[string]bool
	require.NoError(t, json.NewDecoder(res.Body).Decode(&optional))
	require.False(t, optional["authenticated"])
	for i := 0; i < 11; i++ {
		payload := `{"method":"legacy","identifier":"target","email":"vary` + strconv.Itoa(i) + `@example.org","password":"wrong"}`
		r := request("/api/v1/auth/login", "http://localhost:3000", csrf["csrfToken"], anonCookie, payload)
		if i < 10 {
			require.Equal(t, 401, r.StatusCode)
		} else {
			require.Equal(t, 429, r.StatusCode)
		}
	}
	req = httptest.NewRequest("GET", "/api/v1/private", nil)
	req.Header.Set("Authorization", "Bearer legacy-jwt")
	res, e = app.Test(req)
	require.NoError(t, e)
	require.Equal(t, 401, res.StatusCode)

}
