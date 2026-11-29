package messagecreation

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

const (
	maxMcpAppStubRunes       = 1024
	maxMcpAppHTMLBytes       = 2 << 20
	maxMcpAppResourceURIByte = 2048
	// MaxMcpAppToolJSONBytes bounds the stored tool input and tool result.
	MaxMcpAppToolJSONBytes = 256 << 10
)

// McpAppSnapshot is the UI a confirmed custom MCP tool call declared, read
// once from the server after the call succeeded.
type McpAppSnapshot struct {
	// Stub is the text shown where the App cannot render and the only part
	// an Agent reads.
	Stub        string
	ResourceURI string
	HTML        string
	// ToolInput is the confirmed arguments object.
	ToolInput json.RawMessage
	// ToolResult is the MCP tool result object. A result larger than
	// MaxMcpAppToolJSONBytes is dropped, not rejected: the App then gets a
	// text result built from Stub.
	ToolResult json.RawMessage
	// OperatorActorID is the decider who approved the call.
	OperatorActorID string
}

// NewMcpAppContent builds the content of an MCP App Message. It is the only
// way to create an mcp_app segment: writers cannot send one, so every
// snapshot comes from a confirmed call.
func NewMcpAppContent(snapshot McpAppSnapshot) (Content, error) {
	stub := strings.TrimSpace(snapshot.Stub)
	if stub == "" || utf8.RuneCountInString(stub) > maxMcpAppStubRunes ||
		!strings.HasPrefix(snapshot.ResourceURI, "ui://") || len(snapshot.ResourceURI) > maxMcpAppResourceURIByte ||
		strings.TrimSpace(snapshot.HTML) == "" || len(snapshot.HTML) > maxMcpAppHTMLBytes ||
		!identifierPattern.MatchString(snapshot.OperatorActorID) {
		return Content{}, ErrInvalid
	}
	input, ok := compactObject(snapshot.ToolInput)
	if !ok || len(input) > MaxMcpAppToolJSONBytes {
		return Content{}, ErrInvalid
	}
	var result RawJSON
	if len(snapshot.ToolResult) > 0 {
		compacted, ok := compactObject(snapshot.ToolResult)
		if !ok {
			return Content{}, ErrInvalid
		}
		if len(compacted) <= MaxMcpAppToolJSONBytes {
			result = RawJSON(compacted)
		}
	}
	segment := Segment{
		Type: "mcp_app", Content: stub, Html: snapshot.HTML, ResourceURI: snapshot.ResourceURI,
		ToolInput: RawJSON(input), ToolResult: result, OperatorActorID: snapshot.OperatorActorID,
	}
	return Content{Segments: []Segment{segment}, RawMessage: stub}, nil
}

// RawJSON is a JSON value kept as text so Segment stays comparable.
type RawJSON string

// MarshalJSON writes the value as JSON, not as a string.
func (value RawJSON) MarshalJSON() ([]byte, error) {
	if value == "" {
		return []byte("null"), nil
	}
	return []byte(value), nil
}

// UnmarshalJSON keeps the JSON value as it was encoded.
func (value *RawJSON) UnmarshalJSON(data []byte) error {
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		*value = ""
		return nil
	}
	*value = RawJSON(data)
	return nil
}

func compactObject(raw json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, false
	}
	var compacted bytes.Buffer
	if err := json.Compact(&compacted, trimmed); err != nil {
		return nil, false
	}
	return compacted.Bytes(), true
}

// AgentVisibleSegments replaces each mcp_app segment with a text segment of
// its content, so Agents never receive App HTML, tool data, or the operator.
// Segments without an mcp_app segment are returned unchanged.
func AgentVisibleSegments(raw json.RawMessage) (json.RawMessage, error) {
	if !bytes.Contains(raw, []byte(`"mcp_app"`)) {
		return raw, nil
	}
	var segments []json.RawMessage
	if err := json.Unmarshal(raw, &segments); err != nil {
		return nil, err
	}
	changed := false
	for index, encoded := range segments {
		var head struct {
			Type    string `json:"type"`
			Content string `json:"content"`
		}
		if err := json.Unmarshal(encoded, &head); err != nil {
			return nil, err
		}
		if head.Type != "mcp_app" {
			continue
		}
		text, err := json.Marshal(Segment{Type: "text", Content: head.Content})
		if err != nil {
			return nil, err
		}
		segments[index] = text
		changed = true
	}
	if !changed {
		return raw, nil
	}
	return json.Marshal(segments)
}
