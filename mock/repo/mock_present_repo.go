package mockrepo

import (
	"context"

	"github.com/google/uuid"
	"github.com/stretchr/testify/mock"

	"main/internal/entity"
)

type MockPresentRepo struct {
	mock.Mock
}

func (m *MockPresentRepo) Create(ctx context.Context, present entity.Present) error {
	args := m.Called(ctx, present)
	return args.Error(0)
}

func (m *MockPresentRepo) CreateWithPool(ctx context.Context, present entity.Present, target int64) error {
	return m.Called(ctx, present, target).Error(0)
}

func (m *MockPresentRepo) GetByID(ctx context.Context, id uuid.UUID) (entity.Present, error) {
	args := m.Called(ctx, id)
	return args.Get(0).(entity.Present), args.Error(1)
}

func (m *MockPresentRepo) GetAllByWishlistID(ctx context.Context, wishlistID uuid.UUID) ([]entity.Present, error) {
	args := m.Called(ctx, wishlistID)
	return args.Get(0).([]entity.Present), args.Error(1)
}

func (m *MockPresentRepo) Update(ctx context.Context, present entity.Present) error {
	args := m.Called(ctx, present)
	return args.Error(0)
}

func (m *MockPresentRepo) Delete(ctx context.Context, id uuid.UUID) error {
	args := m.Called(ctx, id)
	return args.Error(0)
}

func (m *MockPresentRepo) ClearMain(ctx context.Context, wishlistID, exceptID uuid.UUID) error {
	return m.Called(ctx, wishlistID, exceptID).Error(0)
}

func (m *MockPresentRepo) Reorder(ctx context.Context, wishlistID uuid.UUID, ids []uuid.UUID) error {
	return m.Called(ctx, wishlistID, ids).Error(0)
}

func (m *MockPresentRepo) SetGifted(ctx context.Context, id uuid.UUID, gifted bool) error {
	return m.Called(ctx, id, gifted).Error(0)
}

func (m *MockPresentRepo) Reserve(ctx context.Context, id, guestID uuid.UUID, name string) (bool, error) {
	args := m.Called(ctx, id, guestID, name)
	return args.Bool(0), args.Error(1)
}

func (m *MockPresentRepo) Release(ctx context.Context, id, guestID uuid.UUID) (bool, error) {
	args := m.Called(ctx, id, guestID)
	return args.Bool(0), args.Error(1)
}

func (m *MockPresentRepo) CountByWishlistID(ctx context.Context, wishlistID uuid.UUID) (int64, error) {
	args := m.Called(ctx, wishlistID)
	return args.Get(0).(int64), args.Error(1)
}

func (m *MockPresentRepo) SetGroupParticipation(ctx context.Context, id, guestID uuid.UUID, joining bool) error {
	return m.Called(ctx, id, guestID, joining).Error(0)
}
