package agentconnectedapps

import (
	"context"

	"github.com/simplexai-labs/linger/apps/teamhub/internal/messagecreation"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/store"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/typedcard"
)

// ExecuteConfirmedDecision binds a UI snapshot to the same transaction as the outcome.
func (s *Service) ExecuteConfirmedDecision(ctx context.Context, decision typedcard.ClaimedDecision, request typedcard.ConnectorWriteRequest) typedcard.DecisionResult {
	snapshot := messagecreation.McpAppSnapshot{OperatorActorID: decision.DeciderActorID}
	status, outcome, data := s.executeConfirmed(ctx, decision.ID, decision.TenantID, decision.RequestedByActorID, request.ConnectionID, request.Action, &snapshot)
	result := typedcard.DecisionResult{Status: status, Outcome: outcome, Data: data}
	if status != "succeeded" || snapshot.HTML == "" {
		return result
	}
	content, err := messagecreation.NewMcpAppContent(snapshot)
	if err != nil {
		return result
	}
	result.Announce = func(ctx context.Context, queries *store.Queries) error {
		author, err := queries.GetActor(ctx, store.GetActorParams{ID: decision.RequestedByActorID, TenantID: decision.TenantID})
		if err != nil {
			return err
		}
		_, err = messagecreation.Create(ctx, queries, messagecreation.Draft{
			TenantID: decision.TenantID, RoomID: decision.RoomID, Author: author, Content: content,
			CardContextMessageID: decision.MessageID, Validated: true, SuppressMentionSignals: true,
		})
		return err
	}
	return result
}
