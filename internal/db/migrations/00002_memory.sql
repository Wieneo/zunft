-- +goose Up

-- Personal access tokens, e.g. for OpenCode and Crush to use Zunft's MCP server as their owner.
-- Only a SHA-256 hash of the token is stored; the token itself is shown once, at creation.
CREATE TABLE api_tokens (
    id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id      uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    name         text NOT NULL,
    prefix       text NOT NULL,
    token_hash   bytea NOT NULL UNIQUE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    last_used_at timestamptz,
    revoked_at   timestamptz
);
CREATE INDEX api_tokens_user_idx ON api_tokens (user_id);

-- Learned memory (docs/memory.md). The memory engine (Mem0, or Postgres full-text search
-- without a model) stores and searches the text; this table decides who sees an entry and
-- whether it has been reviewed.
CREATE TABLE memory_entries (
    id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    engine_id        text NOT NULL UNIQUE,
    content          text NOT NULL,
    scope            text NOT NULL CHECK (scope IN ('personal', 'repo', 'team', 'global')),
    -- The repo or service a repo-scoped entry is about.
    scope_ref        text NOT NULL DEFAULT '',
    owner_id         uuid REFERENCES users (id) ON DELETE CASCADE,
    status           text NOT NULL CHECK (status IN ('proposed', 'confirmed', 'rejected', 'expired')),
    source           text NOT NULL DEFAULT '',
    source_links     text[] NOT NULL DEFAULT '{}',
    proposed_by_kind text NOT NULL CHECK (proposed_by_kind IN ('user', 'agent', 'system')),
    proposed_by_id   text NOT NULL DEFAULT '',
    proposed_by_name text NOT NULL,
    shared_from      uuid REFERENCES memory_entries (id) ON DELETE SET NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    reviewed_by      uuid REFERENCES users (id) ON DELETE SET NULL,
    reviewed_by_name text NOT NULL DEFAULT '',
    reviewed_at      timestamptz,
    review_note      text NOT NULL DEFAULT '',
    expires_at       timestamptz,
    -- Personal entries belong to someone; shared ones don't.
    CHECK ((scope = 'personal') = (owner_id IS NOT NULL)),
    CHECK (scope <> 'repo' OR scope_ref <> '')
);
CREATE INDEX memory_entries_status_scope_idx ON memory_entries (status, scope);
CREATE INDEX memory_entries_owner_idx ON memory_entries (owner_id) WHERE owner_id IS NOT NULL;
-- Full-text search for the Postgres engine.
CREATE INDEX memory_entries_search_idx ON memory_entries USING gin (to_tsvector('english', content));

-- +goose Down
DROP TABLE memory_entries;
DROP TABLE api_tokens;
