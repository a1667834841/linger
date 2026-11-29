package externalsource

import (
	"context"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/simplexai-labs/linger/apps/teamhub/internal/custommcp"
)

// ErrCustomMCPDescription identifies an invalid or credential-bearing description.
var ErrCustomMCPDescription = errors.New("invalid MCP connector description")

func normalizeCustomMCPDescription(description *string, secrets ...string) (*string, error) {
	if description == nil {
		return nil, nil
	}
	value := strings.TrimSpace(strings.ReplaceAll(*description, "\r\n", "\n"))
	if utf8.RuneCountInString(value) > 2000 || strings.ContainsFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	}) {
		return nil, ErrCustomMCPDescription
	}
	for _, secret := range secrets {
		if secret != "" && strings.Contains(value, secret) {
			return nil, ErrCustomMCPDescription
		}
	}
	return &value, nil
}

// UpdateCustomMCPDescription edits owner-managed guidance without contacting the provider.
func (s *Service) UpdateCustomMCPDescription(ctx context.Context, accountID, tenantID, actorID, id string, revision int64, description string) error {
	owner := customMCPOwner{accountID, tenantID, actorID}
	if err := s.checkOwnedCustomMCP(ctx, owner, id, revision); err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	next, err := advanceCustomMCPRevision(ctx, tx, owner, id, revision)
	if err != nil {
		return err
	}
	access, err := readCustomMCPAccess(ctx, tx, AgentToolConnection{ID: id, Revision: next, OwnerActorID: actorID})
	if err != nil {
		return err
	}
	token, err := s.customMCP.openToken(access.sealed)
	if err != nil {
		return err
	}
	var credentials customMCPCredentials
	if len(access.credentials) != 0 {
		if s.customMCP == nil || s.customMCP.box == nil {
			return ErrManagedKeyStorageMissing
		}
		credentials, err = s.customMCP.openCredentials(access.credentials)
		if err != nil {
			return err
		}
	}
	normalized, err := normalizeCustomMCPDescription(&description, token, credentials.RefreshToken, credentials.Client.ClientSecret)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(ctx, `UPDATE custom_mcp_connections SET description=NULLIF($2,'') WHERE connection_id=$1`, id, normalized); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// CustomMCPToolsRefresh is the revision and full catalog committed by a successful refresh.
type CustomMCPToolsRefresh struct {
	Revision int64            `json:"revision"`
	Tools    []custommcp.Tool `json:"tools"`
}

// RefreshCustomMCPTools discovers tools using the owner's saved credentials.
func (s *Service) RefreshCustomMCPTools(ctx context.Context, accountID, tenantID, actorID, id string, revision int64) (CustomMCPToolsRefresh, error) {
	owner := customMCPOwner{accountID, tenantID, actorID}
	if err := s.checkOwnedCustomMCP(ctx, owner, id, revision); err != nil {
		return CustomMCPToolsRefresh{}, err
	}
	connection := AgentToolConnection{ID: id, Revision: revision, OwnerActorID: actorID}
	tools, access, err := withCustomMCPAccess(ctx, s, connection, func(endpoint, token string) ([]custommcp.Tool, error) {
		return s.TestCustomMCP(ctx, endpoint, token)
	})
	var rpc *custommcp.RPCError
	switch {
	case errors.Is(err, ErrNotActive):
		return CustomMCPToolsRefresh{}, ErrStaleRevision
	case errors.As(err, &rpc):
		return CustomMCPToolsRefresh{}, custommcp.ErrUnavailable
	case err != nil:
		return CustomMCPToolsRefresh{}, err
	}
	if tools == nil {
		tools = []custommcp.Tool{}
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return CustomMCPToolsRefresh{}, err
	}
	defer tx.Rollback(ctx)
	next, err := advanceCustomMCPRevision(ctx, tx, owner, id, revision)
	if err != nil {
		return CustomMCPToolsRefresh{}, err
	}
	// OAuth can rotate credentials without changing the configuration revision.
	// Check the credentials used for discovery after taking the connection lock.
	tag, err := tx.Exec(ctx, `UPDATE custom_mcp_connections SET tools=$2 WHERE connection_id=$1
		AND encrypted_token IS NOT DISTINCT FROM $3 AND NOT oauth_rejected`, id, tools, access.sealed)
	if err != nil {
		return CustomMCPToolsRefresh{}, err
	}
	if tag.RowsAffected() != 1 {
		return CustomMCPToolsRefresh{}, ErrStaleRevision
	}
	if err := tx.Commit(ctx); err != nil {
		return CustomMCPToolsRefresh{}, err
	}
	return CustomMCPToolsRefresh{Revision: next, Tools: tools}, nil
}

func (s *Service) checkOwnedCustomMCP(ctx context.Context, owner customMCPOwner, id string, revision int64) error {
	var current int64
	err := s.pool.QueryRow(ctx, `SELECT c.revision FROM external_connections c
		JOIN custom_mcp_connections m ON m.connection_id=c.id WHERE c.id=$1 AND c.account_id=$2
		AND m.tenant_id=$3 AND m.owner_actor_id=$4 AND c.status='active'`,
		id, owner.accountID, owner.tenantID, owner.actorID).Scan(&current)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case err == nil && current != revision:
		return ErrStaleRevision
	default:
		return err
	}
}

func advanceCustomMCPRevision(ctx context.Context, tx pgx.Tx, owner customMCPOwner, id string, revision int64) (int64, error) {
	var next int64
	err := tx.QueryRow(ctx, `UPDATE external_connections c SET revision=c.revision+1,updated_at=now()
		FROM custom_mcp_connections m WHERE m.connection_id=c.id AND c.id=$1 AND c.account_id=$2
		AND m.tenant_id=$3 AND m.owner_actor_id=$4 AND c.revision=$5 AND c.status='active'
		RETURNING c.revision`, id, owner.accountID, owner.tenantID, owner.actorID, revision).Scan(&next)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrStaleRevision
	}
	return next, err
}
