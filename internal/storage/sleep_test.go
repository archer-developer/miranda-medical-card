package storage_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func TestSleepRepository_OpenSleepIsFinishedOnce(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewSleepRepository(newTestStore(t))
	at := time.Date(2026, 11, 10, 21, 0, 0, 0, time.UTC)

	_, err := repo.GetOpen(ctx, "kid")
	require.ErrorIs(t, err, storage.ErrNotFound, "no open sleep yet")

	night, err := repo.Add(ctx, storage.Sleep{UserID: "kid", LoggedBy: "dad", Type: storage.SleepTypeNight, StartedAt: at, Place: "crib"})
	require.NoError(t, err)
	require.Contains(t, night.ID, "slp_")
	require.Nil(t, night.EndedAt)

	open, err := repo.GetOpen(ctx, "kid")
	require.NoError(t, err)
	require.Equal(t, night.ID, open.ID)
	_, err = repo.GetOpen(ctx, "other")
	require.ErrorIs(t, err, storage.ErrNotFound)

	two := 2
	done, err := repo.Finish(ctx, night.ID, "kid", at.Add(9*time.Hour), &two)
	require.NoError(t, err)
	require.True(t, done.EndedAt.Equal(at.Add(9*time.Hour)))
	require.Equal(t, 2, *done.Wakeups)
	require.Equal(t, "dad", done.LoggedBy, "finishing keeps who noted the start")
	require.Equal(t, "crib", done.Place)

	_, err = repo.GetOpen(ctx, "kid")
	require.ErrorIs(t, err, storage.ErrNotFound, "closed")
	_, err = repo.Finish(ctx, night.ID, "kid", at.Add(10*time.Hour), nil)
	require.ErrorIs(t, err, storage.ErrNotFound, "a closed sleep can't be finished again")
}

func TestSleepRepository_FinishRespectsOwnerAndKeepsWakeups(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewSleepRepository(newTestStore(t))
	at := time.Date(2026, 11, 10, 21, 0, 0, 0, time.UTC)
	one := 1
	night, err := repo.Add(ctx, storage.Sleep{UserID: "kid", Type: storage.SleepTypeNight, StartedAt: at, Wakeups: &one})
	require.NoError(t, err)

	_, err = repo.Finish(ctx, night.ID, "other", at.Add(time.Hour), nil)
	require.ErrorIs(t, err, storage.ErrNotFound, "another user can't finish it")

	done, err := repo.Finish(ctx, night.ID, "kid", at.Add(8*time.Hour), nil)
	require.NoError(t, err)
	require.Equal(t, 1, *done.Wakeups, "finishing without wakeups keeps the ones already logged")
}

func TestSleepRepository_ZeroWakeupsIsNotMissing(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewSleepRepository(newTestStore(t))
	at := time.Date(2026, 11, 10, 21, 0, 0, 0, time.UTC)
	end := at.Add(8 * time.Hour)
	zero := 0
	_, err := repo.Add(ctx, storage.Sleep{UserID: "kid", Type: storage.SleepTypeNight, StartedAt: at, EndedAt: &end, Wakeups: &zero})
	require.NoError(t, err)
	_, err = repo.Add(ctx, storage.Sleep{UserID: "kid", Type: storage.SleepTypeNap, StartedAt: at.Add(24 * time.Hour)})
	require.NoError(t, err)

	list, err := repo.ListByUser(ctx, "kid", storage.DateRange{})
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, 0, *list[0].Wakeups)
	require.Nil(t, list[1].Wakeups)
	require.Nil(t, list[1].EndedAt, "open sleeps are listed too")
}

func TestSleepRepository_GetLatestAndUpdate(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewSleepRepository(newTestStore(t))
	at := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)

	_, err := repo.GetLatest(ctx, "kid")
	require.ErrorIs(t, err, storage.ErrNotFound)

	end := at.Add(time.Hour)
	_, err = repo.Add(ctx, storage.Sleep{UserID: "kid", LoggedBy: "dad", Type: storage.SleepTypeNap, StartedAt: at, EndedAt: &end})
	require.NoError(t, err)
	later, err := repo.Add(ctx, storage.Sleep{UserID: "kid", LoggedBy: "dad", Type: storage.SleepTypeNap, StartedAt: at.Add(3 * time.Hour)})
	require.NoError(t, err)

	latest, err := repo.GetLatest(ctx, "kid")
	require.NoError(t, err)
	require.Equal(t, later.ID, latest.ID)

	newEnd := at.Add(5 * time.Hour)
	one := 1
	latest.Type, latest.EndedAt, latest.Wakeups, latest.Place = storage.SleepTypeNight, &newEnd, &one, "crib"
	updated, err := repo.Update(ctx, latest)
	require.NoError(t, err)
	require.Equal(t, storage.SleepTypeNight, updated.Type)
	require.True(t, updated.EndedAt.Equal(newEnd))
	require.Equal(t, 1, *updated.Wakeups)
	require.Equal(t, "crib", updated.Place)
	require.Equal(t, "dad", updated.LoggedBy, "editing keeps who logged it")

	latest.UserID = "other"
	_, err = repo.Update(ctx, latest)
	require.ErrorIs(t, err, storage.ErrNotFound, "someone else's id is not found")
}
