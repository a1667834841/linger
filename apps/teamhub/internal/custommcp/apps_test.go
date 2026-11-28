package custommcp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestCallWithUIKeepsSessionAndToolOutcome(t *testing.T) {
	const uri = "ui://fixture/app"
	const html = "<!doctype html><html>Ready</html>"
	for _, test := range []struct {
		name      string
		resource  any
		toolError bool
		wantUI    bool
	}{
		{"text", map[string]any{"uri": uri, "mimeType": appMIMEType, "text": html}, false, true},
		{"blob", map[string]any{"uri": uri, "mimeType": appMIMEType, "blob": base64.StdEncoding.EncodeToString([]byte(html))}, false, true},
		{"wrong URI", map[string]any{"uri": "ui://other", "mimeType": appMIMEType, "text": html}, false, false},
		{"wrong MIME", map[string]any{"uri": uri, "mimeType": "text/html", "text": html}, false, false},
		{"both encodings", map[string]any{"uri": uri, "mimeType": appMIMEType, "text": html, "blob": ""}, false, false},
		{"token in HTML", map[string]any{"uri": uri, "mimeType": appMIMEType, "text": "fixture-token"}, false, false},
		{"oversized", map[string]any{"uri": uri, "mimeType": appMIMEType, "text": strings.Repeat("x", maxAppHTML+1)}, false, false},
		{"resource refuses", nil, false, false},
		{"tool error skips read", nil, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			var methods []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					methods = append(methods, "DELETE")
					w.WriteHeader(200)
					return
				}
				var request struct {
					ID     int
					Method string
					Params json.RawMessage
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
					return
				}
				methods = append(methods, request.Method)
				w.Header().Set("Content-Type", "application/json")
				var result any
				switch request.Method {
				case "initialize":
					var params struct {
						Capabilities struct {
							Extensions map[string]struct {
								MIMETypes []string `json:"mimeTypes"`
							}
						}
					}
					if err := json.Unmarshal(request.Params, &params); err != nil {
						t.Error(err)
					}
					if !reflect.DeepEqual(params.Capabilities.Extensions["io.modelcontextprotocol/ui"].MIMETypes, []string{appMIMEType}) {
						t.Error("missing UI capability")
					}
					w.Header().Set("MCP-Session-Id", "fixture-session")
					result = map[string]any{"protocolVersion": protocol, "capabilities": map[string]any{"tools": map[string]any{}}}
				case "notifications/initialized":
					w.WriteHeader(202)
					return
				case "tools/call":
					result = map[string]any{"content": []any{}, "isError": test.toolError}
				case "resources/read":
					if r.Header.Get("MCP-Session-Id") != "fixture-session" || r.Header.Get("Authorization") != "Bearer fixture-token" {
						t.Error("resource left authenticated session")
					}
					if string(request.Params) != `{"uri":"ui://fixture/app"}` {
						t.Errorf("params = %s", request.Params)
					}
					if test.resource == nil {
						w.WriteHeader(401)
						return
					}
					result = map[string]any{"contents": []any{test.resource}}
				default:
					t.Errorf("unexpected method %s", request.Method)
				}
				if err := json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			client := NewClient(NetworkLocal)
			defer client.http.CloseIdleConnections()
			output, err := client.CallWithUI(t.Context(), server.URL, "fixture-token", Tool{Name: "render", Meta: &ToolMeta{UI: &ToolUI{ResourceURI: uri}}}, nil)
			if err != nil || len(output.Result) == 0 {
				t.Fatalf("tool outcome lost: %+v, %v", output, err)
			}
			if (output.UI != nil) != test.wantUI {
				t.Fatalf("UI = %+v, error = %v", output.UI, output.UIError)
			}
			if test.wantUI && output.UI.HTML != html {
				t.Error("HTML changed")
			}
			if (output.UIError != nil) != (!test.wantUI && !test.toolError) {
				t.Errorf("UIError = %v", output.UIError)
			}
			want := []string{"initialize", "notifications/initialized", "tools/call"}
			if !test.toolError {
				want = append(want, "resources/read")
			}
			want = append(want, "DELETE")
			if !reflect.DeepEqual(methods, want) {
				t.Errorf("methods = %v, want %v", methods, want)
			}
		})
	}
}

func TestToolMetadataRoundTrip(t *testing.T) {
	for _, test := range []struct {
		meta           string
		visible, valid bool
	}{
		{`{}`, true, true},
		{`{"ui":{"resourceUri":"ui://test"}}`, true, true},
		{`{"ui":{"visibility":["app"]}}`, false, true},
		{`{"ui":{"visibility":[]}}`, false, true},
		{`{"ui":{"visibility":["model","app"]}}`, true, true},
		{`{"ui":{"visibility":["unknown"]}}`, false, false},
		{`{"ui":{"resourceUri":"https://example.com"}}`, true, false},
		{`{"ui/resourceUri":"ui://legacy"}`, true, true},
		{`{"ui":{"resourceUri":"ui://fixture-token"}}`, true, false},
	} {
		var tool Tool
		if err := json.Unmarshal([]byte(fmt.Sprintf(`{"name":"render","inputSchema":{"type":"object"},"_meta":%s}`, test.meta)), &tool); err != nil {
			t.Fatal(err)
		}
		encoded, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		var stored Tool
		if err := json.Unmarshal(encoded, &stored); err != nil {
			t.Fatal(err)
		}
		if stored.ModelVisible() != test.visible || stored.validUI("fixture-token") != test.valid {
			t.Errorf("metadata %s: %+v", test.meta, stored)
		}
	}
}
