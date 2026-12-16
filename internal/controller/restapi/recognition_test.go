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
		env  string
		key  string
		want bool
	}{
		{"development", "example-key", true},
		{"development", "", false},
		{"production", "example-key", true},
		{"production", "", false},
	} {
		app := fiber.New()
		cfg := &config.Config{App: config.AppConfig{Env: tc.env, CORSOrigin: "http://localhost:3000"}, NVIDIAKey: tc.key}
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
