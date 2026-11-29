package integration_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/simplexai-labs/linger/apps/teamhub/internal/app"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/config"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/custommcp"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/externalsource"
)

const mcpAppFixtureToken = "fixture" + "-app-token"

// mcpAppFixture serves one App tool, one model-only tool and one error result.
type mcpAppFixture struct {
	calls         atomic.Int32
	resourceReads atomic.Int32
}

func (*mcpAppFixture) Discover(_ context.Context, endpoint, token string) ([]custommcp.Tool, error) {
	if endpoint != "https://mcp.example.test/app" || token != mcpAppFixtureToken {
		return nil, custommcp.ErrUnauthorized
	}
	number := json.RawMessage(`{"type":"object","properties":{"value":{"type":"number"}}}`)
	return []custommcp.Tool{
		{
			Name: "chart", Description: "Draw a chart", InputSchema: number,
			Meta: &custommcp.ToolMeta{UI: &custommcp.ToolUI{ResourceURI: "ui://app/chart"}},
		},
		{
			Name: "notes", Description: "Write notes", InputSchema: number,
			Meta: &custommcp.ToolMeta{UI: &custommcp.ToolUI{
				ResourceURI: "ui://app/notes", Visibility: []string{"model"},
			}},
		},
	}, nil
}

func (f *mcpAppFixture) Call(_ context.Context, _, _, tool string, arguments map[string]any) (json.RawMessage, error) {
	f.calls.Add(1)
	if tool != "chart" {
		return nil, custommcp.ErrInvalid
	}
	if arguments["value"] == float64(-1) {
		return json.RawMessage(`{"isError":true,"content":[{"type":"text","text":"Chart failed"}]}`), nil
	}
	return json.Marshal(map[string]any{"content": []any{}, "structuredContent": map[string]any{"value": arguments["value"]}})
}

func (f *mcpAppFixture) CallWithUI(ctx context.Context, endpoint, token string, tool custommcp.Tool, arguments map[string]any) (custommcp.CallResult, error) {
	f.resourceReads.Add(1)
	result, err := f.Call(ctx, endpoint, token, tool.Name, arguments)
	if err != nil {
		return custommcp.CallResult{}, err
	}
	return custommcp.CallResult{
		Result: result,
		UI: &custommcp.UIResource{
			URI:  tool.Meta.UI.ResourceURI,
			HTML: `<!doctype html><html><body><button id="go">Draw</button></body></html>`,
		},
	}, nil
}

