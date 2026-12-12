package mcpserver

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ToolAccess is the per-caller tool allowlist (config auth.tokens[]
// allowed_tools, docs/mcp/01-overview.md §5): caller name — the
// httpserver.Caller name that reaches every request as
// auth.TokenInfo.UserID — to the tools it may use. A nil or empty list
// allows every tool (Miranda's legacy token). A caller missing from the
// map may use none: anything that reaches the server without a known
// caller is refused rather than trusted.
type ToolAccess map[string][]string

// The MCP methods RestrictTools filters; the go-sdk keeps its own
// constants for them unexported.
const (
	methodListTools = "tools/list"
	methodCallTool  = "tools/call"
)

// RestrictTools enforces access on every request server receives:
// tools/list shows a caller only its tools, and tools/call of any other
// tool returns the tool error FORBIDDEN_TOOL without running it. Call it
// once, after New registered every tool. It installs nothing and returns
// an error if access names a tool server doesn't register — a typo in
// allowed_tools must stop the service at startup, not silently hide a
// tool from the caller that needs it. A nil logger falls back to
// slog.Default().
func RestrictTools(server *mcp.Server, access ToolAccess, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}
	registered, err := registeredTools(server)
	if err != nil {
		return err
	}
	// allowed[caller] == nil means every tool; a caller absent from it,
	// none.
	allowed := make(map[string]map[string]bool, len(access))
	for caller, tools := range access {
		if len(tools) == 0 {
			allowed[caller] = nil
			continue
		}
		set := make(map[string]bool, len(tools))
		for _, tool := range tools {
			if !registered[tool] {
				return fmt.Errorf("mcpserver: caller %q: allowed_tools names %q, which is not a registered tool", caller, tool)
			}
			set[tool] = true
		}
		allowed[caller] = set
	}
	server.AddReceivingMiddleware(toolAllowlist(allowed, logger))
	return nil
}

func toolAllowlist(allowed map[string]map[string]bool, logger *slog.Logger) mcp.Middleware {
	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method != methodListTools && method != methodCallTool {
				return next(ctx, method, req)
			}
			caller := ""
			if extra := req.GetExtra(); extra != nil && extra.TokenInfo != nil {
				caller = extra.TokenInfo.UserID
			}
			tools, known := allowed[caller]
			if known && tools == nil {
				return next(ctx, method, req)
			}

			if method == methodListTools {
				res, err := next(ctx, method, req)
				if err != nil {
					return res, err
				}
				list, ok := res.(*mcp.ListToolsResult)
				if !ok {
					return nil, fmt.Errorf("mcpserver: tools/list returned %T", res)
				}
				filtered := *list
				filtered.Tools = nil
				for _, tool := range list.Tools {
					if tools[tool.Name] {
						filtered.Tools = append(filtered.Tools, tool)
					}
				}
				if filtered.Tools == nil {
					filtered.Tools = []*mcp.Tool{} // "tools" is required on the wire, never null
				}
				return &filtered, nil
			}

			call, ok := req.(*mcp.CallToolRequest)
			if !ok {
				return nil, fmt.Errorf("mcpserver: tools/call request is %T", req)
			}
			if tools[call.Params.Name] {
				return next(ctx, method, req)
			}
			logger.Warn("tool call refused by the caller's allowlist", "caller", caller, "tool", call.Params.Name)
			// The same shape as every other tool error (see mcpError):
			// IsError plus the JSON {code, message} as text.
			return &mcp.CallToolResult{
				IsError: true,
				Content: []mcp.Content{&mcp.TextContent{Text: mcpError(codeForbiddenTool, "tool %q is not allowed for this token", call.Params.Name).Error()}},
			}, nil
		}
	}
}

// registeredTools lists server's tools the way a client sees them, over an
// in-memory session — the go-sdk has no exported registry to read. Called
// before the allowlist middleware is installed, so it sees every tool.
func registeredTools(server *mcp.Server) (map[string]bool, error) {
	ctx := context.Background()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := server.Connect(ctx, serverTransport, nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: list registered tools: %w", err)
	}
	defer func() { _ = serverSession.Close() }()
	clientSession, err := mcp.NewClient(&mcp.Implementation{Name: serverName + "-tool-registry"}, nil).Connect(ctx, clientTransport, nil)
	if err != nil {
		return nil, fmt.Errorf("mcpserver: list registered tools: %w", err)
	}
	defer func() { _ = clientSession.Close() }()

	names := map[string]bool{}
	for tool, err := range clientSession.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("mcpserver: list registered tools: %w", err)
		}
		names[tool.Name] = true
	}
	return names, nil
}
