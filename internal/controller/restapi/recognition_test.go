package restapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/stretchr/testify/require"

	"main/config"
)

func TestRecognitionAvailability(t *testing.T) {
	for _, tc := range []struct {
		env, account, token string
		want                bool
	}{
		{"development", " account ", " token ", true},
		{"development", "", "", false},
		{"production", "account", "token", true},
		{"production", "account", "  ", false},
		{"production", "", "token", false},
	} {
		app := fiber.New()
		t.Setenv("APP_ENV", tc.env)
		t.Setenv("CORS_ORIGIN", "http://localhost:3000")
		t.Setenv("CLOUDFLARE_ACCOUNT_ID", tc.account)
		t.Setenv("CLOUDFLARE_API_TOKEN", tc.token)
		cfg, err := config.LoadConfig()
		require.NoError(t, err)
		NewRouter(app, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
		res, err := app.Test(httptest.NewRequest("GET", "/api/v1/features/gift-recognition", nil))
		require.NoError(t, err)
		require.Equal(t, 200, res.StatusCode)
		var status map[string]any
		require.NoError(t, json.NewDecoder(res.Body).Decode(&status))
		res.Body.Close()
		require.Equal(t, map[string]any{"enabled": tc.want}, status)
		found := false
		for _, route := range app.GetRoutes() {
			if route.Method == fiber.MethodPost && route.Path == "/api/v1/presents/recognize" {
				found = true
			}
		}
		require.Equal(t, tc.want, found, "environment %q", tc.env)
	}
}
