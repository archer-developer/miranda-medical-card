package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func TestDiaperRepository_RoundTripAndRange(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewDiaperRepository(newTestStore(t))
	at := time.Date(2026, 11, 10, 6, 0, 0, 0, time.UTC)

	dirty, err := repo.Add(ctx, storage.Diaper{UserID: "kid", LoggedBy: "mom", Type: storage.DiaperTypeDirty, ChangedAt: at,
		StoolColor: "green", StoolConsistency: "liquid", Note: "много"})
	require.NoError(t, err)
	require.Contains(t, dirty.ID, "diap_")
	_, err = repo.Add(ctx, storage.Diaper{UserID: "kid", Type: storage.DiaperTypeWet, ChangedAt: at.Add(3 * time.Hour)})
	require.NoError(t, err)
	_, err = repo.Add(ctx, storage.Diaper{UserID: "other", Type: storage.DiaperTypeWet, ChangedAt: at})
	require.NoError(t, err)

	got, err := repo.Get(ctx, dirty.ID, "kid")
	require.NoError(t, err)
	require.Equal(t, "mom", got.LoggedBy)
	require.Equal(t, "green", got.StoolColor)
	require.Equal(t, "liquid", got.StoolConsistency)

	_, err = repo.Get(ctx, dirty.ID, "other")
	require.ErrorIs(t, err, storage.ErrNotFound, "another user's id is not found")

	from := at.Add(time.Hour)
	list, err := repo.ListByUser(ctx, "kid", storage.DateRange{From: &from})
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, storage.DiaperTypeWet, list[0].Type)

	all, err := repo.ListByUser(ctx, "kid", storage.DateRange{})
	require.NoError(t, err)
	require.Len(t, all, 2)
	require.Equal(t, storage.DiaperTypeDirty, all[0].Type, "oldest first")

	require.NoError(t, repo.Remove(ctx, dirty.ID, "kid"))
	_, err = repo.Get(ctx, dirty.ID, "kid")
	require.ErrorIs(t, err, storage.ErrNotFound)
}
