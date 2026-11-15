package mcpserver_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-llm/llmtest"

	"github.com/archer-developer/miranda-medical-card/internal/config"
	"github.com/archer-developer/miranda-medical-card/internal/normalization"
	"github.com/archer-developer/miranda-medical-card/internal/storage"
)

type vitalOut struct {
	VitalSignID string   `json:"vitalSignId"`
	Type        string   `json:"type"`
	Value       *float64 `json:"value"`
	Unit        string   `json:"unit"`
	Systolic    *float64 `json:"systolic"`
	MeasuredAt  string   `json:"measuredAt"`
	Source      string   `json:"source"`
	DocumentID  string   `json:"documentId"`
	LoggedBy    string   `json:"loggedBy"`
	Note        string   `json:"note"`
	Duplicate   bool     `json:"duplicate"`
}

type vitalsOut struct {
	Entries   []vitalOut `json:"entries"`
	Truncated bool       `json:"truncated"`
}

func babyUsers() []config.UserConfig {
	return []config.UserConfig{
		{ID: "anna"}, {ID: "archer"}, {ID: "grandma"},
		{ID: "eugene", Timezone: "Europe/Minsk", SharedWith: []string{"anna", "archer", "grandma"}, WritableWith: []string{"anna", "archer"}},
	}
}

func TestServer_LogVitalSigns_ParentWeighsBaby(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), babyUsers())

	result := callTool(t, session, "medical.log_vital_signs", map[string]any{
		"userId": "anna", "subjectId": "eugene",
		"entries": []map[string]any{
			{"type": "weight", "measuredAt": "2026-11-14", "weightG": 3520},
			{"type": "weight", "measuredAt": "2026-11-15T09:00", "weightKg": 3.58, "note": "после кормления"},
			{"type": "temperature", "measuredAt": "2026-11-15T09:05", "temperatureC": 36.8},
		},
	})
	require.False(t, result.IsError, "%v", result.Content)
	out := requireContentMirrorsStructured[vitalsOut](t, result)
	require.Len(t, out.Entries, 3)
	require.Equal(t, 3.52, *out.Entries[0].Value, "grams stored as kg")
	require.Equal(t, "kg", out.Entries[0].Unit)
	require.Equal(t, "2026-11-14", out.Entries[0].MeasuredAt, "a date-only measurement stays a date")
	require.Equal(t, "2026-11-15 09:00", out.Entries[1].MeasuredAt)
	require.Equal(t, "self_reported", out.Entries[1].Source)
	require.Equal(t, "anna", out.Entries[1].LoggedBy)

	history := requireContentMirrorsStructured[vitalsOut](t, callTool(t, session, "medical.list_vital_signs", map[string]any{
		"userId": "grandma", "subjectId": "eugene", "type": "weight"}))
	require.Len(t, history.Entries, 2, "a read-only viewer sees the whole weight history")
	require.Equal(t, 3.58, *history.Entries[0].Value, "newest first")

	profileOut := requireContentMirrorsStructured[struct {
		LatestVitalSigns []struct {
			Name     string `json:"name"`
			Value    string `json:"value"`
			Source   string `json:"source"`
			LoggedBy string `json:"loggedBy"`
		} `json:"latestVitalSigns"`
	}](t, callTool(t, session, "medical.profile", map[string]any{"userId": "anna", "subjectId": "eugene"}))
	require.Len(t, profileOut.LatestVitalSigns, 2)
	for _, v := range profileOut.LatestVitalSigns {
		require.Equal(t, "self_reported", v.Source)
		if v.Name == "weight" {
			require.Equal(t, "3.58 kg", v.Value, "the latest weighing is the profile's weight")
		}
	}
}

func TestServer_LogVitalSigns_RejectsAndGates(t *testing.T) {
	session := newTestSession(t, llmtest.New("fake"), babyUsers())
	for name, entry := range map[string]map[string]any{
		"both weight units": {"type": "weight", "weightG": 3650, "weightKg": 3.65},
		"grams as kg":       {"type": "weight", "weightKg": 3650},
		"other type field":  {"type": "weight", "weightG": 3650, "pulseBpm": 120},
		"bad date":          {"type": "weight", "weightG": 3650, "measuredAt": "14 ноября"},
		"unknown type":      {"type": "bmi"},
	} {
		result := callTool(t, session, "medical.log_vital_signs", map[string]any{"userId": "anna", "subjectId": "eugene", "entries": []map[string]any{entry}})
		require.True(t, result.IsError, name)
		require.Contains(t, errorText(result), "INVALID_VITAL_SIGN", name)
	}

	readOnly := callTool(t, session, "medical.log_vital_signs", map[string]any{"userId": "grandma", "subjectId": "eugene",
		"entries": []map[string]any{{"type": "weight", "weightG": 3650}}})
	require.True(t, readOnly.IsError)
	require.Contains(t, errorText(readOnly), "USER_NOT_FOUND")
}

func TestServer_DeleteVitalSign(t *testing.T) {
	session, store := newTestSessionWithStore(t, llmtest.New("fake"), babyUsers())
	require.NoError(t, storage.NewVitalSignRepository(store).ReplaceForDocument(context.Background(), "doc_discharge", []normalization.VitalSign{
		{ID: "vital_doc", UserID: "eugene", Type: "weight", Value: 3650, Unit: "г"},
	}))

	fromDocument := callTool(t, session, "medical.delete_vital_sign", map[string]any{"userId": "anna", "vitalSignId": "vital_doc"})
	require.True(t, fromDocument.IsError, "a document's measurement is refused out loud, not a silent false")
	require.Contains(t, errorText(fromDocument), "comes from a document")

	logged := requireContentMirrorsStructured[vitalsOut](t, callTool(t, session, "medical.log_vital_signs", map[string]any{
		"userId": "archer", "subjectId": "eugene", "entries": []map[string]any{{"type": "weight", "weightG": 3600}}}))
	id := logged.Entries[0].VitalSignID

	denied := requireContentMirrorsStructured[struct {
		Deleted bool `json:"deleted"`
	}](t, callTool(t, session, "medical.delete_vital_sign", map[string]any{"userId": "grandma", "vitalSignId": id}))
	require.False(t, denied.Deleted)

	deleted := requireContentMirrorsStructured[struct {
		Deleted bool `json:"deleted"`
	}](t, callTool(t, session, "medical.delete_vital_sign", map[string]any{"userId": "anna", "vitalSignId": id}))
	require.True(t, deleted.Deleted, "either parent can delete what the other logged")

	history := requireContentMirrorsStructured[vitalsOut](t, callTool(t, session, "medical.list_vital_signs", map[string]any{"userId": "anna", "subjectId": "eugene"}))
	require.Len(t, history.Entries, 1)
	require.Equal(t, "document", history.Entries[0].Source)
	require.Equal(t, "doc_discharge", history.Entries[0].DocumentID)
}
