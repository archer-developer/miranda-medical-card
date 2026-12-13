package mcpserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"

	"github.com/archer-developer/miranda-llm/llmtest"

	"github.com/archer-developer/miranda-medical-card/internal/httpserver"
	"github.com/archer-developer/miranda-medical-card/internal/mcpserver"
)

// terminalTools is the baby terminal's allowlist (its spec §3.4): the
// deterministic journal and card-reading tools, nothing that calls an LLM
// or touches documents.
var terminalTools = []string{
	"medical.log_feeding", "medical.finish_feeding", "medical.list_feedings", "medical.delete_feeding",
	"medical.log_diaper", "medical.list_diapers", "medical.delete_diaper",
	"medical.log_sleep", "medical.finish_sleep", "medical.list_sleeps", "medical.delete_sleep",
	"medical.profile", "medical.planned_actions", "medical.list_vital_signs",
}

// bearer adds one caller's token to every request, as a real MCP client
// configured with that token would.
type bearer string

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

// newRestrictedHTTPServer serves a real server over Streamable HTTP behind
// httpserver.New, the way main wires it: Miranda's legacy token
// ("default", every tool), the terminal's token (terminalTools), and a
// token whose caller is missing from the ToolAccess on purpose.
func newRestrictedHTTPServer(t *testing.T) *httptest.Server {
	t.Helper()
	server, _ := newTestServer(t, llmtest.New("fake"), feedingUsers())
	require.NoError(t, mcpserver.RestrictTools(server, mcpserver.ToolAccess{
		"default":       nil,
		"baby-terminal": terminalTools,
	}, nil))
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	ts := httptest.NewServer(httpserver.New(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil), noop, noop, nil,
		[]httpserver.Caller{
			{Name: "default", Token: "miranda-token", Files: true},
			{Name: "baby-terminal", Token: "terminal-token"},
			{Name: "orphan", Token: "orphan-token"},
		}))
	t.Cleanup(ts.Close)
	return ts
}

func connectAs(t *testing.T, ts *httptest.Server, token string) *mcp.ClientSession {
	t.Helper()
	transport := &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: bearer(token)}}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "access-test"}, nil).Connect(context.Background(), transport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func toolNames(t *testing.T, session *mcp.ClientSession) []string {
	t.Helper()
	result, err := session.ListTools(context.Background(), nil)
	require.NoError(t, err)
	var names []string
	for _, tool := range result.Tools {
		names = append(names, tool.Name)
	}
	return names
}

// TestRestrictTools_ListShowsOnlyTheCallersTools is S-19's tools/list half,
// plus backward compatibility: the legacy token still sees every tool.
func TestRestrictTools_ListShowsOnlyTheCallersTools(t *testing.T) {
	ts := newRestrictedHTTPServer(t)

	require.ElementsMatch(t, terminalTools, toolNames(t, connectAs(t, ts, "terminal-token")))

	all := toolNames(t, connectAs(t, ts, "miranda-token"))
	require.Contains(t, all, "medical.ask")
	require.Contains(t, all, "medical.upload_document")
	require.Greater(t, len(all), len(terminalTools))

	require.Empty(t, toolNames(t, connectAs(t, ts, "orphan-token")), "a caller missing from the ToolAccess gets nothing")
}

// TestRestrictTools_CallOutsideTheListIsForbidden is S-19's tools/call
// half: every registered tool outside the terminal's list — the LLM tools,
// documents, files, events — fails with FORBIDDEN_TOOL before its handler
// runs, while the listed ones and the legacy token work as before.
func TestRestrictTools_CallOutsideTheListIsForbidden(t *testing.T) {
	ts := newRestrictedHTTPServer(t)
	terminal := connectAs(t, ts, "terminal-token")
	miranda := connectAs(t, ts, "miranda-token")

	forbidden := 0
	for _, name := range toolNames(t, miranda) {
		if slices.Contains(terminalTools, name) {
			continue
		}
		result := callTool(t, terminal, name, map[string]any{"userId": "mom"})
		require.True(t, result.IsError, name)
		require.Contains(t, errorText(result), "FORBIDDEN_TOOL", name)
		forbidden++
	}
	require.Greater(t, forbidden, 10, "the check above must actually have covered the non-terminal tools")

	day := yesterdayMinsk()
	logged := callTool(t, terminal, "medical.log_feeding", map[string]any{"userId": "mom", "subjectId": "kid",
		"entries": []map[string]any{{"type": "breast", "startedAt": day + "T06:00", "breastSide": "left"}}})
	require.False(t, logged.IsError, "%v", logged.Content)

	timeline := callTool(t, miranda, "medical.timeline", map[string]any{"userId": "mom"})
	require.False(t, strings.Contains(errorText(timeline), "FORBIDDEN_TOOL"), "the legacy token keeps every tool")
	orphan := callTool(t, connectAs(t, ts, "orphan-token"), "medical.list_feedings", map[string]any{"userId": "mom"})
	require.True(t, orphan.IsError)
	require.Contains(t, errorText(orphan), "FORBIDDEN_TOOL")
}

// TestRestrictTools_SessionIsBoundToItsToken: the allowlist would mean
// nothing if a restricted token could continue an MCP session another,
// unrestricted token opened. The go-sdk refuses that because every
// session remembers the caller name (auth.TokenInfo.UserID) it was opened
// with.
func TestRestrictTools_SessionIsBoundToItsToken(t *testing.T) {
	ts := newRestrictedHTTPServer(t)
	miranda := connectAs(t, ts, "miranda-token")

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"medical.timeline","arguments":{"userId":"mom"}}}`))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer terminal-token")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Session-Id", miranda.ID())
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	require.Equal(t, http.StatusForbidden, resp.StatusCode)
}

func TestRestrictTools_RejectsUnknownToolNames(t *testing.T) {
	server, _ := newTestServer(t, llmtest.New("fake"), feedingUsers())
	err := mcpserver.RestrictTools(server, mcpserver.ToolAccess{"baby-terminal": {"medical.list_feedings", "medical.list_feeding"}}, nil)
	require.ErrorContains(t, err, `"medical.list_feeding"`)
	require.ErrorContains(t, err, `"baby-terminal"`)
}
