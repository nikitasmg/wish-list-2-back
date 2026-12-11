//go:build integration

package persistent_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"main/internal/controller/restapi/middleware"
	v1 "main/internal/controller/restapi/v1"
	"main/internal/entity"
	"main/internal/repo/persistent"
	"main/internal/usecase"
	auth "main/internal/usecase/auth"
)

func TestAuthVerifiedLegacyTelegramClaim(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateAuth(db))
	ctx := context.Background()
	uid := uuid.New()
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: uid, Username: "12345", Password: "12345"}))
	wid := uuid.New()
	require.NoError(t, db.Create(&persistent.WishlistModel{ID: wid, UserID: uid, Title: "Synthetic wishlist"}).Error)
	hash, err := bcrypt.GenerateFromPassword([]byte("OldPassword"), bcrypt.MinCost)
	require.NoError(t, err)
	passwordUID := uuid.New()
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: passwordUID, Username: "ordinary", Password: string(hash)}))
	require.Error(t, persistent.CheckAuthMigration(db))
	require.NoError(t, persistent.CheckAuthMigrationForVerifiedClaims(db))

	service, err := auth.New(persistent.NewAuthStore(db), auth.Config{AppURL: "http://localhost:3000", BotToken: "test-bot", LegacyTelegramMigration: true, LegacyJWTSecret: "test-secret"})
	require.NoError(t, err)
	raw, err := service.EnsureContext(ctx, "", "test")
	require.NoError(t, err)
	state, err := service.StartTelegram(ctx, raw, "login", "", "")
	require.NoError(t, err)
	input := usecase.TelegramAuthInput{ID: 12345, FirstName: "Friend", AuthDate: time.Now().Unix()}
	sign := func() {
		key := sha256.Sum256([]byte("test-bot"))
		mac := hmac.New(sha256.New, key[:])
		mac.Write([]byte("auth_date=" + strconv.FormatInt(input.AuthDate, 10) + "\nfirst_name=" + input.FirstName + "\nid=" + strconv.FormatInt(input.ID, 10)))
		input.Hash = hex.EncodeToString(mac.Sum(nil))
	}
	sign()
	oldToken := func(id uuid.UUID, username, key string, expires time.Time) string {
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{"id": id.String(), "username": username, "exp": expires.Unix()}).SignedString([]byte(key))
		require.NoError(t, err)
		return token
	}
	validJWT := oldToken(uid, "12345", "test-secret", time.Now().Add(time.Hour))
	assertUntouched := func() {
		var user persistent.UserModel
		require.NoError(t, db.First(&user, "id = ?", uid).Error)
		require.Equal(t, "12345", user.Password)
		for _, model := range []interface{}{&entity.AuthIdentity{}, &entity.AuthMigrationDecision{}, &entity.AuthAccount{}} {
			var count int64
			require.NoError(t, db.Model(model).Count(&count).Error)
			require.Zero(t, count)
		}
	}
	for _, token := range []string{"", oldToken(uuid.New(), "12345", "test-secret", time.Now().Add(time.Hour)), oldToken(uid, "other", "test-secret", time.Now().Add(time.Hour)), oldToken(uid, "12345", "wrong-secret", time.Now().Add(time.Hour)), oldToken(uid, "12345", "test-secret", time.Now().Add(-time.Hour))} {
		_, err = service.Telegram(ctx, raw, state, input, "test", token)
		require.ErrorIs(t, err, auth.ErrLegacyMigrationProof)
		assertUntouched()
	}
	input.Hash = "bad-signature"
	_, err = service.Telegram(ctx, raw, state, input, "test", validJWT)
	require.Error(t, err)
	assertUntouched()
	sign()
	_, err = service.Telegram(ctx, raw, "wrong-state", input, "test", validJWT)
	require.Error(t, err)
	assertUntouched()
	otherBrowser, err := service.EnsureContext(ctx, "", "other")
	require.NoError(t, err)
	_, err = service.Telegram(ctx, otherBrowser, state, input, "other", validJWT)
	require.Error(t, err)
	assertUntouched()
	_, _, err = service.Authenticate(ctx, validJWT)
	require.Error(t, err)

	app := fiber.New()
	app.Use("/api/v1", middleware.BrowserCSRF(service, []string{"http://localhost:3000"}))
	v1.NewAuthRouter(app, service, "", false)
	app.Get("/api/v1/private", middleware.SessionRequired(service), func(c *fiber.Ctx) error { return c.SendStatus(200) })
	private := httptest.NewRequest("GET", "/api/v1/private", nil)
	private.AddCookie(&http.Cookie{Name: "token", Value: validJWT})
	response, err := app.Test(private)
	require.NoError(t, err)
	require.Equal(t, 401, response.StatusCode)
	response.Body.Close()
	body, err := json.Marshal(map[string]interface{}{"state": state, "id": input.ID, "first_name": input.FirstName, "auth_date": input.AuthDate, "hash": input.Hash})
	require.NoError(t, err)
	request := func(csrf string) *http.Request {
		r := httptest.NewRequest("POST", "/api/v1/auth/telegram", bytes.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://localhost:3000")
		r.Header.Set("X-CSRF-Token", csrf)
		r.AddCookie(&http.Cookie{Name: middleware.ContextCookie, Value: raw})
		r.AddCookie(&http.Cookie{Name: "token", Value: validJWT})
		return r
	}
	response, err = app.Test(request(""))
	require.NoError(t, err)
	require.Equal(t, 403, response.StatusCode)
	response.Body.Close()
	assertUntouched()
	response, err = app.Test(request(auth.CSRF(raw)))
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, 200, response.StatusCode)
	newSession := ""
	clearedLegacy := false
	for _, cookie := range response.Cookies() {
		if cookie.Name == middleware.SessionCookie {
			newSession = cookie.Value
			require.True(t, cookie.HttpOnly)
		}
		if cookie.Name == "token" {
			clearedLegacy = cookie.Value == "" && cookie.Expires.Before(time.Now())
		}
	}
	require.True(t, clearedLegacy)
	require.NotEmpty(t, newSession)
	user, _, err := service.Authenticate(ctx, newSession)
	require.NoError(t, err)
	require.Equal(t, uid, user.ID)
	_, err = service.Telegram(ctx, raw, state, input, "test", validJWT)
	require.ErrorIs(t, err, auth.ErrInvalid)
	var decision entity.AuthMigrationDecision
	require.NoError(t, db.First(&decision, "user_id = ?", uid).Error)
	require.Equal(t, "telegram", decision.Kind)
	require.Equal(t, "12345", decision.Subject)
	require.Contains(t, decision.Evidence, "session_sha256=")
	require.NotContains(t, decision.Evidence, validJWT)
	require.NotContains(t, decision.Evidence, input.Hash)
	var users []persistent.UserModel
	require.NoError(t, db.Find(&users).Error)
	require.Len(t, users, 2)
	for _, u := range users {
		if u.ID == uid {
			require.Empty(t, u.Password)
		} else {
			require.Equal(t, string(hash), u.Password)
		}
	}
	var wishlist persistent.WishlistModel
	require.NoError(t, db.First(&wishlist, "id = ?", wid).Error)
	require.Equal(t, uid, wishlist.UserID)
	require.NoError(t, persistent.CheckAuthMigration(db))

	// An intentional unlink must not be undone by replaying the old cookie.
	require.NoError(t, db.Where("user_id = ?", uid).Delete(&entity.AuthIdentity{}).Error)
	state, err = service.StartTelegram(ctx, raw, "login", "", "", true)
	require.NoError(t, err)
	input.FirstName = "Friend updated"
	sign()
	_, err = service.Telegram(ctx, raw, state, input, "test", validJWT)
	require.ErrorIs(t, err, auth.ErrConflict)

	// The staged-startup exception never includes numeric password accounts.
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: uuid.New(), Username: "45678", Password: string(hash)}))
	require.Error(t, persistent.CheckAuthMigrationForVerifiedClaims(db))
	input.ID = 45678
	sign()
	_, err = service.Telegram(ctx, raw, state, input, "test", validJWT)
	require.Error(t, err)
	var count int64
	require.NoError(t, db.Model(&entity.AuthIdentity{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Where("username = ?", "45678").Delete(&persistent.UserModel{}).Error)
	require.NoError(t, persistent.NewUserRepo(db).Create(ctx, entity.User{ID: uuid.New(), Username: "ambiguous", Password: "unrecognised"}))
	require.Error(t, persistent.CheckAuthMigrationForVerifiedClaims(db))
}
