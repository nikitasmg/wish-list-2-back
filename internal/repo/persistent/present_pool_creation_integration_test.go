//go:build integration

package persistent_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"main/internal/entity"
	"main/internal/repo/persistent"
	"main/internal/usecase"
	presentUC "main/internal/usecase/present"
	mockminio "main/mock/minio"
	mockrepo "main/mock/repo"
)

func TestPresentCreationWithPoolIsAtomicAndOwnerOnly(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, persistent.MigrateGifts(db))
	ctx := context.Background()
	owner, wid := uuid.New(), uuid.New()
	require.NoError(t, db.Create(&persistent.UserModel{ID: owner, Username: "synthetic-owner"}).Error)
	require.NoError(t, db.Create(&persistent.WishlistModel{ID: wid, UserID: owner, Title: "Synthetic"}).Error)
	pr := persistent.NewPresentRepo(db)
	uc := presentUC.New(pr, persistent.NewWishlistRepo(db), &mockminio.MockFileStorage{}, &mockrepo.MockPresentMetaRepo{})
	target := int64(123456)
	input := usecase.CreatePresentInput{Title: "Big dream", PoolTarget: &target}
	_, err := uc.Create(ctx, uuid.New(), wid, input)
	require.ErrorIs(t, err, usecase.ErrForbidden)
	for _, amount := range []int64{0, -1, entity.MaxGiftAmount + 1} {
		input.PoolTarget = &amount
		_, err = uc.Create(ctx, owner, wid, input)
		require.Error(t, err)
	}
	var count int64
	require.NoError(t, db.Model(&persistent.PresentModel{}).Count(&count).Error)
	require.Zero(t, count)
	input.PoolTarget = &target
	p, err := uc.Create(ctx, owner, wid, input)
	require.NoError(t, err)
	require.True(t, p.PoolConfigured)
	require.Equal(t, "single", p.Type)
	enabled, gotTarget, err := persistent.NewGiftStore(db, nil).Configuration(ctx, p.ID, owner)
	require.NoError(t, err)
	require.True(t, enabled)
	require.Equal(t, target, gotTarget)
	_, _, err = persistent.NewGiftStore(db, nil).Configuration(ctx, p.ID, uuid.New())
	require.ErrorIs(t, err, persistent.ErrGiftHidden)
	var members int64
	require.NoError(t, db.Model(&entity.GiftMember{}).Count(&members).Error)
	require.Zero(t, members)

	// Simulate failure inserting the configuration after inserting the present.
	failingID := uuid.New()
	require.NoError(t, db.Create(&entity.GiftPool{PresentID: failingID, Target: 1, Status: "open"}).Error)
	err = pr.CreateWithPool(ctx, entity.Present{ID: failingID, WishlistID: wid, Title: "Must roll back"}, target)
	require.Error(t, err)
	var missing persistent.PresentModel
	require.ErrorIs(t, db.First(&missing, "id = ?", failingID).Error, gorm.ErrRecordNotFound)

	ordinary, err := uc.Create(ctx, owner, wid, usecase.CreatePresentInput{Title: "Ordinary"})
	require.NoError(t, err)
	require.False(t, ordinary.PoolConfigured)
	require.NoError(t, db.Model(&entity.GiftPool{}).Where("present_id = ?", ordinary.ID).Count(&count).Error)
	require.Zero(t, count)
}
