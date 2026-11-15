package mcpserver

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/config"
)

func writableTestGate() *userGate {
	return newUserGate([]config.UserConfig{
		{ID: "parent"},
		{ID: "grandma"},
		{ID: "kid", SharedWith: []string{"parent", "grandma"}, WritableWith: []string{"parent"}},
	})
}

func TestResolveWritableSubject(t *testing.T) {
	g := writableTestGate()

	got, err := g.resolveWritableSubject("parent", "")
	require.NoError(t, err)
	require.Equal(t, "parent", got, "omitted subjectId means the caller's own card")

	got, err = g.resolveWritableSubject("parent", "kid")
	require.NoError(t, err)
	require.Equal(t, "kid", got)

	_, err = g.resolveWritableSubject("grandma", "kid")
	require.ErrorContains(t, err, "USER_NOT_FOUND", "shared_with alone must never grant write access")

	_, err = g.resolveWritableSubject("kid", "parent")
	require.ErrorContains(t, err, "USER_NOT_FOUND")

	_, err = g.resolveWritableSubject("parent", "nobody")
	require.ErrorContains(t, err, "USER_NOT_FOUND")

	_, err = g.resolveWritableSubject("nobody", "kid")
	require.ErrorContains(t, err, "USER_NOT_FOUND")
}

func TestResolveWritableOwnersToTry(t *testing.T) {
	g := writableTestGate()
	require.Equal(t, []string{"parent", "kid"}, g.resolveWritableOwnersToTry("parent"))
	require.Equal(t, []string{"grandma"}, g.resolveWritableOwnersToTry("grandma"), "read-only sharing adds no owners to try for a write")
}