func TestMcpAppFromConfirmationThroughAppToolCall(t *testing.T) {
	allowParallelIntegrationTest(t)
	provider := &mcpAppFixture{}
	env, alice, issued, roomID := newAgentCLIIdentity(t,
		withDeps(func(deps *app.Deps) { deps.CustomMCP = provider }),
		withConfig(func(cfg *config.Config) {
			cfg.ExternalApps.ComposioAPIKey = ""
			cfg.ExternalApps.SecretEncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{11}, 32))
		}),
		starting(app.JobQueue),
	)
	callTool := func(client *http.Client, room, message string, payload map[string]any) (int, []byte) {
		t.Helper()
		code, _, body := env.request(client, http.MethodPost,
			"/v0/rooms/"+room+"/messages/"+message+"/mcp-app/tool-calls", payload, "")
		return code, body
	}
	const base = "/v0/custom-mcp-connections"
	if code, _, body := env.request(alice, http.MethodPost, base+"/test", map[string]any{
		"endpoint": "https://mcp.example.test/app", "token": mcpAppFixtureToken,
	}, ""); code != http.StatusOK || !bytes.Contains(body, []byte(`"chart"`)) {
		t.Fatalf("test connection: %d %s", code, body)
	}
	if code, _, body := env.request(alice, http.MethodPost, base, map[string]any{
		"name": "Example App", "endpoint": "https://mcp.example.test/app", "token": mcpAppFixtureToken,
	}, ""); code != http.StatusOK {
		t.Fatalf("save connection: %d %s", code, body)
	}
	code, _, body := env.request(alice, http.MethodGet, base, nil, "")
	if code != http.StatusOK {
		t.Fatalf("list connections: %d %s", code, body)
	}
	var listed struct {
		Connections []externalsource.CustomMCPConnection `json:"connections"`
	}
	decode(t, body, &listed)
	if len(listed.Connections) != 1 {
		t.Fatalf("listed %d custom connectors", len(listed.Connections))
	}
	connector := listed.Connections[0]
	if code, _, body := env.request(alice, http.MethodPut,
		"/v0/external-connections/"+connector.ID+"/agent-grants/actor_acme_official",
		map[string]any{"granted": true}, ""); code != http.StatusOK {
		t.Fatalf("grant: %d %s", code, body)
	}
	const agentTools = "/api/agent/v1/apps/tools/"
	code, body = postAgentInRoom(t, env, issued.AccessToken, roomID, agentTools+"search", map[string]any{
		"query": "draw a chart", "app_key": "custom_mcp", "connection_id": connector.ID,
	})
	if code != http.StatusOK {
		t.Fatalf("search: %d %s", code, body)
	}
	var discovered struct {
		Tools []struct {
			Slug    string `json:"tool_slug"`
			Version string `json:"tool_version"`
		} `json:"tools"`
	}
	decode(t, body, &discovered)
	tool := discovered.Tools[0]
	code, body = postAgentInRoom(t, env, issued.AccessToken, roomID, agentTools+"execute", map[string]any{
		"connection_id": connector.ID, "tool_slug": tool.Slug, "tool_version": tool.Version,
		"arguments": map[string]any{"value": 7},
	})
	var receipt struct {
		Status string `json:"status"`
		ID     string `json:"interaction_id"`
	}
	decode(t, body, &receipt)
	if code != http.StatusOK || receipt.Status != "confirmation_pending" {
		t.Fatalf("request confirmation: %d %s", code, body)
	}
	if provider.resourceReads.Load() != 0 {
		t.Fatal("the App resource was read before approval")
	}
	if code, _, body := env.request(alice, http.MethodPost, "/v0/decisions/"+receipt.ID, map[string]any{
		"expected_version": 1, "decision": "approve",
	}, "approve-"+receipt.ID); code != http.StatusOK {
		t.Fatalf("approve: %d %s", code, body)
	}
	// Approval records the decision and queues its run. The App message exists
	// only after that run succeeds, and a failed run must not
	// wait out the deadline.
	var decisionStatus, decisionMessageID string
	deadline := time.Now().Add(30 * time.Second)
	for {
		if err := env.pool.QueryRow(t.Context(),
			`SELECT status, message_id FROM decisions WHERE id=$1`, receipt.ID).Scan(&decisionStatus, &decisionMessageID); err != nil {
			t.Fatal(err)
		}
		if decisionStatus == "succeeded" {
			break
		}
		if decisionStatus == "failed" || decisionStatus == "unknown" || time.Now().After(deadline) {
			t.Fatalf("decision reached %s", decisionStatus)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if provider.calls.Load() != 1 || provider.resourceReads.Load() != 1 {
		t.Fatalf("approval called %d tools and read %d resources", provider.calls.Load(), provider.resourceReads.Load())
	}

	var appMessageID, appAuthor, appContext string
	var segments []byte
	if err := env.pool.QueryRow(t.Context(), `
		SELECT id, author_actor_id, card_context_message_id, segments
		FROM messages
		WHERE room_id=$1 AND card_context_message_id=$2 AND author_actor_id=$3
		  AND segments @> '[{"type":"mcp_app"}]'::jsonb`,
		roomID, decisionMessageID, "actor_acme_official",
	).Scan(&appMessageID, &appAuthor, &appContext, &segments); err != nil {
		t.Fatalf("the confirmed App message was not published: %v", err)
	}
	var decider, requester string
	if err := env.pool.QueryRow(t.Context(),
		`SELECT decider_actor_id, requested_by_actor_id FROM decisions WHERE id=$1`, receipt.ID,
	).Scan(&decider, &requester); err != nil {
		t.Fatal(err)
	}
	if appAuthor != requester {
		t.Fatalf("App message author %q is not the requesting Agent %q", appAuthor, requester)
	}
	var decoded []struct {
		Type            string          `json:"type"`
		HTML            string          `json:"html"`
		OperatorActorID string          `json:"operator_actor_id"`
		ToolInput       json.RawMessage `json:"tool_input"`
	}
	if err := json.Unmarshal(segments, &decoded); err != nil || len(decoded) != 1 {
		t.Fatalf("App message segments: %v %s", err, segments)
	}
	if decoded[0].Type != "mcp_app" || decoded[0].HTML == "" {
		t.Fatalf("App segment is incomplete: %+v", decoded[0])
	}
	if decoded[0].OperatorActorID != decider {
		t.Fatalf("App segment operator %q is not the decider %q", decoded[0].OperatorActorID, decider)
	}
	// Re-approving the same decision must not publish a second App message.
	if code, _, body := env.request(alice, http.MethodPost, "/v0/decisions/"+receipt.ID, map[string]any{
		"expected_version": 1, "decision": "approve",
	}, "approve-again-"+receipt.ID); code == http.StatusOK {
		t.Fatalf("a settled decision accepted another approval: %s", body)
	}
	// The ordinary decision handoff shares this card context but is not an App.
	var appMessages int
	if err := env.pool.QueryRow(t.Context(),
		`SELECT count(*) FROM messages WHERE room_id=$1 AND card_context_message_id=$2
		  AND segments @> '[{"type":"mcp_app"}]'::jsonb`,
		roomID, decisionMessageID).Scan(&appMessages); err != nil || appMessages != 1 {
		t.Fatalf("published %d App messages: %v", appMessages, err)
	}
	// The App publication must not wake the Agent that requested it.
	var mentioned []string
	if err := env.pool.QueryRow(t.Context(),
		`SELECT message.mentioned_actor_ids FROM messages message
		 JOIN room_events event ON event.resource_id=message.id AND event.room_id=message.room_id
		 WHERE message.id=$1 AND event.event_type='message.created'`,
		appMessageID).Scan(&mentioned); err != nil {
		t.Fatal(err)
	}
	if len(mentioned) != 0 {
		t.Fatalf("the App message mentions %v and would wake Actors", mentioned)
	}

	code, body = callTool(alice, roomID, appMessageID, map[string]any{
		"name": "chart", "arguments": map[string]any{"value": 9},
	})
	if code != http.StatusOK || !bytes.Contains(body, []byte(`"value":9`)) {
		t.Fatalf("App tool call: %d %s", code, body)
	}
	if provider.calls.Load() != 2 || provider.resourceReads.Load() != 1 {
		t.Fatalf("the App call ran %d tools and read %d resources", provider.calls.Load(), provider.resourceReads.Load())
	}
	if code, body = callTool(alice, roomID, appMessageID, map[string]any{
		"name": "chart", "arguments": map[string]any{"value": -1},
	}); code != http.StatusOK || !bytes.Contains(body, []byte(`"isError":true`)) {
		t.Fatalf("a tool error must stay a successful result: %d %s", code, body)
	}
	if code, body = callTool(alice, roomID, appMessageID, map[string]any{
		"name": "chart", "arguments": map[string]any{}, "connection_id": connector.ID,
	}); code != http.StatusBadRequest {
		t.Fatalf("an extra field was accepted: %d %s", code, body)
	}
	if code, body = callTool(alice, roomID, appMessageID, map[string]any{
		"name": "notes", "arguments": map[string]any{"value": 1},
	}); code != http.StatusForbidden || !bytes.Contains(body, []byte("MCP_APP_TOOL_NOT_ALLOWED")) {
		t.Fatalf("a model-only tool was callable from the App: %d %s", code, body)
	}
	if code, body = callTool(alice, roomID, appMessageID, map[string]any{
		"name": "absent", "arguments": map[string]any{},
	}); code != http.StatusForbidden || !bytes.Contains(body, []byte("MCP_APP_TOOL_NOT_ALLOWED")) {
		t.Fatalf("an unknown tool was callable: %d %s", code, body)
	}
	bob := seedPeerHuman(t, env)
	if status, memberBody := putRoomMember(t, env, alice, roomID, "actor_acme_bob", "member"); status != http.StatusOK {
		t.Fatalf("add Bob: %d %s", status, memberBody)
	}
	if code, body = callTool(bob, roomID, appMessageID, map[string]any{
		"name": "chart", "arguments": map[string]any{"value": 1},
	}); code != http.StatusForbidden || !bytes.Contains(body, []byte("MCP_APP_FORBIDDEN")) {
		t.Fatalf("another member drove the App: %d %s", code, body)
	}
	otherRoom := env.createRoom(alice, acmeTenant, "Other "+receipt.ID, "mcp-app-other-"+receipt.ID)
	if code, body = callTool(alice, otherRoom, appMessageID, map[string]any{
		"name": "chart", "arguments": map[string]any{"value": 1},
	}); code != http.StatusNotFound || !bytes.Contains(body, []byte("MCP_APP_NOT_FOUND")) {
		t.Fatalf("the App message resolved outside its Room: %d %s", code, body)
	}
	if code, _, body := env.request(alice, http.MethodDelete, base+"/"+connector.ID, nil, ""); code != http.StatusNoContent {
		t.Fatalf("disconnect: %d %s", code, body)
	}
	if code, body = callTool(alice, roomID, appMessageID, map[string]any{
		"name": "chart", "arguments": map[string]any{"value": 1},
	}); code != http.StatusConflict || !bytes.Contains(body, []byte("MCP_APP_CONNECTION_UNAVAILABLE")) {
		t.Fatalf("a disconnected connector still ran: %d %s", code, body)
	}
}

// A Thread Message names the Thread Room, while the people in it hold
// membership in the parent Room. An App action must resolve that parent
// membership and still refuse a Message that belongs to another Room, because
// the decision and the snapshot stay bound to the Room that holds them.
func TestMcpAppCallInAThreadResolvesParentMembership(t *testing.T) {
	allowParallelIntegrationTest(t)
	provider := &mcpAppFixture{}
	env, alice, _, roomID := newAgentCLIIdentity(t,
		withDeps(func(deps *app.Deps) { deps.CustomMCP = provider }),
		withConfig(func(cfg *config.Config) {
			cfg.ExternalApps.ComposioAPIKey = ""
			cfg.ExternalApps.SecretEncryptionKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{11}, 32))
		}),
		starting(app.JobQueue),
	)
	callTool := func(client *http.Client, room, message string, payload map[string]any) (int, []byte) {
		t.Helper()
		code, _, body := env.request(client, http.MethodPost,
			"/v0/rooms/"+room+"/messages/"+message+"/mcp-app/tool-calls", payload, "")
		return code, body
	}
	const base = "/v0/custom-mcp-connections"
	if code, _, body := env.request(alice, http.MethodPost, base+"/test", map[string]any{
		"endpoint": "https://mcp.example.test/app", "token": mcpAppFixtureToken,
	}, ""); code != http.StatusOK || !bytes.Contains(body, []byte(`"chart"`)) {
		t.Fatalf("test connection: %d %s", code, body)
	}
	if code, _, body := env.request(alice, http.MethodPost, base, map[string]any{
		"name": "Example App", "endpoint": "https://mcp.example.test/app", "token": mcpAppFixtureToken,
	}, ""); code != http.StatusOK {
		t.Fatalf("save connection: %d %s", code, body)
	}
	code, _, body := env.request(alice, http.MethodGet, base, nil, "")
	if code != http.StatusOK {
		t.Fatalf("list connections: %d %s", code, body)
	}
	var listed struct {
		Connections []externalsource.CustomMCPConnection `json:"connections"`
	}
	decode(t, body, &listed)
	if len(listed.Connections) != 1 {
		t.Fatalf("listed %d custom connectors", len(listed.Connections))
	}
	connector := listed.Connections[0]
	if code, _, body := env.request(alice, http.MethodPut,
		"/v0/external-connections/"+connector.ID+"/agent-grants/actor_acme_official",
		map[string]any{"granted": true}, ""); code != http.StatusOK {
		t.Fatalf("grant: %d %s", code, body)
	}

	code, _, body = env.request(alice, http.MethodPost, "/v0/rooms/"+roomID+"/messages", map[string]any{
		"raw_message": "thread root",
		"segments":    []map[string]any{{"type": "text", "content": "thread root"}},
	}, "mcp-app-thread-root")
	if code != http.StatusCreated {
		t.Fatalf("create root: %d %s", code, body)
	}
	var root struct {
		ID string `json:"id"`
	}
	decode(t, body, &root)
	code, _, body = env.request(alice, http.MethodPost,
		"/v0/rooms/"+roomID+"/messages/"+root.ID+"/thread", nil, "mcp-app-thread")
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("create Thread: %d %s", code, body)
	}
	var thread struct {
		Room struct {
			ID string `json:"id"`
		} `json:"room"`
	}
	decode(t, body, &thread)

	const cardID, decisionID, appID = "mcp_app_thread_card", "mcp_app_thread_decision", "mcp_app_thread_app"
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO messages(id,tenant_id,room_id,author_actor_id,body,segments,
 card_context_message_id,message_kind,created_at,human_waiting,continues)
 VALUES ($1,$2,$3,'actor_acme_official','card','[{"type":"text","content":"card"}]'::jsonb,NULL,'conversation',clock_timestamp(),false,false)`,
		cardID, acmeTenant, thread.Room.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO message_cards(message_id,tenant_id,room_id,decision_owner_actor_id,card_type,intent)
 VALUES ($1,$2,$3,'actor_acme_alice','personal_notice','decision_requested')`,
		cardID, acmeTenant, thread.Room.ID); err != nil {
		t.Fatal(err)
	}
	request, err := json.Marshal(map[string]any{"connection_id": connector.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO decisions(id,tenant_id,room_id,message_id,kind,status,
 requested_by_actor_id,decider_actor_id,request,view,answer,decided_at,decided_by_actor_id,finished_at)
 VALUES ($1,$2,$3,$4,'connector_write','succeeded','actor_acme_official','actor_acme_alice',$5::jsonb,'{}'::jsonb,
 '{}'::jsonb,clock_timestamp(),'actor_acme_alice',clock_timestamp())`,
		decisionID, acmeTenant, thread.Room.ID, cardID, request); err != nil {
		t.Fatal(err)
	}
	segments, err := json.Marshal([]map[string]any{{
		"type": "mcp_app", "content": "chart", "resource_uri": "ui://app/chart",
		"html": "<p>chart</p>", "tool_input": map[string]any{}, "operator_actor_id": "actor_acme_alice",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := env.pool.Exec(t.Context(), `INSERT INTO messages(id,tenant_id,room_id,author_actor_id,body,segments,
 card_context_message_id,message_kind,created_at,human_waiting,continues)
 VALUES ($1,$2,$3,'actor_acme_official','chart',$4::jsonb,$5,'conversation',clock_timestamp(),false,false)`,
		appID, acmeTenant, thread.Room.ID, string(segments), cardID); err != nil {
		t.Fatal(err)
	}

	if code, body := callTool(alice, thread.Room.ID, appID, map[string]any{
		"name": "chart", "arguments": map[string]any{"value": 5},
	}); code != http.StatusOK {
		t.Fatalf("a Thread App action was refused: %d %s", code, body)
	}
	if provider.calls.Load() != 1 {
		t.Fatalf("the Thread App action ran %d tools", provider.calls.Load())
	}
	if code, body := callTool(alice, roomID, appID, map[string]any{
		"name": "chart", "arguments": map[string]any{"value": 5},
	}); code != http.StatusNotFound || !bytes.Contains(body, []byte("MCP_APP_NOT_FOUND")) {
		t.Fatalf("a Thread App message resolved in the parent Room: %d %s", code, body)
	}
}
