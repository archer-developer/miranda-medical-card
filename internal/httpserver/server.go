// Package httpserver wires the MCP Streamable HTTP handler behind a single
// mux with bearer-token auth and an unauthenticated /healthz endpoint.
// Ported from miranda-diary's package of the same name; unlike it, accepts
// several callers, each with its own token (see Caller).
package httpserver

import (
	"net/http"
)

// New builds the top-level HTTP handler:
//   - GET /healthz        — unauthenticated liveness check.
//   - /mcp                — MCP Streamable HTTP endpoint, bearer-auth-gated;
//     any caller's token opens it, and the caller's name travels with the
//     request (see Caller) for the tool allowlist.
//   - GET /files/{fileId} — raw file download, bearer-auth-gated the same
//     way as /mcp but only for callers with Files set (403 otherwise) —
//     the URI medical.get_document embeds in its response
//     (see internal/mcpserver's fileURI/NewFileDownloadHandler) resolves
//     here, so Miranda fetches the original file with a plain HTTP GET
//     instead of a dedicated MCP tool. fileHandler must be built with
//     mcpserver.NewFileDownloadHandler.
//   - GET /links/{linkId} — short-lived ephemeral link download,
//     deliberately NOT bearer-auth-gated (docs/adr/007-short-lived-file-
//     links-for-profile-export.md): a random 128-bit id plus a few-minute
//     TTL is the access control here, not the shared token — see that
//     ADR's "Безопасность" section for why that's sufficient (this service
//     only listens on 127.0.0.1, same as /mcp and /files). linkHandler must
//     be built with mcpserver.NewLinkDownloadHandler.
//   - GET /events — SSE stream of journal-change signals, bearer-auth-gated
//     and only for callers with Events set (docs/adr/015-journal-event-sse.md).
//     eventsHandler must be built with NewEventsHandler; nil leaves the
//     route unmounted (callers that don't wire a bus, e.g. tests).
//
// callers are the accepted bearer tokens — see Caller.
func New(mcpHandler, fileHandler, linkHandler, eventsHandler http.Handler, callers []Caller) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	mux.Handle("/mcp", requireCaller(callers, mcpHandler))
	mux.Handle("GET /files/{fileId}", requireCaller(callers, requireFiles(callers, fileHandler)))
	mux.Handle("GET /links/{linkId}", linkHandler)
	if eventsHandler != nil {
		mux.Handle("GET /events", requireCaller(callers, requireEvents(callers, eventsHandler)))
	}
	return mux
}
