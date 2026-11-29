package app

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/agentconnectedapps"
)

// callMcpAppTool runs one tool the MCP App in a message asks for. The route and
// the session name the Room, the message, and the caller, so the body chooses
// only a tool and its arguments.
func (a *App) callMcpAppTool(c *gin.Context) {
	var request struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := decodeJSON(c, &request); err != nil || request.Name == "" || len(request.Arguments) == 0 {
		a.writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "the request body must name one tool and its JSON object arguments")
		return
	}
	result, err := a.agentConnectedApps.CallMcpAppTool(c.Request.Context(), agentconnectedapps.McpAppToolCall{
		AccountID: currentPrincipal(c).Session.AccountID,
		RoomID:    c.Param("roomId"),
		MessageID: c.Param("messageId"),
		Name:      request.Name,
		Arguments: request.Arguments,
	})
	if err != nil {
		a.writeMcpAppCallError(c, err)
		return
	}
	c.JSON(http.StatusOK, result)
}

// writeMcpAppCallError answers an App tool call with a fixed code. The cause
// stays in the log because it can carry upstream text.
func (a *App) writeMcpAppCallError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, agentconnectedapps.ErrInvalid):
		a.writeError(c, http.StatusBadRequest, "INVALID_REQUEST", "the request body must name one tool and its JSON object arguments")
	case errors.Is(err, agentconnectedapps.ErrMcpAppNotFound):
		a.writeError(c, http.StatusNotFound, "MCP_APP_NOT_FOUND", "this message has no app available to you")
	case errors.Is(err, agentconnectedapps.ErrMcpAppForbidden):
		a.writeError(c, http.StatusForbidden, "MCP_APP_FORBIDDEN", "only the person who confirmed this app may use it")
	case errors.Is(err, agentconnectedapps.ErrMcpAppToolNotAllowed):
		a.writeError(c, http.StatusForbidden, "MCP_APP_TOOL_NOT_ALLOWED", "this app cannot run that tool")
	case errors.Is(err, agentconnectedapps.ErrMcpAppConnectionUnavailable):
		a.logger.Warn("mcp_app.tool_call_skipped", "outcome", "connection_unavailable", "error", err)
		a.writeError(c, http.StatusConflict, "MCP_APP_CONNECTION_UNAVAILABLE", "the connected app is not available and must be authorized again")
	case errors.Is(err, agentconnectedapps.ErrMcpAppCallUnknown):
		a.logger.Warn("mcp_app.tool_call_failed", "outcome", "unknown", "error", err)
		a.writeError(c, http.StatusGatewayTimeout, "MCP_APP_CALL_UNKNOWN", "the tool call may have run and must not be retried automatically")
	case errors.Is(err, agentconnectedapps.ErrMcpAppCallFailed):
		a.logger.Warn("mcp_app.tool_call_failed", "outcome", "failed", "error", err)
		a.writeError(c, http.StatusBadGateway, "MCP_APP_CALL_FAILED", "the connected app reported a tool failure")
	default:
		a.internalError(c, "call MCP App tool", err)
	}
}
