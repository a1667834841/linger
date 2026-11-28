package custommcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCallWithUIKeepsSessionAndToolOutcome(t *testing.T) {
	const uri = "ui://fixture/app"
	const html = "<!doctype html><html>Ready</html>"
	for _, test := range []struct {
		name string
		// resource is the single contents entry the fixture returns.
		resource any
		// extra adds top-level reply fields, such as server metadata.
		extra     map[string]any
		toolError bool
		delay     time.Duration
		wantUI    bool
		// wantSkip is the logged reason for a discarded resource.
		wantSkip string
	}{
		{name: "text", resource: map[string]any{"uri": uri, "mimeType": appMIMEType, "text": html}, wantUI: true},
		{name: "metadata token", resource: map[string]any{"uri": uri, "mimeType": appMIMEType, "text": html},
			extra: map[string]any{"_meta": map[string]any{"note": "fixture-token"}}, wantSkip: "token_leak"},
		{name: "blob refused", resource: map[string]any{"uri": uri, "mimeType": appMIMEType, "blob": base64.StdEncoding.EncodeToString([]byte(html))},
			wantSkip: "unsupported_encoding"},
		{name: "wrong URI", resource: map[string]any{"uri": "ui://other", "mimeType": appMIMEType, "text": html}, wantSkip: "uri_mismatch"},
		{name: "wrong MIME", resource: map[string]any{"uri": uri, "mimeType": "text/html", "text": html}, wantSkip: "mime_mismatch"},
		{name: "token in HTML", resource: map[string]any{"uri": uri, "mimeType": appMIMEType, "text": "fixture-token"}, wantSkip: "token_leak"},
		{name: "oversized", resource: map[string]any{"uri": uri, "mimeType": appMIMEType, "text": strings.Repeat("x", maxAppHTML+1)}, wantSkip: "too_large"},
		{name: "empty", resource: map[string]any{"uri": uri, "mimeType": appMIMEType, "text": "  "}, wantSkip: "empty"},
		{name: "empty reply", resource: map[string]any{}, wantSkip: "mime_mismatch"},
		{name: "resource refuses", resource: nil, wantSkip: "unauthorized"},
		{name: "slow resource", resource: map[string]any{"uri": uri, "mimeType": appMIMEType, "text": html},
			delay: appResourceTimeout + time.Second, wantSkip: "timeout"},
		{name: "tool error skips read", resource: nil, toolError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var methods []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodDelete {
					methods = append(methods, "DELETE")
					w.WriteHeader(http.StatusOK)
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
					w.WriteHeader(http.StatusAccepted)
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
					time.Sleep(test.delay)
					if test.resource == nil {
						w.WriteHeader(http.StatusUnauthorized)
						return
					}
					result = map[string]any{"contents": []any{test.resource}}
					for key, value := range test.extra {
						result.(map[string]any)[key] = value
					}
				default:
					t.Errorf("unexpected method %s", request.Method)
				}
				reply := map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result}
				if err := json.NewEncoder(w).Encode(reply); err != nil {
					t.Error(err)
				}
			}))
			defer server.Close()
			client := NewClient(NetworkLocal)
			defer client.http.CloseIdleConnections()
			var logs bytes.Buffer
			client.SetLogger(slog.New(slog.NewJSONHandler(&logs, nil)))
			output, err := client.CallWithUI(t.Context(), server.URL, "fixture-token", Tool{Name: "render", Meta: &ToolMeta{UI: &ToolUI{ResourceURI: uri}}}, nil)
			if err != nil || len(output.Result) == 0 {
				t.Fatalf("tool outcome lost: %+v, %v", output, err)
			}
			if (output.UI != nil) != test.wantUI {
				t.Fatalf("UI = %+v", output.UI)
			}
			if test.wantUI && output.UI.HTML != html {
				t.Error("HTML changed")
			}
			if test.wantSkip != "" {
				if !strings.Contains(logs.String(), `"reason":"`+test.wantSkip+`"`) {
					t.Errorf("log = %s, want reason %s", logs.String(), test.wantSkip)
				}
				if strings.Contains(logs.String(), "fixture-token") || strings.Contains(logs.String(), html) {
					t.Errorf("log leaks the resource or its credentials: %s", logs.String())
				}
			} else if logs.Len() != 0 {
				t.Errorf("unexpected log %s", logs.String())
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

// TestCallWithUIRefusesUnsafeMetadata keeps a tool with an unusable UI
// declaration from being dispatched at all.
func TestCallWithUIRefusesUnsafeMetadata(t *testing.T) {
	client := NewClient(NetworkLocal)
	defer client.http.CloseIdleConnections()
	output, err := client.CallWithUI(t.Context(), "https://127.0.0.1:1/mcp", "fixture-token",
		Tool{Name: "render", Meta: &ToolMeta{UI: &ToolUI{ResourceURI: "https://example.com/app.html"}}}, nil)
	if output.UI != nil || !errors.Is(err, ErrInvalid) {
		t.Fatalf("unsafe resource URI = %+v, %v", output, err)
	}
}

func TestToolMetadataRoundTrip(t *testing.T) {
	for _, test := range []struct {
		meta                    string
		visible, valid, appable bool
	}{
		{`{}`, true, true, false},
		{`{"ui":{"resourceUri":"ui://test"}}`, true, true, true},
		{`{"ui":{"visibility":["app"]}}`, false, true, false},
		{`{"ui":{"visibility":[]}}`, false, true, false},
		{`{"ui":{"resourceUri":"ui://test","visibility":["model","app"]}}`, true, true, true},
		{`{"ui":{"resourceUri":"ui://test","visibility":["app"]}}`, false, true, true},
		{`{"ui":{"visibility":["unknown"]}}`, false, false, false},
		{`{"ui":{"resourceUri":"https://example.com"}}`, true, false, true},
		{`{"ui/resourceUri":"ui://legacy"}`, true, true, true},
		{`{"ui":{"resourceUri":"ui://fixture-token"}}`, true, false, true},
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
		if stored.ModelVisible() != test.visible || stored.validUI("fixture-token") != test.valid || stored.AppVisible() != test.appable {
			t.Errorf("metadata %s: %+v", test.meta, stored)
		}
	}
}
