package v1_test

import (
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	v1 "main/internal/controller/restapi/v1"
	"main/internal/entity"
	wishlistUC "main/internal/usecase/wishlist"
	mockminio "main/mock/minio"
	mockrepo "main/mock/repo"
)

func TestSecurityHTTP_PrivateBlocksAndForgedScope(t *testing.T) {
	owner, stranger, id := uuid.New(), uuid.New(), uuid.New()
	later := time.Now().Add(time.Hour)
	wr := &mockrepo.MockWishlistRepo{}
	wr.On("GetByID", mock.Anything, id).Return(entity.Wishlist{ID: id, UserID: owner, Blocks: []entity.Block{
		{ID: "public", Type: "rsvp", Data: json.RawMessage(`{}`)},
		{ID: "hidden", Type: "rsvp", Hidden: true, Data: json.RawMessage(`{"text":"PRIVATE-CONTENT"}`)},
		{ID: "secret", Type: "poll", RevealAt: &later, SecretMode: "timer", Data: json.RawMessage(`{"text":"SURPRISE-CONTENT"}`)},
	}}, nil)
	app := fiber.New()
	app.Use(testSessionCookie)
	gm := &MockGuestDataUC{}
	v1.NewRouter(app, testSecret, "", false, &MockUserUC{}, wishlistUC.New(wr, &mockminio.MockFileStorage{}), &MockPresentUC{}, &MockUploadUC{}, gm, &MockTemplateUC{}, testSessionAuth{})
	for _, viewer := range []uuid.UUID{uuid.Nil, stranger, owner} {
		req := httptest.NewRequest("GET", "/api/v1/wishlists/"+id.String(), nil)
		if viewer != uuid.Nil {
			req.Header.Set("Authorization", "Bearer "+makeTestToken(viewer))
		}
		res, err := app.Test(req)
		require.NoError(t, err)
		status := 200
		if viewer == uuid.Nil {
			status = 401
		} else if viewer != owner {
			status = 403
		}
		require.Equal(t, status, res.StatusCode)
		raw, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		res.Body.Close()
		if viewer == owner {
			require.Contains(t, string(raw), "PRIVATE-CONTENT")
		} else {
			require.NotContains(t, string(raw), "PRIVATE-CONTENT")
			require.NotContains(t, string(raw), "SURPRISE-CONTENT")
		}
	}
	for _, path := range []string{"hidden/rsvp", "secret/poll", "other-page-block/rsvp/summary"} {
		req := httptest.NewRequest("GET", "/api/v1/wishlists/"+id.String()+"/blocks/"+path, nil)
		if path == "other-page-block/rsvp/summary" {
			req.Header.Set("Authorization", "Bearer "+makeTestToken(owner))
		}
		res, err := app.Test(req)
		require.NoError(t, err)
		res.Body.Close()
		require.Equal(t, 403, res.StatusCode)
	}
	gm.AssertNotCalled(t, "OwnerRSVPSummary", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
}
