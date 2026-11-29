package agentconnectedapps

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/simplexai-labs/linger/apps/teamhub/internal/custommcp"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/externalsource"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/messagecreation"
)

func TestMcpAppArguments(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "object", raw: `{"a":1}`, want: `{"a":1}`},
		{name: "empty", raw: ``, want: `{}`},
		{name: "null", raw: `null`, want: `{}`},
		{name: "array", raw: `[1]`, wantErr: true},
		{name: "string", raw: `"x"`, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			arguments, err := mcpAppArguments(json.RawMessage(test.raw))
			if test.wantErr {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("want ErrInvalid, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			encoded, err := json.Marshal(arguments)
			if err != nil {
				t.Fatal(err)
			}
			if string(encoded) != test.want {
				t.Fatalf("want %s, got %s", test.want, encoded)
			}
		})
	}
}

func TestMcpAppArgumentsBudget(t *testing.T) {
	t.Parallel()
	oversized := make([]byte, messagecreation.MaxMcpAppToolJSONBytes+1)
	for index := range oversized {
		oversized[index] = 'a'
	}
	raw := append(append([]byte(`{"a":"`), oversized...), '"', '}')
	if _, err := mcpAppArguments(raw); !errors.Is(err, ErrInvalid) {
		t.Fatalf("want ErrInvalid for an oversized payload, got %v", err)
	}
}

func TestMcpAppTool(t *testing.T) {
	t.Parallel()
	appOnly := custommcp.Tool{Name: "write", Meta: &custommcp.ToolMeta{UI: &custommcp.ToolUI{ResourceURI: "ui://write", Visibility: []string{"app"}}}}
	modelOnly := custommcp.Tool{Name: "search", Meta: &custommcp.ToolMeta{UI: &custommcp.ToolUI{ResourceURI: "ui://search", Visibility: []string{"model"}}}}
	catalogs := []custommcp.Tool{appOnly, modelOnly}

	if tool, ok := mcpAppTool(catalogs, "write"); !ok || tool.Name != "write" {
		t.Fatalf("an app-only tool must be callable, got %v %v", tool, ok)
	}
	if _, ok := mcpAppTool(catalogs, "search"); ok {
		t.Fatal("a model-only tool must not be callable from an App")
	}
	if _, ok := mcpAppTool(catalogs, "missing"); ok {
		t.Fatal("a tool outside the current catalog must not resolve")
	}
}

func TestMapMcpAppCallError(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		err  error
		want error
	}{
		{name: "not dispatched", err: custommcp.ErrNotDispatched, want: ErrMcpAppCallFailed},
		{name: "rpc error", err: &custommcp.RPCError{Code: -32000, Message: "boom"}, want: ErrMcpAppCallFailed},
		{name: "unavailable", err: custommcp.ErrUnavailable, want: ErrMcpAppCallUnknown},
		{name: "unauthorized", err: custommcp.ErrUnauthorized, want: ErrMcpAppConnectionUnavailable},
		{name: "reauthorization", err: externalsource.ErrCustomMCPReauthorization, want: ErrMcpAppConnectionUnavailable},
		{name: "not active", err: externalsource.ErrNotActive, want: ErrMcpAppConnectionUnavailable},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			err := mapMcpAppCallError(test.err)
			if !errors.Is(err, test.want) {
				t.Fatalf("want %v, got %v", test.want, err)
			}
			// The fixed message must not carry the third-party text.
			if test.err.Error() != "" && err.Error() == test.err.Error() {
				t.Fatalf("response message leaked the cause: %q", err.Error())
			}
		})
	}
}

func TestMcpAppToolResult(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{name: "text content", raw: `{"content":[{"type":"text","text":"done"}]}`},
		{
			name: "vendor fields and metadata stay",
			raw:  `{"_meta":{"vendor/version":2},"content":[{"type":"image","data":"aGk=","mimeType":"image/png"}],"isError":false,"structuredContent":{"total":1},"vendorOnly":true}`,
		},
		{name: "empty content list", raw: `{"content":[]}`},
		{name: "structured content only", raw: `{"content":[],"structuredContent":{"total":1}}`},
		{name: "no content", raw: `{}`, wantErr: true},
		{name: "null result", raw: `null`, wantErr: true},
		{name: "null content", raw: `{"content":null}`, wantErr: true},
		{name: "content is not an array", raw: `{"content":"done"}`, wantErr: true},
		{name: "block is not an object", raw: `{"content":["done"]}`, wantErr: true},
		{name: "block without a type", raw: `{"content":[{"text":"done"}]}`, wantErr: true},
		{name: "text block without text", raw: `{"content":[{"type":"text"}]}`, wantErr: true},
		{name: "text block with null text", raw: `{"content":[{"type":"text","text":null}]}`, wantErr: true},
		{name: "isError is not a boolean", raw: `{"content":[],"isError":"yes"}`, wantErr: true},
		{name: "isError is null", raw: `{"content":[],"isError":null}`, wantErr: true},
		{name: "structuredContent is not an object", raw: `{"content":[],"structuredContent":[]}`, wantErr: true},
		{name: "structuredContent is null", raw: `{"content":[],"structuredContent":null}`, wantErr: true},
		{name: "metadata is not an object", raw: `{"content":[],"_meta":[]}`, wantErr: true},
		{name: "metadata is null", raw: `{"content":[],"_meta":null}`, wantErr: true},
		{name: "not an object", raw: `[]`, wantErr: true},
		{name: "empty payload", raw: ``, wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got, err := mcpAppToolResult(json.RawMessage(test.raw))
			if test.wantErr {
				// A tool that already answered must report an unknown outcome, because
				// a failed call would claim it never ran.
				if !errors.Is(err, ErrMcpAppCallUnknown) {
					t.Fatalf("mcpAppToolResult(%s) error = %v, want ErrMcpAppCallUnknown", test.raw, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("mcpAppToolResult(%s) error = %v", test.raw, err)
			}
			if string(got) != test.raw {
				t.Fatalf("mcpAppToolResult(%s) = %s, want it unchanged", test.raw, got)
			}
		})
	}
}

// TestMcpAppToolResultKeepsLiveAnswers pins that the stored-snapshot budget does
// not bound a live answer: only the client's ordinary response budget does.
func TestMcpAppToolResultKeepsLiveAnswers(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("a", 2*messagecreation.MaxMcpAppToolJSONBytes)
	raw := json.RawMessage(`{"content":[{"text":"` + text + `","type":"text"}]}`)
	got, err := mcpAppToolResult(raw)
	if err != nil {
		t.Fatalf("mcpAppToolResult(large live answer) error = %v", err)
	}
	if len(got) != len(raw) {
		t.Fatalf("mcpAppToolResult(large live answer) kept %d bytes, want %d", len(got), len(raw))
	}
}
