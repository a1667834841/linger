package integration_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/simplexai-labs/linger/apps/teamhub/internal/config"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/custommcp"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/externalsource"
)

func TestCustomMCPRefreshReplacesOnlyTheCurrentOwnerCatalog(t *testing.T) {
	allowParallelIntegrationTest(t)
	env, alice, issued, roomID := newAgentCLIIdentity(t, withConfig(func(cfg *config.Config) {
		cfg.ExternalApps.CustomMCPNetwork = custommcp.NetworkLocal
		cfg.ExternalApps.SecretEncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{9}, 32))
	}))
	bob := seedPeerHuman(t, env)
	const base = "/v0/custom-mcp-connections"
	for _, token := range []string{"", customMCPFixtureToken} {
		var mode, discoveries atomic.Int32
		started, release := make(chan struct{}, 1), make(chan struct{})
		mcp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			wantAuth := ""
			if token != "" {
				wantAuth = "Bearer " + token
			}
			if r.Header.Get("Authorization") != wantAuth {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			var request struct {
				ID     int
				Method string
			}
			if json.NewDecoder(r.Body).Decode(&request) != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch request.Method {
			case "initialize":
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":"2025-11-25","capabilities":{"tools":{}}}}`, request.ID)
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/list":
				discoveries.Add(1)
				tools := `[{"name":"old_tool","inputSchema":{"type":"object"}}]`
				switch mode.Load() {
				case 1:
					w.WriteHeader(http.StatusBadGateway)
					return
				case 2:
					tools = `[{"name":"replacement","inputSchema":{"type":"object"}}]`
				case 3:
					tools = `[]`
				case 4:
					started <- struct{}{}
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"tools":%s}}`, request.ID, tools)
			default:
				t.Errorf("unexpected provider operation %q", request.Method)
				w.WriteHeader(http.StatusBadRequest)
			}
		}))
		t.Cleanup(mcp.Close)
		code, _, body := env.request(alice, http.MethodPost, base, map[string]any{
			"name": "Catalog fixture", "endpoint": mcp.URL, "token": token,
		}, "")
		var saved externalsource.CustomMCPConnection
		decode(t, body, &saved)
		if code != http.StatusOK || saved.Description != nil || len(saved.Tools) != 1 {
			t.Fatalf("save legacy request: %d %s", code, body)
		}
		path := base + "/" + saved.ID
		grantPath := "/v0/external-connections/" + saved.ID + "/agent-grants/actor_acme_official"
		if code, _, body := env.request(alice, http.MethodPut, grantPath, map[string]bool{"granted": true}, ""); code != http.StatusOK {
			t.Fatalf("grant: %d %s", code, body)
		}
		list := func() externalsource.CustomMCPConnection {
			t.Helper()
			code, _, body := env.request(alice, http.MethodGet, base, nil, "")
			var result struct {
				Connections []externalsource.CustomMCPConnection
			}
			decode(t, body, &result)
			if code != http.StatusOK || len(result.Connections) != 1 {
				t.Fatalf("list: %d %s", code, body)
			}
			return result.Connections[0]
		}
		refresh := func(who *http.Client, revision int64) (int, []byte) {
			code, _, body := env.request(who, http.MethodPost, path+"/refresh", map[string]any{"revision": revision}, "")
			return code, body
		}
		if code, body := refresh(bob, saved.Revision); code != http.StatusNotFound || discoveries.Load() != 1 {
			t.Fatalf("another owner reached discovery: %d %s", code, body)
		}
		mode.Store(1)
		if code, body := refresh(alice, saved.Revision); code != http.StatusBadGateway {
			t.Fatalf("failed refresh: %d %s", code, body)
		}
		if current := list(); current.Revision != saved.Revision || len(current.Tools) != 1 || current.Tools[0].Name != "old_tool" {
			t.Fatalf("failure changed the saved catalog: %+v", current)
		}
		mode.Store(2)
		if code, body := refresh(alice, saved.Revision); code != http.StatusOK || bytes.Contains(body, []byte(customMCPFixtureToken)) {
			t.Fatalf("refresh: %d", code)
		}
		current := list()
		if current.Revision != saved.Revision+1 || len(current.Tools) != 1 || current.Tools[0].Name != "replacement" || current.HasToken != (token != "") {
			t.Fatalf("refresh did not replace the catalog: %+v", current)
		}
		code, body = postAgentInRoom(t, env, issued.AccessToken, roomID, "/api/agent/v1/apps/tools/search", map[string]any{
			"query": "*", "connection_id": saved.ID,
		})
		if code != http.StatusOK || !bytes.Contains(body, []byte(`"name":"replacement"`)) || bytes.Contains(body, []byte("old_tool")) {
			t.Fatalf("Agent discovery did not return the replacement catalog: %d %s", code, body)
		}
		mode.Store(3)
		if code, body := refresh(alice, current.Revision); code != http.StatusOK || !bytes.Contains(body, []byte(`"tools":[]`)) {
			t.Fatalf("empty list is a successful refresh: %d %s", code, body)
		}
		current = list()
		mode.Store(4)
		done := make(chan int, 1)
		go func(revision int64) {
			code, _ := refresh(alice, revision)
			done <- code
		}(current.Revision)
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			close(release)
			t.Fatal("refresh did not reach discovery")
		}
		code, _, body = env.request(alice, http.MethodPatch, path, map[string]any{
			"revision": current.Revision, "description": "Use for catalog lookup.",
		}, "")
		close(release)
		if code != http.StatusNoContent {
			t.Fatalf("edit while discovery ran: %d %s", code, body)
		}
		if code := <-done; code != http.StatusConflict {
			t.Fatalf("stale discovery overwrote the edited revision: %d", code)
		}
		if current = list(); current.Description == nil || *current.Description != "Use for catalog lookup." || len(current.Tools) != 0 {
			t.Fatalf("concurrent edit or previous catalog was lost: %+v", current)
		}
		if code, _, body := env.request(alice, http.MethodDelete, path, nil, ""); code != http.StatusNoContent {
			t.Fatalf("delete fixture: %d %s", code, body)
		}
	}
}
