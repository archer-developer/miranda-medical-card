package storage_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/normalization"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

func TestVitalSignRepository_AddAndList(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewVitalSignRepository(newTestStore(t))

	require.NoError(t, repo.Add(ctx, normalization.VitalSign{
		ID: "vital_1", UserID: "user1", DocumentID: "doc1",
		Type: "blood_pressure", Systolic: 130, Diastolic: 82, MeasuredAt: mustDate("2026-07-23"),
	}))

	got, err := repo.ListByUser(ctx, "user1")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, 130.0, got[0].Systolic)
	require.Equal(t, 82.0, got[0].Diastolic)
}

func TestVitalSignRepository_LatestByType(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewVitalSignRepository(newTestStore(t))

	require.NoError(t, repo.Add(ctx, normalization.VitalSign{ID: "vital_1", UserID: "user1", DocumentID: "doc1", Type: "weight", Value: 80, Unit: "kg", MeasuredAt: mustDate("2025-01-01")}))
	require.NoError(t, repo.Add(ctx, normalization.VitalSign{ID: "vital_2", UserID: "user1", DocumentID: "doc2", Type: "weight", Value: 78, Unit: "kg", MeasuredAt: mustDate("2026-07-23")}))

	latest, err := repo.LatestByType(ctx, "user1")
	require.NoError(t, err)
	require.Equal(t, 78.0, latest["weight"].Value)
}

func TestVitalSignRepository_ReplaceForDocument(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewVitalSignRepository(newTestStore(t))

	require.NoError(t, repo.Add(ctx, normalization.VitalSign{ID: "vital_1", UserID: "user1", DocumentID: "doc1", Type: "pulse", Value: 70}))
	require.NoError(t, repo.ReplaceForDocument(ctx, "doc1", []normalization.VitalSign{
		{ID: "vital_1", UserID: "user1", DocumentID: "doc1", Type: "pulse", Value: 72},
	}))

	got, err := repo.ListByDocument(ctx, "doc1")
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, 72.0, got[0].Value)
}

func TestVitalSignRepository_SelfReportedAlongsideDocument(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewVitalSignRepository(newTestStore(t))
	docDay, homeDay := mustDate("2026-11-13"), mustDate("2026-11-15")

	require.NoError(t, repo.ReplaceForDocument(ctx, "doc_discharge", []normalization.VitalSign{
		{ID: "vital_doc_0", UserID: "eugene", Type: "weight", Value: 3650, Unit: "г", MeasuredAt: docDay},
	}))
	require.NoError(t, repo.Add(ctx, normalization.VitalSign{
		ID: "vital_self_1", UserID: "eugene", Type: "weight", Value: 3.52, Unit: "kg", MeasuredAt: homeDay,
		SourceType: normalization.VitalSignSourceSelfReported, LoggedBy: "anna", Note: "после кормления",
	}))

	got, err := repo.Get(ctx, "vital_self_1", "eugene")
	require.NoError(t, err)
	require.True(t, got.IsSelfReported())
	require.Equal(t, "anna", got.LoggedBy)
	require.Equal(t, "после кормления", got.Note)
	doc, err := repo.Get(ctx, "vital_doc_0", "eugene")
	require.NoError(t, err)
	require.Equal(t, normalization.VitalSignSourceDocument, doc.SourceType)

	latest, err := repo.LatestByType(ctx, "eugene")
	require.NoError(t, err)
	require.Equal(t, "vital_self_1", latest["weight"].ID, "the profile's latest value considers both sources")

	// Reprocessing the document replaces only that document's rows.
	require.NoError(t, repo.ReplaceForDocument(ctx, "doc_discharge", nil))
	all, err := repo.ListByUser(ctx, "eugene")
	require.NoError(t, err)
	require.Len(t, all, 1)
	require.Equal(t, "vital_self_1", all[0].ID)
}

func TestVitalSignRepository_RemoveOnlyTouchesOwnSelfReported(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewVitalSignRepository(newTestStore(t))
	require.NoError(t, repo.ReplaceForDocument(ctx, "doc1", []normalization.VitalSign{{ID: "vital_doc", UserID: "eugene", Type: "height", Value: 52, Unit: "cm"}}))
	require.NoError(t, repo.Add(ctx, normalization.VitalSign{ID: "vital_self", UserID: "eugene", Type: "weight", Value: 3.5, Unit: "kg", SourceType: normalization.VitalSignSourceSelfReported}))

	require.NoError(t, repo.Remove(ctx, "vital_doc", "eugene"))
	_, err := repo.Get(ctx, "vital_doc", "eugene")
	require.NoError(t, err, "a document's vital sign is never removed on its own")

	require.NoError(t, repo.Remove(ctx, "vital_self", "someone_else"))
	_, err = repo.Get(ctx, "vital_self", "eugene")
	require.NoError(t, err, "Remove is owner-scoped")

	require.NoError(t, repo.Remove(ctx, "vital_self", "eugene"))
	_, err = repo.Get(ctx, "vital_self", "eugene")
	require.ErrorIs(t, err, storage.ErrNotFound)
}

// TestVitalSignRepository_EmptyDocumentIDRefused: self-reported rows have
// an empty document_id, so ReplaceForDocument("") would wipe them all.
func TestVitalSignRepository_EmptyDocumentIDRefused(t *testing.T) {
	ctx := context.Background()
	repo := storage.NewVitalSignRepository(newTestStore(t))
	require.NoError(t, repo.Add(ctx, normalization.VitalSign{ID: "vital_self", UserID: "eugene", Type: "weight", Value: 3.5, SourceType: normalization.VitalSignSourceSelfReported}))

	require.Error(t, repo.ReplaceForDocument(ctx, "", nil))
	_, err := repo.ListByDocument(ctx, "")
	require.Error(t, err)
	_, err = repo.Get(ctx, "vital_self", "eugene")
	require.NoError(t, err)
}
