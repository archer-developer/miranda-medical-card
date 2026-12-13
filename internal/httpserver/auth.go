package httpserver

import (
	"context"
	"crypto/subtle"
	"net/http"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
)

// Caller is one bearer token the service accepts (config.Config.AuthTokens
// resolved against the environment by main).
type Caller struct {
	// Name identifies the caller. It reaches every MCP request as
	// auth.TokenInfo.UserID, which mcpserver.RestrictTools reads for the
	// caller's tool allowlist and the go-sdk binds each MCP session to — a
	// session opened with one token can't be continued with another.
	Name  string
	Token string
	// Files lets the caller use GET /files/{fileId}. That route serves any
	// document by id with no per-user check, so only callers with every
	// tool get it.
	Files bool
	// Events lets the caller subscribe to GET /events (the journal-change
	// SSE stream, docs/adr/015-journal-event-sse.md). Explicit opt-in per
	// caller (auth.tokens[].events) — the stream carries metadata for
	// every user, so only a trusted service like the baby terminal's BFF
	// gets it; the data itself stays behind the MCP tools' userGate.
	Events bool
}

// tokenInfoTTL is the expiry stamped on every verified request. The tokens
// are static and never expire, but auth.RequireBearerToken refuses a
// TokenInfo with a zero Expiration; it is checked right after verification
// and never stored, so any positive value works.
const tokenInfoTTL = time.Hour

// requireCaller wraps next so only requests carrying "Authorization:
// Bearer <token>" for one of callers get through, with the caller's Name
// in the request context (auth.TokenInfoFromContext). Every token is
// compared in constant time; a caller with an empty Token never matches,
// so an unset environment variable fails closed (main also refuses to
// start without one).
func requireCaller(callers []Caller, next http.Handler) http.Handler {
	verify := func(_ context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		var match *Caller
		for i := range callers {
			c := &callers[i]
			if c.Token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(c.Token)) == 1 {
				match = c
			}
		}
		if match == nil {
			return nil, auth.ErrInvalidToken
		}
		return &auth.TokenInfo{UserID: match.Name, Expiration: time.Now().Add(tokenInfoTTL)}, nil
	}
	return auth.RequireBearerToken(verify, nil)(next)
}

// requireFiles lets through only callers whose Files is set; it must sit
// inside requireCaller, which puts the caller's name in the context.
func requireFiles(callers []Caller, next http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, c := range callers {
		if c.Files {
			allowed[c.Name] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := auth.TokenInfoFromContext(r.Context())
		if info == nil || !allowed[info.UserID] {
			http.Error(w, "this token may not download files", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// requireEvents lets through only callers whose Events is set; it must sit
// inside requireCaller, which puts the caller's name in the context.
func requireEvents(callers []Caller, next http.Handler) http.Handler {
	allowed := map[string]bool{}
	for _, c := range callers {
		if c.Events {
			allowed[c.Name] = true
		}
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := auth.TokenInfoFromContext(r.Context())
		if info == nil || !allowed[info.UserID] {
			http.Error(w, "this token may not subscribe to events", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
