package v1_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	v1 "main/internal/controller/restapi/v1"
	"main/internal/entity"
	"main/internal/usecase"
)

func setupPresentApp(presentMock usecase.PresentUseCase) *fiber.App {
	app := fiber.New()
	app.Use(testSessionCookie)
	userMock := &MockUserUC{}
	wishlistMock := &MockWishlistUC{}
	uploadMock := &MockUploadUC{}
	v1.NewRouter(app, testSecret, "", false, userMock, wishlistMock, presentMock, uploadMock, &MockGuestDataUC{}, &MockTemplateUC{}, testSessionAuth{})
	return app
}

func TestReserve_AlreadyReserved(t *testing.T) {
	pm := &MockPresentUC{}
	app := setupPresentApp(pm)

	pid := uuid.New()
	pm.On("Reserve", mock.Anything, pid, mock.AnythingOfType("uuid.UUID"), "").Return(errors.New("упс... подарок уже был забронирован, пожалуйста перезагрузите страницу"))

	req := httptest.NewRequest(http.MethodPut, "/api/v1/presents/"+pid.String()+"/reserve", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	assert.Contains(t, result["error"].(string), "забронирован")
}

func TestReserve_Success(t *testing.T) {
	pm := &MockPresentUC{}
	app := setupPresentApp(pm)

	pid := uuid.New()
	pm.On("Reserve", mock.Anything, pid, mock.AnythingOfType("uuid.UUID"), "").Return(nil)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/presents/"+pid.String()+"/reserve", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	assert.Equal(t, true, result["data"])
}

func TestCreate_InvalidWishlistID(t *testing.T) {
	pm := &MockPresentUC{}
	app := setupPresentApp(pm)

	userID := uuid.New()
	token := makeTestToken(userID)

	body := bytes.NewBufferString("title=Gift")
	req := httptest.NewRequest(http.MethodPost, "/api/v1/wishlists/not-a-uuid/presents", body)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusBadRequest, resp.StatusCode)
}

