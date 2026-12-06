// Package mcpserver registers Medical Service's MCP tools
// (docs/mcp/01-overview.md) and wires them to the Application Services that
// actually do the work (internal/pipeline.Pipeline for Files/Documents/
// Events, internal/ask.Asker for medical.ask). Every handler is a thin
// adapter: validate input (userId, sharing), delegate, shape the response —
// no business logic lives here (docs/mcp/01-overview.md §4: "Внутреннее
// устройство сервиса не является частью MCP API").
//
// medical.delete_document is deliberately not implemented — cascading
// deletion across every derived layer (Timeline, Domain Entities,
// Extraction, Embeddings, FTS, File) is out of scope for this pass; every
// other documented tool is registered.
package mcpserver

import (
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/archer-developer/miranda-medical-card/internal/ask"
	"github.com/archer-developer/miranda-medical-card/internal/config"
	"github.com/archer-developer/miranda-medical-card/internal/linkstore"
	"github.com/archer-developer/miranda-medical-card/internal/pipeline"
)

const (
	serverName    = "miranda-medical-card"
	serverVersion = "0.1.0"
)

// New builds the MCP server with every tool registered. maxFileSizeBytes
// bounds how much medical.upload_document (see documents.go) will read from
// a caller-supplied fileUri. publicBaseURL is the externally reachable
// origin medical.get_document uses to build a document's fileUri (see
// documents.go's fileURI, config.Config.PublicBaseURL) and medical.profile's
// format=file_uri uses to build a link's fileUri (see links.go's linkURI) —
// the plain HTTP GET /files/{fileId} and /links/{linkId} handlers those
// URIs resolve against (NewFileDownloadHandler, NewLinkDownloadHandler) are
// mounted separately by httpserver.New, not registered on this *mcp.Server;
// medical.download_file (files.go) remains the MCP-native way to fetch a
// file with ownership/shared_with re-checked on every call. links backs
// medical.profile's format=file_uri response
// (docs/adr/007-short-lived-file-links-for-profile-export.md) — build it
// with linkstore.New(storage.NewEphemeralLinkRepository(store)). A nil
// logger falls back to slog.Default().
func New(pl *pipeline.Pipeline, asker *ask.Asker, users []config.UserConfig, maxFileSizeBytes int64, publicBaseURL string, links *linkstore.Store, logger *slog.Logger) *mcp.Server {
	if logger == nil {
		logger = slog.Default()
	}
	gate := newUserGate(users)

	server := mcp.NewServer(&mcp.Implementation{Name: serverName, Version: serverVersion}, nil)

	registerFileTools(server, pl, gate, logger)
	registerDocumentTools(server, pl, gate, maxFileSizeBytes, publicBaseURL, logger)
	registerEventTools(server, pl, gate, logger)
	registerFetalMovementTools(server, pl, gate, config.UserLocations(users), logger)
	registerFeedingTools(server, pl, gate, config.UserLocations(users), logger)
	registerDiaperTools(server, pl, gate, config.UserLocations(users), logger)
	registerSleepTools(server, pl, gate, config.UserLocations(users), logger)
	registerVitalSignTools(server, pl, gate, config.UserLocations(users), logger)
	registerAskTool(server, asker, gate, logger)
	registerProfileTool(server, pl, gate, links, publicBaseURL, logger)
	registerTimelineTool(server, pl, gate, config.UserLocations(users), logger)
	registerPlannedActionsTool(server, pl, gate, logger)
	registerDeclinePlannedActionTool(server, pl, gate, logger)
	registerCompletePlannedActionTool(server, pl, gate, logger)
	registerResolveDiagnosisTool(server, pl, gate, logger)
	registerStartMedicationTool(server, pl, gate, logger)
	registerCompleteMedicationTool(server, pl, gate, logger)

	return server
}
