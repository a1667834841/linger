-- +goose Up
ALTER TABLE public.custom_mcp_connections
    ADD COLUMN description text CHECK (char_length(description) <= 2000),
    ADD COLUMN oauth_authorized_revision bigint;

-- +goose Down
ALTER TABLE public.custom_mcp_connections DROP COLUMN description, DROP COLUMN oauth_authorized_revision;
