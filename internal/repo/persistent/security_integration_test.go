//go:build integration

package persistent_test

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"main/internal/entity"
	"main/internal/repo/persistent"
)

func TestSecurity_ConcurrentGroupAndReservation(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, db.AutoMigrate(&persistent.GroupParticipationModel{}))
	ctx := context.Background()
	wr, pr := persistent.NewWishlistRepo(db), persistent.NewPresentRepo(db)
	wid := uuid.New()
	require.NoError(t, wr.Create(ctx, entity.Wishlist{ID: wid, Title: "Security test", UserID: uuid.New()}))
	id, a, b := uuid.New(), uuid.New(), uuid.New()
	// Two legacy participants have no attributable guest IDs and must be preserved.
	require.NoError(t, pr.Create(ctx, entity.Present{ID: id, WishlistID: wid, Type: "group", Title: "Group", ParticipantsCount: 2}))
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- pr.SetGroupParticipation(ctx, id, a, true) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	p, err := pr.GetByID(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 3, p.ParticipantsCount)
	require.NoError(t, pr.SetGroupParticipation(ctx, id, b, false))
	p, err = pr.GetByID(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 3, p.ParticipantsCount)
	require.NoError(t, pr.SetGroupParticipation(ctx, id, b, true))
	// An owner save based on an old read must not undo new guest participation.
	p.Title = "Edited"
	require.NoError(t, pr.Update(ctx, p))
	p, err = pr.GetByID(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 4, p.ParticipantsCount)
	require.NoError(t, pr.SetGroupParticipation(ctx, id, a, false))
	require.NoError(t, pr.SetGroupParticipation(ctx, id, a, false))
	p, err = pr.GetByID(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 3, p.ParticipantsCount)

	single := uuid.New()
	require.NoError(t, pr.Create(ctx, entity.Present{ID: single, WishlistID: wid, Type: "single", Title: "Single"}))
	results := make(chan bool, 2)
	for _, g := range []uuid.UUID{a, b} {
		wg.Add(1)
		go func(g uuid.UUID) {
			defer wg.Done()
			ok, e := pr.Reserve(ctx, single, g, "")
			if e != nil {
				t.Error(e)
			}
			results <- ok
		}(g)
	}
	wg.Wait()
	close(results)
	wins := 0
	for ok := range results {
		if ok {
			wins++
		}
	}
	require.Equal(t, 1, wins)
	stored, err := pr.GetByID(ctx, single)
	require.NoError(t, err)
	stranger := a
	if stored.ReservedByGuest == a.String() {
		stranger = b
	}
	ok, err := pr.Release(ctx, single, stranger)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, pr.Update(ctx, entity.Present{ID: single, WishlistID: wid, Type: "single", Title: "Edited"}))
	stored, err = pr.GetByID(ctx, single)
	require.NoError(t, err)
	require.True(t, stored.Reserved)
	// Exercise the documented rollback and re-apply on this disposable database.
	for _, file := range []string{"20261209_group_participation.down.sql", "20261209_group_participation.up.sql"} {
		sql, err := os.ReadFile("../../../docs/migrations/" + file)
		require.NoError(t, err)
		require.NoError(t, db.Exec(string(sql)).Error)
	}
	p, err = pr.GetByID(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 3, p.ParticipantsCount)

}

func TestSecurity_GuestListsAreScopedToPage(t *testing.T) {
	db := setupDB(t)
	require.NoError(t, db.AutoMigrate(&persistent.RSVPResponseModel{}, &persistent.GuestbookEntryModel{}, &persistent.PlaylistTrackModel{}, &persistent.PlaylistVoteModel{}, &persistent.PollChoiceModel{}, &persistent.PollGuestOptionModel{}))
	ctx := context.Background()
	r := persistent.NewGuestDataRepo(db)
	a, b := uuid.New(), uuid.New()
	// Attacker has copied a block ID into their own page.
	for _, id := range []uuid.UUID{a, b} {
		require.NoError(t, r.UpsertRSVP(ctx, entity.RSVPResponse{ID: uuid.New(), WishlistID: id, BlockID: "copied-block", GuestID: uuid.New(), Name: id.String()}))
		require.NoError(t, r.CreateGuestbookEntry(ctx, entity.GuestbookEntry{ID: uuid.New(), Text: id.String()}, id, "copied-block", uuid.New()))
		_, err := r.CreateTrack(ctx, id, "copied-block", uuid.New(), id.String())
		require.NoError(t, err)
	}
	rows, err := r.ListRSVP(ctx, "copied-block", a)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, a, rows[0].WishlistID)
	entries, err := r.ListGuestbook(ctx, "copied-block", uuid.Nil, true, a)
	require.NoError(t, err)
	require.Len(t, entries, 1)
	require.Equal(t, a.String(), entries[0].Text)
	for _, page := range []uuid.UUID{a, b} {
		require.NoError(t, r.ReplacePollChoices(ctx, page, "copied-block", uuid.New(), []string{"yes"}))
	}
	counts, _, err := r.CountPollChoices(ctx, "copied-block", uuid.Nil, a)
	require.NoError(t, err)
	require.Equal(t, 1, counts["yes"])
	tracks, err := r.ListTracks(ctx, "copied-block", uuid.Nil, a)
	require.NoError(t, err)
	require.Len(t, tracks, 1)
	require.Equal(t, a.String(), tracks[0].Title)
}