func TestCreatePresentParsesPoolTargetAsIntegerKopecks(t *testing.T) {
	for _, value := range []string{"1500050", "", "0", "-1", "1.5", "10000000001"} {
		t.Run(value, func(t *testing.T) {
			pm := &MockPresentUC{}
			app := setupPresentApp(pm)
			uid, wid := uuid.New(), uuid.New()
			valid := value == "1500050" || value == ""
			if valid {
				pm.On("Create", mock.Anything, uid, wid, mock.MatchedBy(func(in usecase.CreatePresentInput) bool {
					return in.Title == "Gift" && ((value == "" && in.PoolTarget == nil) || (value != "" && in.PoolTarget != nil && *in.PoolTarget == 1500050))
				})).Return(entity.Present{ID: uuid.New()}, nil).Once()
			}
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			require.NoError(t, writer.WriteField("title", "Gift"))
			if value != "" {
				require.NoError(t, writer.WriteField("pool_target", value))
			}
			require.NoError(t, writer.Close())
			path := "/api/v1/wishlists/" + wid.String() + "/presents"
			if value != "" {
				path += "/with-pool"
			}
			req := httptest.NewRequest(http.MethodPost, path, &body)
			req.Header.Set("Content-Type", writer.FormDataContentType())
			req.Header.Set("Authorization", "Bearer "+makeTestToken(uid))
			resp, err := app.Test(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			if valid {
				require.Equal(t, 201, resp.StatusCode)
			} else {
				require.Equal(t, 400, resp.StatusCode)
			}
			pm.AssertExpectations(t)
		})
	}
}

func TestDelete_Success(t *testing.T) {
	pm := &MockPresentUC{}
	app := setupPresentApp(pm)

	userID := uuid.New()
	token := makeTestToken(userID)
	pid := uuid.New()
	wid := uuid.New()

	pm.On("Delete", mock.Anything, userID, wid, pid).Return(nil)

	req := httptest.NewRequest(
		http.MethodDelete,
		"/api/v1/wishlists/"+wid.String()+"/presents/"+pid.String(),
		nil,
	)
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	assert.Equal(t, true, result["data"])
}

// Маршрут брони теперь проходит через GuestIdentity: гость должен приезжать
// в usecase, иначе снять бронь сможет кто угодно.
func TestReserve_PassesGuestFromCookie(t *testing.T) {
	pm := &MockPresentUC{}
	app := setupPresentApp(pm)

	pid := uuid.New()
	var seen uuid.UUID
	pm.On("Reserve", mock.Anything, pid, mock.AnythingOfType("uuid.UUID"), "").
		Run(func(args mock.Arguments) { seen = args.Get(2).(uuid.UUID) }).
		Return(nil)

	req := httptest.NewRequest(http.MethodPut, "/api/v1/presents/"+pid.String()+"/reserve", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	require.Equal(t, fiber.StatusOK, resp.StatusCode)

	assert.NotEqual(t, uuid.Nil, seen, "в usecase должен приехать опознанный гость")

	var issued string
	for _, c := range resp.Cookies() {
		if c.Name == "guest_id" {
			issued = c.Value
		}
	}
	require.NotEmpty(t, issued, "гостю выдаётся кука, чтобы он смог снять свою бронь")
	assert.Contains(t, issued, seen.String())
}

func TestRelease_ForeignBookingIsForbidden(t *testing.T) {
	pm := &MockPresentUC{}
	app := setupPresentApp(pm)

	pid := uuid.New()
	pm.On("Release", mock.Anything, pid, mock.AnythingOfType("uuid.UUID")).
		Return(errors.New("снять бронь может только тот, кто её поставил"))

	req := httptest.NewRequest(http.MethodPut, "/api/v1/presents/"+pid.String()+"/release", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)

	assert.Equal(t, fiber.StatusForbidden, resp.StatusCode)
}

func TestAnonymousGiftCounterRetired(t *testing.T) {
	pm := &MockPresentUC{}
	app := setupPresentApp(pm)

	pid := uuid.New()

	req := httptest.NewRequest(http.MethodPut, "/api/v1/presents/"+pid.String()+"/join", nil)
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusGone, resp.StatusCode)

	var result map[string]interface{}
	json.NewDecoder(resp.Body).Decode(&result)
	assert.NotEmpty(t, result["error"])
	pm.AssertNotCalled(t, "Join", mock.Anything, mock.Anything)
}

// Бронь с подписью: «Анонимно» перекрывает имя, даже если его успели ввести.
func TestReserve_NameAndAnonymous(t *testing.T) {
	cases := []struct{ body, want string }{
		{`{"name":"Аня"}`, "Аня"},
		{`{"name":"Аня","anonymous":true}`, ""},
	}
	for _, tc := range cases {
		pm := &MockPresentUC{}
		app := setupPresentApp(pm)
		pid := uuid.New()
		pm.On("Reserve", mock.Anything, pid, mock.AnythingOfType("uuid.UUID"), tc.want).Return(nil)

		req := httptest.NewRequest(http.MethodPut, "/api/v1/presents/"+pid.String()+"/reserve", bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		require.NoError(t, err)
		assert.Equal(t, fiber.StatusOK, resp.StatusCode)
		pm.AssertExpectations(t)
	}
}

// Список подарков гостевой, но залогиненный владелец должен опознаваться:
// иначе usecase не скроет от него имена дарителей.
func TestGetAllPresents_PassesViewer(t *testing.T) {
	pm := &MockPresentUC{}
	app := setupPresentApp(pm)
	userID, wid := uuid.New(), uuid.New()
	pm.On("GetAllByWishlist", mock.Anything, wid, userID).Return([]entity.Present{}, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/wishlists/"+wid.String()+"/presents", nil)
	req.Header.Set("Authorization", "Bearer "+makeTestToken(userID))
	resp, err := app.Test(req)
	require.NoError(t, err)
	assert.Equal(t, fiber.StatusOK, resp.StatusCode)
	pm.AssertExpectations(t)
}
func TestReservationNames_ProtectedRoute(t *testing.T) {
	for _, tc := range []struct {
		name      string
		token     bool
		forbidden bool
		badID     bool
		status    int
	}{
		{name: "owner", token: true, status: fiber.StatusOK},
		{name: "anonymous", status: fiber.StatusUnauthorized},
		{name: "other user", token: true, forbidden: true, status: fiber.StatusForbidden},
		{name: "bad id", token: true, badID: true, status: fiber.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pm := &MockPresentUC{}
			app := setupPresentApp(pm)
			viewer, wid, pid := uuid.New(), uuid.New(), uuid.New()
			if tc.token && !tc.badID {
				var err error
				if tc.forbidden {
					err = usecase.ErrForbidden
				}
				pm.On("GetReservationNames", mock.Anything, viewer, wid).Return(map[uuid.UUID]string{pid: "Аня"}, err)
			}
			pathID := wid.String()
			if tc.badID {
				pathID = "invalid"
			}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/wishlists/"+pathID+"/reservations", nil)
			if tc.token {
				req.Header.Set("Authorization", "Bearer "+makeTestToken(viewer))
			}
			resp, err := app.Test(req)
			require.NoError(t, err)
			assert.Equal(t, tc.status, resp.StatusCode)
			if tc.status == fiber.StatusOK {
				var body struct {
					Data map[string]string `json:"data"`
				}
				require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
				assert.Equal(t, map[string]string{pid.String(): "Аня"}, body.Data)
				assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
			}
			pm.AssertExpectations(t)
		})
	}
}
