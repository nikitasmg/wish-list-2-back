package present_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"

	"main/internal/entity"
	"main/internal/usecase"
	mockminio "main/mock/minio"
	mockrepo "main/mock/repo"
)

func TestGetReservationNames(t *testing.T) {
	for _, tc := range []struct {
		name        string
		viewer      uuid.UUID
		wishlistErr error
		presentsErr error
		wantErr     error
	}{
		{name: "owner", viewer: owner},
		{name: "other user", viewer: uuid.New(), wantErr: usecase.ErrForbidden},
		{name: "anonymous", viewer: uuid.Nil, wantErr: usecase.ErrForbidden},
		{name: "missing wishlist", viewer: owner, wishlistErr: errors.New("missing")},
		{name: "presents error", viewer: owner, presentsErr: errors.New("database unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pr := &mockrepo.MockPresentRepo{}
			wr := &mockrepo.MockWishlistRepo{}
			uc := newPresentUC(pr, wr, &mockminio.MockFileStorage{})
			wid, named, anonymous := uuid.New(), uuid.New(), uuid.New()
			wr.On("GetByID", mock.Anything, wid).Return(entity.Wishlist{ID: wid, UserID: owner}, tc.wishlistErr)
			if tc.viewer == owner && tc.wishlistErr == nil {
				pr.On("GetAllByWishlistID", mock.Anything, wid).Return([]entity.Present{
					{ID: named, Reserved: true, ReservedByName: "Аня"},
					{ID: anonymous, Reserved: true},
					{ID: uuid.New(), ReservedByName: "stale name"},
				}, tc.presentsErr)
			}
			got, err := uc.GetReservationNames(context.Background(), tc.viewer, wid)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
			} else if tc.wishlistErr != nil || tc.presentsErr != nil {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				assert.Equal(t, map[uuid.UUID]string{named: "Аня", anonymous: ""}, got)
			}
			if err != nil {
				assert.Nil(t, got)
			}
			pr.AssertExpectations(t)
			wr.AssertExpectations(t)
		})
	}
}
