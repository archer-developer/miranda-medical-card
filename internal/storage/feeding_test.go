package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func fip(v int) *int { return &v }

func TestFeedingRepository_RoundTripsEveryType(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewFeedingRepository(newTestStore(t))
	at := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)
	end := at.Add(25 * time.Minute)

	breast, err := repo.Add(ctx, storage.Feeding{UserID: "kid", LoggedBy: "mom", Type: storage.FeedingTypeBreast, StartedAt: at, EndedAt: &end,
		BreastSide: storage.BreastSideBoth, LeftMinutes: fip(10), RightMinutes: fip(15)})
	require.NoError(t, err)
	require.Contains(t, breast.ID, "feed_")
	formula, err := repo.Add(ctx, storage.Feeding{UserID: "kid", Type: storage.FeedingTypeFormula, StartedAt: at.Add(3 * time.Hour),
		EatenMl: fip(0), OfferedMl: fip(120), FormulaName: "Nutrilon 1"})
	require.NoError(t, err)
	solids, err := repo.Add(ctx, storage.Feeding{UserID: "kid", Type: storage.FeedingTypeSolids, StartedAt: at.Add(6 * time.Hour),
		Foods: []storage.FeedingFood{{Food: "кабачок", EatenG: fip(40), FirstTime: true}, {Food: "яблоко"}}})
	require.NoError(t, err)

	got, err := repo.Get(ctx, breast.ID, "kid")
	require.NoError(t, err)
	require.Equal(t, "mom", got.LoggedBy)
	require.Equal(t, storage.BreastSideBoth, got.BreastSide)
	require.Equal(t, 10, *got.LeftMinutes)
	require.True(t, got.EndedAt.Equal(end))
	require.Nil(t, got.EatenMl)

	got, err = repo.Get(ctx, formula.ID, "kid")
	require.NoError(t, err)
	require.Equal(t, 0, *got.EatenMl, "eaten 0 (refused) must stay distinct from not stated")
	require.Equal(t, "kid", got.LoggedBy, "LoggedBy defaults to the owner")

	got, err = repo.Get(ctx, solids.ID, "kid")
	require.NoError(t, err)
	require.Equal(t, []storage.FeedingFood{{Food: "кабачок", EatenG: fip(40), FirstTime: true}, {Food: "яблоко"}}, got.Foods, "foods keep their order")

	list, err := repo.ListByUser(ctx, "kid", storage.DateRange{})
	require.NoError(t, err)
	require.Len(t, list, 3)
	require.Equal(t, storage.FeedingTypeBreast, list[0].Type, "oldest first")
	require.Len(t, list[2].Foods, 2, "ListByUser fills foods too")
	require.Empty(t, list[0].Foods)
}

func TestFeedingRepository_RemoveCascadesFoodsAndIsOwnerScoped(t *testing.T) {
	ctx := context.Background()
	store := newTestStore(t)
	repo := storage.NewFeedingRepository(store)
	f, err := repo.Add(ctx, storage.Feeding{UserID: "kid", Type: storage.FeedingTypeSolids, Foods: []storage.FeedingFood{{Food: "кабачок"}}})
	require.NoError(t, err)

	_, err = repo.Get(ctx, f.ID, "someone_else")
	require.ErrorIs(t, err, storage.ErrNotFound)
	require.NoError(t, repo.Remove(ctx, f.ID, "someone_else"))
	_, err = repo.Get(ctx, f.ID, "kid")
	require.NoError(t, err, "a non-owner's Remove must not delete")

	require.NoError(t, repo.Remove(ctx, f.ID, "kid"))
	_, err = repo.Get(ctx, f.ID, "kid")
	require.ErrorIs(t, err, storage.ErrNotFound)

	// A new feeding reusing nothing of the old one must not inherit its
	// foods — proves the cascade actually removed them.
	again, err := repo.Add(ctx, storage.Feeding{ID: f.ID, UserID: "kid", Type: storage.FeedingTypeSolids, Foods: []storage.FeedingFood{{Food: "груша"}}})
	require.NoError(t, err)
	got, err := repo.Get(ctx, again.ID, "kid")
	require.NoError(t, err)
	require.Equal(t, []storage.FeedingFood{{Food: "груша"}}, got.Foods)
}

func TestFeedingRepository_ListByUser_DateRange(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewFeedingRepository(newTestStore(t))
	for _, d := range []string{"2026-11-09", "2026-11-10", "2026-11-11"} {
		_, err := repo.Add(ctx, storage.Feeding{UserID: "kid", Type: storage.FeedingTypeWater, StartedAt: *mustDate(d), EatenMl: fip(30)})
		require.NoError(t, err)
	}
	got, err := repo.ListByUser(ctx, "kid", storage.DateRange{From: mustDate("2026-11-10"), To: mustDate("2026-11-11")})
	require.NoError(t, err)
	require.Len(t, got, 2)
}
