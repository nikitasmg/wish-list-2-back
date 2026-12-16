package v1_test

import (
	"bytes"
	"context"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"main/internal/controller/restapi/v1"
	"main/internal/usecase/recognition"
)

func TestRecognizeRoute(t *testing.T) {
	app := fiber.New()
	app.Use(testSessionCookie)
	calls := 0
	v1.NewRecognitionRouter(app, testSessionAuth{}, func(_ context.Context, b []byte) (recognition.Gift, error) {
		calls++
		require.Equal(t, "photo", string(b))
		return recognition.Gift{Title: "Кружка"}, nil
	})
	post := func(token, mime string) int {
		req := httptest.NewRequest("POST", "/api/v1/presents/recognize", bytes.NewBufferString("photo"))
		req.Header.Set("Content-Type", mime)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := app.Test(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}
	require.Equal(t, 401, post("", "image/jpeg"))
	token := makeTestToken(uuid.New())
	require.Equal(t, 415, post(token, "image/svg+xml"))
	for i := 0; i < 20; i++ {
		require.Equal(t, 200, post(token, "image/jpeg"))
	}
	require.Equal(t, 429, post(token, "image/jpeg"))
	require.Equal(t, 200, post(makeTestToken(uuid.New()), "image/jpeg"))
	require.Equal(t, 21, calls)
}
