package agentconnectedapps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/custommcp"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/externalsource"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/messagecreation"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/store"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/typedcard"
	httpapi "github.com/simplexai-labs/linger/contracts-go/teamhubpublic"
)

// An App action is authorized by the snapshot it was rendered from, so each
// failure names one of these and never the connection behind it.
var (
	ErrMcpAppNotFound              = errors.New("MCP App message not found")
	ErrMcpAppForbidden             = errors.New("MCP App action is not allowed")
	ErrMcpAppToolNotAllowed        = errors.New("MCP App tool is not allowed")
	ErrMcpAppConnectionUnavailable = errors.New("MCP App connection is unavailable")
	ErrMcpAppCallFailed            = errors.New("MCP App tool call failed")
	ErrMcpAppCallUnknown           = errors.New("MCP App tool call result is unknown")
)

// McpAppToolCall is one tool an App asks the host to run. The body names only
// the tool and its arguments; the Room, the message, and the caller come from
// the route and the session.
type McpAppToolCall struct {
	AccountID string
	RoomID    string
	MessageID string
	Name      string
	Arguments json.RawMessage
}

// CallMcpAppTool runs one tool an MCP App asks for, authorized by the write
// decision whose card produced the App: a current Room member may act only on
// the snapshot they confirmed, while the connection stays with its owner. The
// tool's structured result is returned unchanged, because a tool-reported
// isError is an ordinary answer; only transport, protocol, and authorization
// failures are errors, and an uncertain one is never retried here.
func (s *Service) CallMcpAppTool(ctx context.Context, input McpAppToolCall) (json.RawMessage, error) {
	if input.AccountID == "" || input.RoomID == "" || input.MessageID == "" || input.Name == "" {
		return nil, ErrInvalid
	}
	arguments, err := mcpAppArguments(input.Arguments)
	if err != nil {
		return nil, err
	}
	queries := store.New(s.pool)
	// One query resolves the caller's membership, the snapshot, and the card it
	// was published against: a Thread Message names its own Room but holds
	// membership in the parent, which collaboration_membership_room_id handles.
	message, err := queries.GetMcpAppMessage(ctx, store.GetMcpAppMessageParams{
		AccountID: input.AccountID, ID: input.MessageID, RoomID: input.RoomID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrMcpAppNotFound
	}
	if err != nil {
		return nil, err
	}
	if !message.CardContextMessageID.Valid {
		return nil, ErrMcpAppForbidden
	}
	decision, err := queries.GetMcpAppCardDecision(ctx, store.GetMcpAppCardDecisionParams{
		MessageID: message.CardContextMessageID.String,
		TenantID:  message.TenantID,
		RoomID:    message.RoomID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrMcpAppForbidden
	}
	if err != nil {
		return nil, err
	}
	// The snapshot belongs to the Agent that asked and the Human who approved it.
	if message.ActorID != decision.DeciderActorID || message.AuthorActorID != decision.RequestedByActorID {
		return nil, ErrMcpAppForbidden
	}
	var request typedcard.ConnectorWriteRequest
	if err := json.Unmarshal(decision.Request, &request); err != nil || request.ConnectionID == "" {
		return nil, ErrMcpAppForbidden
	}
	call, err := s.connections.LoadMcpAppCall(ctx, message.ActorID, request.ConnectionID)
	if err != nil {
		return nil, mcpAppCallError{kind: ErrMcpAppConnectionUnavailable, cause: err}
	}
	tool, ok := mcpAppTool(call.Tools, input.Name)
	if !ok {
		return nil, ErrMcpAppToolNotAllowed
	}
	result, err := s.connections.InvokeMcpAppCall(ctx, message.ActorID, call, tool.Name, arguments)
	if err != nil {
		return nil, mapMcpAppCallError(err)
	}
	return mcpAppToolResult(result)
}

// mcpAppToolResult holds a completed tool's answer to the shape the contract
// promises, so a malformed result stops here instead of reaching a view. The
// tool has already run, so an answer this host cannot read is reported as an
// unknown outcome, never as a call that did not happen. The snapshot budget in
// messagecreation.MaxMcpAppToolJSONBytes does not apply: that budget bounds
// stored tool input and result, while this answer is a live response already
// capped by the client's ordinary response budget. _meta and vendor fields
// survive unchanged for the App to read.
func mcpAppToolResult(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, ErrMcpAppCallUnknown
	}
	var result httpapi.McpAppToolCallResult
	if err := json.Unmarshal(trimmed, &result); err != nil {
		return nil, ErrMcpAppCallUnknown
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return nil, ErrMcpAppCallUnknown
	}
	content, ok := object["content"]
	if !ok {
		return nil, ErrMcpAppCallUnknown
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(content, &blocks); err != nil || blocks == nil && string(bytes.TrimSpace(content)) != "[]" {
		return nil, ErrMcpAppCallUnknown
	}
	for _, block := range blocks {
		body := bytes.TrimSpace(block)
		var head struct {
			Text *string `json:"text"`
			Type string  `json:"type"`
		}
		if len(body) == 0 || body[0] != '{' || json.Unmarshal(body, &head) != nil || head.Type == "" {
			return nil, ErrMcpAppCallUnknown
		}
		if head.Type == "text" && head.Text == nil {
			return nil, ErrMcpAppCallUnknown
		}
	}
	for key, value := range object {
		switch key {
		case "_meta", "structuredContent":
			if !isMcpAppJSONObject(value) {
				return nil, ErrMcpAppCallUnknown
			}
		case "isError":
			literal := string(bytes.TrimSpace(value))
			if literal != "true" && literal != "false" {
				return nil, ErrMcpAppCallUnknown
			}
		}
	}
	return trimmed, nil
}

// isMcpAppJSONObject reports whether a field holds an object, which rejects
// both null and a scalar where the contract promises an object.
func isMcpAppJSONObject(value json.RawMessage) bool {
	trimmed := bytes.TrimSpace(value)
	return len(trimmed) > 0 && trimmed[0] == '{'
}

// mcpAppCallError keeps the failure fixed for the API while the cause stays
// readable to the handler's log, which is the only place it may appear.
type mcpAppCallError struct {
	kind  error
	cause error
}

func (e mcpAppCallError) Error() string { return e.kind.Error() }

func (e mcpAppCallError) Unwrap() []error { return []error{e.kind, e.cause} }

// mcpAppArguments reads tool arguments, which are always one JSON object.
func mcpAppArguments(raw json.RawMessage) (map[string]any, error) {
	if len(bytes.TrimSpace(raw)) > messagecreation.MaxMcpAppToolJSONBytes {
		return nil, ErrInvalid
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return map[string]any{}, nil
	}
	var arguments map[string]any
	if err := json.Unmarshal(trimmed, &arguments); err != nil {
		return nil, ErrInvalid
	}
	if arguments == nil {
		arguments = map[string]any{}
	}
	return arguments, nil
}

// mcpAppTool finds the exact tool the current catalog exposes to Apps, so a
// renamed or model-only tool is refused instead of falling back to an old one.
func mcpAppTool(tools []custommcp.Tool, name string) (custommcp.Tool, bool) {
	for _, tool := range tools {
		if tool.Name == name {
			return tool, tool.AppVisible()
		}
	}
	return custommcp.Tool{}, false
}

// mapMcpAppCallError separates a call that certainly did not reach the tool
// from one that may have run, since only the second is uncertain to the Human.
func mapMcpAppCallError(err error) error {
	var rpcError *custommcp.RPCError
	switch {
	case errors.Is(err, custommcp.ErrNotDispatched), errors.As(err, &rpcError):
		return mcpAppCallError{kind: ErrMcpAppCallFailed, cause: err}
	case errors.Is(err, custommcp.ErrUnauthorized), errors.Is(err, custommcp.ErrOAuthRequired),
		errors.Is(err, externalsource.ErrCustomMCPReauthorization), errors.Is(err, externalsource.ErrNotActive),
		errors.Is(err, externalsource.ErrNotFound):
		return mcpAppCallError{kind: ErrMcpAppConnectionUnavailable, cause: err}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled),
		errors.Is(err, custommcp.ErrUnavailable):
		return mcpAppCallError{kind: ErrMcpAppCallUnknown, cause: err}
	}
	return mcpAppCallError{kind: ErrMcpAppCallFailed, cause: err}
}
