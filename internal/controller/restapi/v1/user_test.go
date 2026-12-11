package v1_test

import (
	"bytes"
	"encoding/json"

	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"

	"github.com/stretchr/testify/require"

	v1 "main/internal/controller/restapi/v1"

	"main/internal/usecase"
)

func setupUserApp(userMock usecase.UserUseCase) *fiber.App {
	app := fiber.New()
	app.Use(testSessionCookie)
	wishlistMock := &MockWishlistUC{}
	presentMock := &MockPresentUC{}
	uploadMock := &MockUploadUC{}
	v1.NewRouter(app, testSecret, "", false, userMock, wishlistMock, presentMock, uploadMock, &MockGuestDataUC{}, &MockTemplateUC{}, testSessionAuth{})
	return app
}

func TestUploadBulk_NoFiles(t *testing.T) {
	um := &MockUserUC{}
	app := setupUserApp(um)

	userID := uuid.New()
	token := makeTestToken(userID)

	// Create a multipart form with no "files" field — only a text field
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	writer.WriteField("other_field", "value")
	writer.Close()

	req := httptest.NewRequest(http.MethodPost, "/api/v1/upload/bulk", &buf)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", writer.FormDataContentType())

	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	assert.Contains(t, result["error"].(string), "files are required")
}
