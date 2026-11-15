package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func TestFetalMovementRepository_AddGetAndNullableFields(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewFetalMovementRepository(newTestStore(t))

	ten, window := 10, 120
	at := time.Date(2026, 9, 25, 10, 0, 0, 0, time.UTC)
	counted, err := repo.Add(ctx, storage.FetalMovement{UserID: "anna", LoggedBy: "archer", OccurredAt: at, Count: &ten, WindowMinutes: &window})
	require.NoError(t, err)
	require.Contains(t, counted.ID, "fmov_")

	bare, err := repo.Add(ctx, storage.FetalMovement{UserID: "anna", OccurredAt: at.Add(time.Hour), Note: "икота"})
	require.NoError(t, err)

	got, err := repo.Get(ctx, counted.ID, "anna")
	require.NoError(t, err)
	require.Equal(t, "archer", got.LoggedBy)
	require.Equal(t, 10, *got.Count)
	require.Equal(t, 120, *got.WindowMinutes)
	require.True(t, got.OccurredAt.Equal(at))

	got, err = repo.Get(ctx, bare.ID, "anna")
	require.NoError(t, err)
	require.Equal(t, "anna", got.LoggedBy, "LoggedBy defaults to the owner")
	require.Nil(t, got.Count, "an unstated count must stay NULL, not become 0")
	require.Nil(t, got.WindowMinutes)
	require.Equal(t, "икота", got.Note)
}

func TestFetalMovementRepository_GetIsScopedToOwner(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewFetalMovementRepository(newTestStore(t))
	m, err := repo.Add(ctx, storage.FetalMovement{UserID: "anna"})
	require.NoError(t, err)

	_, err = repo.Get(ctx, m.ID, "archer")
	require.ErrorIs(t, err, storage.ErrNotFound)

	require.NoError(t, repo.Remove(ctx, m.ID, "archer"))
	_, err = repo.Get(ctx, m.ID, "anna")
	require.NoError(t, err, "Remove by a non-owner must not delete the row")

	require.NoError(t, repo.Remove(ctx, m.ID, "anna"))
	_, err = repo.Get(ctx, m.ID, "anna")
	require.ErrorIs(t, err, storage.ErrNotFound)
}

func TestFetalMovementRepository_ListByUser_FiltersByDateRangeOldestFirst(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewFetalMovementRepository(newTestStore(t))
	for _, d := range []string{"2026-09-27", "2026-09-25", "2026-09-26"} {
		_, err := repo.Add(ctx, storage.FetalMovement{UserID: "anna", OccurredAt: *mustDate(d)})
		require.NoError(t, err)
	}
	_, err := repo.Add(ctx, storage.FetalMovement{UserID: "archer", OccurredAt: *mustDate("2026-09-26")})
	require.NoError(t, err)

	got, err := repo.ListByUser(ctx, "anna", storage.DateRange{From: mustDate("2026-09-26"), To: mustDate("2026-09-27")})
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "2026-09-26", got[0].OccurredAt.Format("2006-01-02"))
	require.Equal(t, "2026-09-27", got[1].OccurredAt.Format("2006-01-02"))
}
