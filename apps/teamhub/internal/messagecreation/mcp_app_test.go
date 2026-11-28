package messagecreation

import (
	"encoding/json"
	"strings"
	"testing"
)

func validMcpAppSnapshot() McpAppSnapshot {
	return McpAppSnapshot{
		Stub: "Weather dashboard", ResourceURI: "ui://weather/view.html",
		HTML:            "<!doctype html><html><body>App</body></html>",
		ToolInput:       json.RawMessage(`{ "city": "Paris" }`),
		ToolResult:      json.RawMessage(`{"content":[{"type":"text","text":"sunny"}]}`),
		OperatorActorID: "actor_owner",
	}
}

func TestNewMcpAppContentBuildsOneTrustedSegment(t *testing.T) {
	content, err := NewMcpAppContent(validMcpAppSnapshot())
	if err != nil || content.RawMessage != "Weather dashboard" || len(content.Segments) != 1 {
		t.Fatalf("content=%+v error=%v", content, err)
	}
	encoded, err := json.Marshal(content.Segments[0])
	if err != nil {
		t.Fatal(err)
	}
	want := `{"type":"mcp_app","content":"Weather dashboard","html":"\u003c!doctype html\u003e\u003chtml\u003e\u003cbody\u003eApp\u003c/body\u003e\u003c/html\u003e","resource_uri":"ui://weather/view.html","tool_input":{"city":"Paris"},"tool_result":{"content":[{"type":"text","text":"sunny"}]},"operator_actor_id":"actor_owner"}`
	if string(encoded) != want {
		t.Fatalf("encoded=%s", encoded)
	}
	var decoded Segment
	if err := json.Unmarshal(encoded, &decoded); err != nil || decoded != content.Segments[0] {
		t.Fatalf("decoded=%+v error=%v", decoded, err)
	}
}

func TestNewMcpAppContentDropsLargeResultAndRejectsInvalidSnapshots(t *testing.T) {
	large := validMcpAppSnapshot()
	large.ToolResult = json.RawMessage(`{"text":"` + strings.Repeat("a", MaxMcpAppToolJSONBytes) + `"}`)
	content, err := NewMcpAppContent(large)
	if err != nil || content.Segments[0].ToolResult != "" {
		t.Fatalf("content=%+v error=%v", content, err)
	}
	for name, change := range map[string]func(*McpAppSnapshot){
		"blank stub":     func(s *McpAppSnapshot) { s.Stub = " " },
		"long stub":      func(s *McpAppSnapshot) { s.Stub = strings.Repeat("a", 1025) },
		"https resource": func(s *McpAppSnapshot) { s.ResourceURI = "https://example.com/view.html" },
		"blank html":     func(s *McpAppSnapshot) { s.HTML = " " },
		"large html":     func(s *McpAppSnapshot) { s.HTML = strings.Repeat("a", 2<<20+1) },
		"array input":    func(s *McpAppSnapshot) { s.ToolInput = json.RawMessage(`[]`) },
		"large input": func(s *McpAppSnapshot) {
			s.ToolInput = json.RawMessage(`{"text":"` + strings.Repeat("a", MaxMcpAppToolJSONBytes) + `"}`)
		},
		"string result": func(s *McpAppSnapshot) { s.ToolResult = json.RawMessage(`"ok"`) },
		"bad operator":  func(s *McpAppSnapshot) { s.OperatorActorID = "bad id" },
	} {
		snapshot := validMcpAppSnapshot()
		change(&snapshot)
		if _, err := NewMcpAppContent(snapshot); err == nil {
			t.Fatalf("%s: NewMcpAppContent accepted %+v", name, snapshot.Stub)
		}
	}
}

func TestNormalizeRejectsWrittenMcpAppSegments(t *testing.T) {
	content, err := NewMcpAppContent(validMcpAppSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Normalize(content.Segments); err == nil {
		t.Fatal("Normalize accepted an mcp_app segment")
	}
	if _, err := NormalizeFileRequest(content.Segments); err == nil {
		t.Fatal("NormalizeFileRequest accepted an mcp_app segment")
	}
	if _, err := Normalize([]Segment{{Type: "text", Content: "hi", OperatorActorID: "actor_owner"}}); err == nil {
		t.Fatal("Normalize accepted a text segment with an operator")
	}
}

func TestAgentVisibleSegmentsReplacesOnlyMcpApps(t *testing.T) {
	content, err := NewMcpAppContent(validMcpAppSnapshot())
	if err != nil {
		t.Fatal(err)
	}
	app, err := json.Marshal(content.Segments[0])
	if err != nil {
		t.Fatal(err)
	}
	raw := json.RawMessage(`[{"type":"text","content":"See "},` + string(app) + `]`)
	projected, err := AgentVisibleSegments(raw)
	if err != nil || string(projected) != `[{"type":"text","content":"See "},{"type":"text","content":"Weather dashboard"}]` {
		t.Fatalf("projected=%s error=%v", projected, err)
	}
	plain := json.RawMessage(`[{"type":"text", "content":"mcp_app"}]`)
	if projected, err := AgentVisibleSegments(plain); err != nil || string(projected) != string(plain) {
		t.Fatalf("projected=%s error=%v", projected, err)
	}
	if _, err := AgentVisibleSegments(json.RawMessage(`{"type":"mcp_app"}`)); err == nil {
		t.Fatal("AgentVisibleSegments accepted a non-array")
	}
}
