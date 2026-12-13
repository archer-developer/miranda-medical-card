package httpserver_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-medical-card/internal/httpserver"
)

func TestNew_FilesRouteRequiresBearerToken(t *testing.T) {
	fileHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fileId=" + r.PathValue("fileId")))
	})
	mcpHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	linkHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := httpserver.New(mcpHandler, fileHandler, linkHandler, nil, []httpserver.Caller{{Name: "default", Token: "secret-token", Files: true}})
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	resp, err := http.Get(ts.URL + "/files/file_123")
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "no Authorization header must be rejected")
	_ = resp.Body.Close()

	req, err := http.NewRequest(http.MethodGet, ts.URL+"/files/file_123", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer wrong-token")
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode, "wrong token must be rejected")
	_ = resp.Body.Close()

	req, err = http.NewRequest(http.MethodGet, ts.URL+"/files/file_123", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer secret-token")
	resp, err = http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
}

// TestNew_LinksRouteDoesNotRequireBearerToken guards
// docs/adr/007-short-lived-file-links-for-profile-export.md's deliberate
// choice: /links/{linkId}'s access control is its random id + TTL, not the
// shared bearer token /mcp and /files require — a caller presenting no
// Authorization header at all must still reach the handler.
func TestNew_LinksRouteDoesNotRequireBearerToken(t *testing.T) {
	fileHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mcpHandler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	linkHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("linkId=" + r.PathValue("linkId")))
	})
	handler := httpserver.New(mcpHandler, fileHandler, linkHandler, nil, []httpserver.Caller{{Name: "default", Token: "secret-token", Files: true}})
	ts := httptest.NewServer(handler)
	t.Cleanup(ts.Close)

	resp, err := http.Get(ts.URL + "/links/link_123")
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode, "no Authorization header must still reach the link handler")
}

// get sends GET path with "Authorization: Bearer token" (none when token
// is empty) and returns the status and body.
func get(t *testing.T, ts *httptest.Server, path, token string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, ts.URL+path, nil)
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

// TestNew_MCPRouteNamesTheCaller: every configured token opens /mcp, and
// the handler learns which caller it is from auth.TokenInfo.UserID — what
// mcpserver.RestrictTools reads to apply that caller's tool allowlist, and
// what the SDK binds each MCP session to.
func TestNew_MCPRouteNamesTheCaller(t *testing.T) {
	mcpHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("caller=" + auth.TokenInfoFromContext(r.Context()).UserID))
	})
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	ts := httptest.NewServer(httpserver.New(mcpHandler, noop, noop, nil, []httpserver.Caller{
		{Name: "default", Token: "miranda-token", Files: true},
		{Name: "baby-terminal", Token: "terminal-token"},
	}))
	t.Cleanup(ts.Close)

	code, body := get(t, ts, "/mcp", "miranda-token")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "caller=default", body)
	code, body = get(t, ts, "/mcp", "terminal-token")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "caller=baby-terminal", body)

	code, _ = get(t, ts, "/mcp", "")
	require.Equal(t, http.StatusUnauthorized, code, "no Authorization header must be rejected")
	code, _ = get(t, ts, "/mcp", "terminal-token-but-longer")
	require.Equal(t, http.StatusUnauthorized, code, "an unknown token must be rejected")
}

// TestNew_FilesRouteOnlyForUnrestrictedCallers: GET /files/{fileId}
// serves any document's bytes by id with no per-user check
// (docs/adr/003-ownership-check-for-files-downloading.md), so a caller
// restricted to a tool allowlist must not reach it at all.
func TestNew_FilesRouteOnlyForUnrestrictedCallers(t *testing.T) {
	fileHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fileId=" + r.PathValue("fileId")))
	})
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	ts := httptest.NewServer(httpserver.New(noop, fileHandler, noop, nil, []httpserver.Caller{
		{Name: "default", Token: "miranda-token", Files: true},
		{Name: "baby-terminal", Token: "terminal-token"},
	}))
	t.Cleanup(ts.Close)

	code, body := get(t, ts, "/files/file_1", "miranda-token")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "fileId=file_1", body)
	code, _ = get(t, ts, "/files/file_1", "terminal-token")
	require.Equal(t, http.StatusForbidden, code)
}
