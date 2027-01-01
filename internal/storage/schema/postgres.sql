-- Roundpen Phase 1 schema

CREATE EXTENSION IF NOT EXISTS pgcrypto;

-- Users + cookie sessions (password login and per-user API keys)
CREATE TABLE IF NOT EXISTS users (
    username        TEXT PRIMARY KEY,
    email           TEXT NOT NULL DEFAULT '',
    fullname        TEXT NOT NULL DEFAULT '',
    org_name        TEXT NOT NULL DEFAULT '',
    api_key         TEXT NOT NULL,
    role            TEXT NOT NULL DEFAULT 'user',
    password_hash   TEXT,
    auth_provider   TEXT NOT NULL DEFAULT 'local',
    -- gateway: sandbox agents call llmgw with a platform virtual key.
    -- own: the gateway env is withheld so agents use the user's own login
    -- (vendor subscription / free tier) inside the sandbox.
    model_source    TEXT NOT NULL DEFAULT 'gateway',
    about           TEXT NOT NULL DEFAULT '',
    timezone        TEXT NOT NULL DEFAULT '',
    git_name        TEXT NOT NULL DEFAULT '',
    git_email       TEXT NOT NULL DEFAULT '',
    gpg_private_key TEXT NOT NULL DEFAULT '',
    gpg_key_id      TEXT NOT NULL DEFAULT '',
    gpg_sign        BOOLEAN NOT NULL DEFAULT false,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
ALTER TABLE users ADD COLUMN IF NOT EXISTS model_source TEXT NOT NULL DEFAULT 'gateway';
ALTER TABLE users ADD COLUMN IF NOT EXISTS about TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS timezone TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS git_name TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS git_email TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS gpg_private_key TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS gpg_key_id TEXT NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS gpg_sign BOOLEAN NOT NULL DEFAULT false;

CREATE UNIQUE INDEX IF NOT EXISTS uniq_users_api_key ON users (api_key);
CREATE UNIQUE INDEX IF NOT EXISTS uniq_users_email
    ON users (lower(email))
    WHERE email <> '';

CREATE TABLE IF NOT EXISTS sessions (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    token_hash   TEXT NOT NULL,
    expires_at   TIMESTAMPTZ NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    user_agent   TEXT,
    ip           TEXT
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions (user_id);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions (expires_at);
CREATE UNIQUE INDEX IF NOT EXISTS uniq_sessions_token_hash ON sessions (token_hash);

CREATE TABLE IF NOT EXISTS sandboxes (
    id              TEXT PRIMARY KEY,
    container_id    TEXT NOT NULL DEFAULT '',
    image           TEXT NOT NULL,
    status          TEXT NOT NULL,
    workspace_id    TEXT NOT NULL DEFAULT '',
    workspace_path  TEXT NOT NULL DEFAULT '',
    metadata        JSONB NOT NULL DEFAULT '{}',
    ttl_seconds     INTEGER NOT NULL DEFAULT 1800,
    expires_at      TIMESTAMPTZ,
    last_active_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at      TIMESTAMPTZ
);

-- Human-readable label (added after initial MVP schema).
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS name TEXT NOT NULL DEFAULT '';
-- Free-form category for agent resolution (e.g. Browser, Code).
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT '';
-- At most one default sandbox per non-empty category.
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS is_default BOOLEAN NOT NULL DEFAULT false;

CREATE INDEX IF NOT EXISTS sandboxes_status_idx ON sandboxes (status) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS sandboxes_expires_at_idx ON sandboxes (expires_at) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS sandboxes_category_idx ON sandboxes (lower(category)) WHERE deleted_at IS NULL AND category <> '';
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS owner TEXT NOT NULL DEFAULT '';
UPDATE sandboxes SET owner = 'admin' WHERE owner = '';
CREATE INDEX IF NOT EXISTS sandboxes_owner_idx ON sandboxes (owner) WHERE deleted_at IS NULL;

DROP INDEX IF EXISTS sandboxes_name_uniq;
CREATE UNIQUE INDEX IF NOT EXISTS sandboxes_owner_name_uniq
    ON sandboxes (owner, lower(name))
    WHERE deleted_at IS NULL AND name <> '';
DROP INDEX IF EXISTS sandboxes_category_default_uniq;
CREATE UNIQUE INDEX IF NOT EXISTS sandboxes_owner_category_default_uniq
    ON sandboxes (owner, lower(category))
    WHERE deleted_at IS NULL AND is_default AND category <> '';

-- LLM gateway (virtual keys, request log). Providers live in setting_items
-- (kind 'llm') since the multi-provider rework; llmgw_upstreams is retired.
DROP TABLE IF EXISTS llmgw_upstreams;

CREATE TABLE IF NOT EXISTS llmgw_virtual_keys (
    key             TEXT PRIMARY KEY,
    name            TEXT NOT NULL,
    enabled         BOOLEAN NOT NULL DEFAULT true,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS llmgw_transactions (
    id                          BIGSERIAL PRIMARY KEY,
    request_id                  TEXT NOT NULL,
    virtual_key                 TEXT NOT NULL DEFAULT '',
    virtual_name                TEXT NOT NULL DEFAULT '',
    provider                    TEXT NOT NULL,
    method                      TEXT NOT NULL,
    path                        TEXT NOT NULL,
    upstream_url                TEXT NOT NULL DEFAULT '',
    status_code                 INTEGER NOT NULL,
    request_bytes               BIGINT NOT NULL DEFAULT 0,
    response_bytes              BIGINT NOT NULL DEFAULT 0,
    duration_ms                 BIGINT NOT NULL DEFAULT 0,
    error                       TEXT NOT NULL DEFAULT '',
    request_body                TEXT,
    response_body               TEXT,
    upstream_request_body       TEXT,
    request_truncated           BOOLEAN NOT NULL DEFAULT false,
    response_truncated          BOOLEAN NOT NULL DEFAULT false,
    upstream_request_truncated  BOOLEAN NOT NULL DEFAULT false,
    created_at                  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Apply migration 0045 to existing transaction tables as well as new ones.
ALTER TABLE llmgw_transactions
    ADD COLUMN IF NOT EXISTS user_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS prompt_tokens INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS completion_tokens INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS total_tokens INTEGER NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS llmgw_free_usage (
    user_id             TEXT PRIMARY KEY,
    prompt_tokens       BIGINT NOT NULL DEFAULT 0,
    completion_tokens   BIGINT NOT NULL DEFAULT 0,
    total_tokens        BIGINT NOT NULL DEFAULT 0,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS llmgw_tx_created_idx ON llmgw_transactions (created_at DESC);
CREATE INDEX IF NOT EXISTS llmgw_tx_vk_idx ON llmgw_transactions (virtual_key, created_at DESC);
CREATE INDEX IF NOT EXISTS llmgw_tx_provider_idx ON llmgw_transactions (provider, created_at DESC);

-- Agent memory (short-term session JSONB + long-term pgvector)
CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS memory_short (
    id          TEXT PRIMARY KEY,
    session_id  TEXT NOT NULL,
    payload     JSONB NOT NULL DEFAULT '{}',
    expires_at  TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS memory_short_session_idx ON memory_short (session_id, created_at DESC);
CREATE INDEX IF NOT EXISTS memory_short_expires_idx ON memory_short (expires_at) WHERE expires_at IS NOT NULL;

CREATE TABLE IF NOT EXISTS memory_long (
    id                TEXT PRIMARY KEY,
    agent_id          TEXT NOT NULL,
    user_id           TEXT NOT NULL DEFAULT '',
    kind              TEXT NOT NULL CHECK (kind IN ('fact', 'preference', 'episodic')),
    content           TEXT NOT NULL,
    metadata          JSONB NOT NULL DEFAULT '{}',
    source_session_id TEXT,
    embedding         VECTOR(1024),
    importance        SMALLINT NOT NULL DEFAULT 50 CHECK (importance BETWEEN 0 AND 100),
    last_used_at      TIMESTAMPTZ,
    use_count         INTEGER NOT NULL DEFAULT 0,
    expires_at        TIMESTAMPTZ,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS memory_long_agent_importance_idx ON memory_long (agent_id, importance DESC);
CREATE INDEX IF NOT EXISTS memory_long_expires_idx ON memory_long (expires_at) WHERE expires_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS memory_long_user_idx ON memory_long (user_id) WHERE user_id <> '';
CREATE INDEX IF NOT EXISTS memory_long_run_idx ON memory_long (source_session_id)
    WHERE source_session_id IS NOT NULL AND source_session_id <> '';
CREATE INDEX IF NOT EXISTS memory_long_embedding_hnsw_idx ON memory_long
    USING hnsw (embedding vector_cosine_ops);

-- Upgrade paths for DBs that already had memory_long without user_id/updated_at
ALTER TABLE memory_long ADD COLUMN IF NOT EXISTS user_id TEXT NOT NULL DEFAULT '';
ALTER TABLE memory_long ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();
CREATE INDEX IF NOT EXISTS memory_long_user_idx ON memory_long (user_id) WHERE user_id <> '';
CREATE INDEX IF NOT EXISTS memory_long_run_idx ON memory_long (source_session_id)
    WHERE source_session_id IS NOT NULL AND source_session_id <> '';

-- Sandbox resource limits (from resolved template at create time)
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS cpu_count INTEGER NOT NULL DEFAULT 1;
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS memory_mb INTEGER NOT NULL DEFAULT 512;
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS disk_size_mb INTEGER NOT NULL DEFAULT 5120;
-- Sandboxes no longer pin a template build: images are built in CI and the
-- catalog row carries the artifact.
ALTER TABLE sandboxes DROP COLUMN IF EXISTS template_build_id;

-- Image catalog. Rows are seeded at boot from ROUNDPEN_AGENT_IMAGE /
-- ROUNDPEN_BROWSER_IMAGE; the in-app registry UI and build pipeline were
-- removed 2026-09-20 and images are built in CI.
CREATE TABLE IF NOT EXISTS templates (
    id              TEXT PRIMARY KEY,
    namespace       TEXT NOT NULL DEFAULT 'default',
    name            TEXT NOT NULL,
    description     TEXT NOT NULL DEFAULT '',
    profile         TEXT NOT NULL DEFAULT 'dev',
    slot            TEXT NOT NULL DEFAULT 'agent',
    public          BOOLEAN NOT NULL DEFAULT false,
    spawn_count     BIGINT NOT NULL DEFAULT 0,
    build_count     INTEGER NOT NULL DEFAULT 1,
    last_spawned_at TIMESTAMPTZ,
    created_by      TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    artifact_ref    TEXT NOT NULL DEFAULT '',
    base_image      TEXT NOT NULL DEFAULT '',
    cpu_count       INTEGER NOT NULL DEFAULT 1,
    memory_mb       INTEGER NOT NULL DEFAULT 512,
    disk_size_mb    INTEGER NOT NULL DEFAULT 5120,
    envd_version    TEXT NOT NULL DEFAULT '0.0.0-roundpen',
    start_cmd       TEXT NOT NULL DEFAULT '',
    snapshot        BOOLEAN NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX IF NOT EXISTS templates_namespace_name_uniq
    ON templates (namespace, name);

-- Slot model: agent (OCI) | browser (qcow2) | mobile (reserved)
ALTER TABLE templates ADD COLUMN IF NOT EXISTS slot TEXT NOT NULL DEFAULT 'agent';
UPDATE templates SET slot = 'browser' WHERE lower(profile) = 'browser' AND (slot = '' OR slot = 'agent');
UPDATE templates SET slot = 'agent' WHERE slot IS NULL OR slot = '';
CREATE INDEX IF NOT EXISTS templates_slot_idx ON templates (slot);

-- Artifact columns moved off the removed build tables onto the catalog row.
ALTER TABLE templates ADD COLUMN IF NOT EXISTS artifact_ref TEXT NOT NULL DEFAULT '';
ALTER TABLE templates ADD COLUMN IF NOT EXISTS base_image TEXT NOT NULL DEFAULT '';
ALTER TABLE templates ADD COLUMN IF NOT EXISTS cpu_count INTEGER NOT NULL DEFAULT 1;
ALTER TABLE templates ADD COLUMN IF NOT EXISTS memory_mb INTEGER NOT NULL DEFAULT 512;
ALTER TABLE templates ADD COLUMN IF NOT EXISTS disk_size_mb INTEGER NOT NULL DEFAULT 5120;
ALTER TABLE templates ADD COLUMN IF NOT EXISTS envd_version TEXT NOT NULL DEFAULT '0.0.0-roundpen';
ALTER TABLE templates ADD COLUMN IF NOT EXISTS start_cmd TEXT NOT NULL DEFAULT '';
ALTER TABLE templates ADD COLUMN IF NOT EXISTS snapshot BOOLEAN NOT NULL DEFAULT false;

-- One-time backfill from the pre-removal default-tag build, then drop the build
-- tables. Guarded so the schema stays replayable once they are gone.
DO $$
BEGIN
    IF to_regclass('template_tags') IS NOT NULL AND to_regclass('template_builds') IS NOT NULL THEN
        UPDATE templates t SET
            artifact_ref = b.artifact_ref,
            base_image   = b.base_image,
            cpu_count    = b.cpu_count,
            memory_mb    = b.memory_mb,
            disk_size_mb = b.disk_size_mb,
            envd_version = b.envd_version,
            start_cmd    = b.start_cmd,
            snapshot     = b.snapshot
        FROM template_tags tg
        JOIN template_builds b ON b.id = tg.build_id
        WHERE tg.template_id = t.id
          AND tg.tag = 'default'
          AND t.artifact_ref = '';
    END IF;
END $$;

DROP TABLE IF EXISTS template_build_logs;
DROP TABLE IF EXISTS template_tags;
DROP TABLE IF EXISTS template_builds;

-- Mutable app settings (admin UI; env seeds on first boot)
CREATE TABLE IF NOT EXISTS app_settings (
    id          TEXT PRIMARY KEY DEFAULT 'global',
    payload     JSONB NOT NULL DEFAULT '{}',
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Agent Web UI sessions (ACP gateway)
CREATE TABLE IF NOT EXISTS agent_sessions (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    title        TEXT NOT NULL DEFAULT '',
    provider_id  TEXT NOT NULL DEFAULT 'mock',
    sandbox_id   TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'active',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_sessions_user_idx ON agent_sessions (user_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS agent_messages (
    id           TEXT PRIMARY KEY,
    session_id   TEXT NOT NULL REFERENCES agent_sessions (id) ON DELETE CASCADE,
    role         TEXT NOT NULL,
    content      TEXT NOT NULL DEFAULT '',
    meta         JSONB,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_messages_session_idx ON agent_messages (session_id, created_at);

-- Assistants: user-facing agent profiles (constitution). Sandboxes remain implementation detail.
CREATE TABLE IF NOT EXISTS assistants (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    bio             TEXT NOT NULL DEFAULT '',
    identity_mode   TEXT NOT NULL DEFAULT 'proxy_user'
        CHECK (identity_mode IN ('proxy_user', 'independent')),
    capabilities    JSONB NOT NULL DEFAULT '{"shell":true,"browser":true,"mobile":false,"desktop":false}',
    network_tier    TEXT NOT NULL DEFAULT 'dev_sites'
        CHECK (network_tier IN ('none', 'dev_sites', 'all')),
    network_allowlist JSONB NOT NULL DEFAULT '[]',
    directory_grants  JSONB NOT NULL DEFAULT '[]',
    status          TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'disabled')),
    kind            TEXT NOT NULL DEFAULT 'user'
        CHECK (kind IN ('user', 'system', 'coordinator')),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS assistants_user_idx ON assistants (user_id, updated_at DESC);
ALTER TABLE assistants ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'user';
ALTER TABLE assistants ADD COLUMN IF NOT EXISTS im_channels JSONB NOT NULL DEFAULT '{}';
CREATE UNIQUE INDEX IF NOT EXISTS assistants_user_system_active_idx
    ON assistants (user_id)
    WHERE kind = 'system' AND status = 'active';

-- Widen assistants.kind for upgrades from user|system-only installs.
DO $$
BEGIN
    ALTER TABLE assistants DROP CONSTRAINT IF EXISTS assistants_kind_check;
    ALTER TABLE assistants DROP CONSTRAINT IF EXISTS assistants_kind_ck;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'assistants_kind_ck'
    ) THEN
        ALTER TABLE assistants
            ADD CONSTRAINT assistants_kind_ck
            CHECK (kind IN ('user', 'system', 'coordinator'));
    END IF;
END $$;

ALTER TABLE agent_sessions
    ADD COLUMN IF NOT EXISTS assistant_id TEXT REFERENCES assistants (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS agent_sessions_assistant_idx
    ON agent_sessions (assistant_id, updated_at DESC);

-- Fixed per-user environment slots (one machine per slot)
CREATE TABLE IF NOT EXISTS user_environments (
    user_id      TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    slot         TEXT NOT NULL,
    sandbox_id   TEXT NOT NULL,
    template_id  TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, slot)
);
CREATE INDEX IF NOT EXISTS user_environments_sandbox_idx ON user_environments (sandbox_id);

-- Browser explore / verify tasks (backed by an agent session)
CREATE TABLE IF NOT EXISTS browser_tasks (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    url          TEXT NOT NULL,
    brief        TEXT NOT NULL DEFAULT '',
    session_id   TEXT REFERENCES agent_sessions (id) ON DELETE SET NULL,
    status       TEXT NOT NULL DEFAULT 'open',
    prompt       TEXT NOT NULL DEFAULT '',
    report       JSONB,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS browser_tasks_user_idx ON browser_tasks (user_id, created_at DESC);

-- Per-user git tokens (never baked into images). Injected into guest $HOME/.roundpen/git.
CREATE TABLE IF NOT EXISTS user_git_credentials (
    id           TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    provider     TEXT NOT NULL DEFAULT 'gitea',
    host         TEXT NOT NULL,
    username     TEXT NOT NULL DEFAULT '',
    label        TEXT NOT NULL DEFAULT '',
    token        TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, host)
);
CREATE INDEX IF NOT EXISTS user_git_credentials_user_idx ON user_git_credentials (user_id, host);

-- Assist tickets: human-in-the-loop requests raised by assistants (not auto on soft deny).
CREATE TABLE IF NOT EXISTS assist_tickets (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    assistant_id    TEXT NOT NULL REFERENCES assistants (id) ON DELETE CASCADE,
    session_id      TEXT NOT NULL DEFAULT '',
    kind            TEXT NOT NULL DEFAULT 'permission'
        CHECK (kind IN ('permission', 'policy_apply', 'captcha', 'other')),
    status          TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'resolved', 'rejected', 'cancelled')),
    title           TEXT NOT NULL DEFAULT '',
    reason          TEXT NOT NULL DEFAULT '',
    context_summary TEXT NOT NULL DEFAULT '',
    ask_human       TEXT NOT NULL DEFAULT '',
    payload         JSONB NOT NULL DEFAULT '{}',
    resolution      TEXT NOT NULL DEFAULT '',
    resolution_note TEXT NOT NULL DEFAULT '',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    resolved_at     TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS assist_tickets_user_pending_idx
    ON assist_tickets (user_id, status, updated_at DESC);
CREATE INDEX IF NOT EXISTS assist_tickets_assistant_idx
    ON assist_tickets (assistant_id, status, updated_at DESC);

-- Soft-deny audit (no human ticket unless assistant applies).
CREATE TABLE IF NOT EXISTS policy_denials (
    id              TEXT PRIMARY KEY,
    user_id         TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    assistant_id    TEXT NOT NULL REFERENCES assistants (id) ON DELETE CASCADE,
    session_id      TEXT NOT NULL DEFAULT '',
    dimension       TEXT NOT NULL,
    target          TEXT NOT NULL DEFAULT '',
    reason          TEXT NOT NULL DEFAULT '',
    appliable       BOOLEAN NOT NULL DEFAULT TRUE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS policy_denials_assistant_idx
    ON policy_denials (assistant_id, created_at DESC);

-- Issues & tasks: durable work items created in conversation, with versioned spec/plan docs.
-- Short keys (ISS-12 / TSK-34 / DOC-88) come from per-install sequences so humans and the
-- agent can reference work items by name; uuid stays the primary key like other tables.

CREATE SEQUENCE IF NOT EXISTS issue_key_seq;
CREATE SEQUENCE IF NOT EXISTS task_key_seq;
CREATE SEQUENCE IF NOT EXISTS issue_doc_key_seq;

CREATE TABLE IF NOT EXISTS issues (
    id           TEXT PRIMARY KEY,
    key          TEXT NOT NULL UNIQUE,
    user_id      TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    assistant_id TEXT REFERENCES assistants (id) ON DELETE SET NULL,
    session_id   TEXT NOT NULL DEFAULT '',
    title        TEXT NOT NULL,
    summary      TEXT NOT NULL DEFAULT '',
    pr_url       TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'new'
        CHECK (status IN (
            'new', 'spec_review', 'needs_discussion', 'triaged', 'claimed',
            'running', 'verified', 'needs_review', 'failed', 'closed', 'cancelled'
        )),
    origin       TEXT NOT NULL DEFAULT 'chat'
        CHECK (origin IN ('chat', 'console')),
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    closed_at    TIMESTAMPTZ
);
ALTER TABLE issues ADD COLUMN IF NOT EXISTS pr_url TEXT NOT NULL DEFAULT '';

-- Kanban status rename (idempotent upgrade from drafting/specced/… legacy set).
-- Drop the old check first: UPDATE to the new labels would otherwise violate it.
DO $$
BEGIN
    ALTER TABLE issues DROP CONSTRAINT IF EXISTS issues_status_check;
END $$;
UPDATE issues SET status = CASE status
    WHEN 'drafting'    THEN 'new'
    WHEN 'specced'     THEN 'spec_review'
    WHEN 'planned'     THEN 'triaged'
    WHEN 'in_progress' THEN 'running'
    WHEN 'done'        THEN 'closed'
    ELSE status
END
WHERE status IN ('drafting', 'specced', 'planned', 'in_progress', 'done');
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'issues_status_check'
    ) THEN
        ALTER TABLE issues
            ADD CONSTRAINT issues_status_check
            CHECK (status IN (
                'new', 'spec_review', 'needs_discussion', 'triaged', 'claimed',
                'running', 'verified', 'needs_review', 'failed', 'closed', 'cancelled'
            ));
    END IF;
END $$;
ALTER TABLE issues ALTER COLUMN status SET DEFAULT 'new';

-- Anti-thrash / claim lease fields for the Kanban board.
ALTER TABLE issues ADD COLUMN IF NOT EXISTS discussion_round INTEGER NOT NULL DEFAULT 0;
ALTER TABLE issues ADD COLUMN IF NOT EXISTS review_round INTEGER NOT NULL DEFAULT 0;
ALTER TABLE issues ADD COLUMN IF NOT EXISTS claim_owner TEXT NOT NULL DEFAULT '';
ALTER TABLE issues ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMPTZ;
ALTER TABLE issues ADD COLUMN IF NOT EXISTS last_status_from TEXT NOT NULL DEFAULT '';
ALTER TABLE issues ADD COLUMN IF NOT EXISTS last_evidence TEXT NOT NULL DEFAULT '';
ALTER TABLE issues ADD COLUMN IF NOT EXISTS last_board_scan_at TIMESTAMPTZ;

CREATE TABLE IF NOT EXISTS issue_transitions (
    id           TEXT PRIMARY KEY,
    issue_id     TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    user_id      TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    from_status  TEXT NOT NULL,
    to_status    TEXT NOT NULL,
    actor_kind   TEXT NOT NULL DEFAULT 'human'
        CHECK (actor_kind IN ('human', 'agent', 'sysadmin', 'system')),
    actor_id     TEXT NOT NULL DEFAULT '',
    reason       TEXT NOT NULL DEFAULT '',
    evidence     TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS issue_transitions_issue_idx
    ON issue_transitions (issue_id, created_at DESC);

CREATE INDEX IF NOT EXISTS issues_user_status_idx ON issues (user_id, status, updated_at DESC);
CREATE INDEX IF NOT EXISTS issues_assistant_idx ON issues (assistant_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS issues_session_idx ON issues (session_id) WHERE session_id <> '';

CREATE TABLE IF NOT EXISTS tasks (
    id           TEXT PRIMARY KEY,
    key          TEXT NOT NULL UNIQUE,
    issue_id     TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    user_id      TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    position     INTEGER NOT NULL DEFAULT 0,
    title        TEXT NOT NULL,
    detail       TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL DEFAULT 'todo'
        CHECK (status IN ('todo', 'in_progress', 'done', 'blocked', 'cancelled')),
    session_id   TEXT NOT NULL DEFAULT '',
    assistant_id TEXT REFERENCES assistants (id) ON DELETE SET NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    done_at      TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS tasks_issue_position_idx ON tasks (issue_id, position, created_at);
CREATE INDEX IF NOT EXISTS tasks_user_status_idx ON tasks (user_id, status, updated_at DESC);
CREATE INDEX IF NOT EXISTS tasks_session_idx ON tasks (session_id) WHERE session_id <> '';

CREATE TABLE IF NOT EXISTS issue_docs (
    id           TEXT PRIMARY KEY,
    key          TEXT NOT NULL UNIQUE,
    issue_id     TEXT NOT NULL REFERENCES issues (id) ON DELETE CASCADE,
    task_id      TEXT REFERENCES tasks (id) ON DELETE CASCADE,
    kind         TEXT NOT NULL CHECK (kind IN ('spec', 'plan')),
    version      INTEGER NOT NULL,
    status       TEXT NOT NULL DEFAULT 'draft'
        CHECK (status IN ('draft', 'current', 'superseded')),
    title        TEXT NOT NULL DEFAULT '',
    content_md   TEXT NOT NULL,
    author_type  TEXT NOT NULL DEFAULT 'assistant' CHECK (author_type IN ('user', 'assistant')),
    assistant_id TEXT REFERENCES assistants (id) ON DELETE SET NULL,
    session_id   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (issue_id, kind, version)
);
CREATE INDEX IF NOT EXISTS issue_docs_issue_kind_idx ON issue_docs (issue_id, kind, version DESC);
CREATE INDEX IF NOT EXISTS issue_docs_task_idx ON issue_docs (task_id) WHERE task_id IS NOT NULL;

-- tasks.plan_doc_id -> issue_docs(id): added after both tables exist (circular reference).
-- ADD COLUMN IF NOT EXISTS keeps the embedded schema re-executable on every boot.
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS plan_doc_id TEXT REFERENCES issue_docs (id) ON DELETE SET NULL;


-- OAuth2 federated login (GitHub / self-hosted Gitea).
-- oauth_providers: one row per remote OAuth app (a Gitea instance = one row).
CREATE TABLE IF NOT EXISTS oauth_providers (
    id            TEXT PRIMARY KEY,
    kind          TEXT NOT NULL DEFAULT 'gitea',
    scheme        TEXT NOT NULL DEFAULT 'https',
    host          TEXT NOT NULL,
    label         TEXT NOT NULL DEFAULT '',
    client_id     TEXT NOT NULL DEFAULT '',
    client_secret TEXT NOT NULL DEFAULT '',
    scopes        TEXT NOT NULL DEFAULT '',
    auth_url      TEXT NOT NULL DEFAULT '',
    token_url     TEXT NOT NULL DEFAULT '',
    api_url       TEXT NOT NULL DEFAULT '',
    enabled       BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (kind, host)
);

-- user_identities: remote account linked to a local user; holds the tokens that
-- are projected into the guest git credentials (a manual PAT wins per host).
-- provider_id is not a FK: official relay bindings (github-cloud) are not rows
-- in oauth_providers. DeleteProvider removes matching identities in app code.
CREATE TABLE IF NOT EXISTS user_identities (
    id               TEXT PRIMARY KEY,
    user_id          TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    provider_id      TEXT NOT NULL,
    subject          TEXT NOT NULL,
    login            TEXT NOT NULL DEFAULT '',
    name             TEXT NOT NULL DEFAULT '',
    email            TEXT NOT NULL DEFAULT '',
    access_token     TEXT NOT NULL DEFAULT '',
    refresh_token    TEXT NOT NULL DEFAULT '',
    token_expires_at TIMESTAMPTZ,
    scopes           TEXT NOT NULL DEFAULT '',
    last_login_at    TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (provider_id, subject),
    UNIQUE (user_id, provider_id)
);
CREATE INDEX IF NOT EXISTS user_identities_user_idx ON user_identities (user_id);
-- Upgrades from 0019 kept the FK; drop it so github-cloud links can insert.
ALTER TABLE user_identities DROP CONSTRAINT IF EXISTS user_identities_provider_id_fkey;

-- oauth_states: single-use authorization state (PKCE verifier + link-flow owner).
CREATE TABLE IF NOT EXISTS oauth_states (
    state       TEXT PRIMARY KEY,
    provider_id TEXT NOT NULL,
    verifier    TEXT NOT NULL DEFAULT '',
    link_user    TEXT NOT NULL DEFAULT '',
    redirect_uri TEXT NOT NULL DEFAULT '',
    redirect_to  TEXT NOT NULL DEFAULT '',
    expires_at  TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- setting_items: named, typed configuration entries ("items") grouped by kind.
-- Usage sites ("slots") select one item via setting_bindings. Secret config
-- values are sealed (AES-GCM "enc:v1:") in their own column; config holds only
-- non-secret fields.
CREATE TABLE IF NOT EXISTS setting_items (
    kind        TEXT NOT NULL,
    id          TEXT NOT NULL,
    name        TEXT NOT NULL DEFAULT '',
    description TEXT NOT NULL DEFAULT '',
    enabled     BOOLEAN NOT NULL DEFAULT TRUE,
    position    INTEGER NOT NULL DEFAULT 0,
    config      JSONB NOT NULL DEFAULT '{}',
    secrets     JSONB NOT NULL DEFAULT '{}',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (kind, id)
);
CREATE INDEX IF NOT EXISTS setting_items_kind_pos_idx ON setting_items (kind, position, id);

-- setting_bindings: which item a slot resolves to, per scope. scope is 'global'
-- (admin default) or 'user:<username>' (personal override); item_id '' means
-- inherit. Reference integrity is enforced in Go: deleting an item also
-- deletes the bindings that pointed at it.
CREATE TABLE IF NOT EXISTS setting_bindings (
    scope      TEXT NOT NULL,
    slot       TEXT NOT NULL,
    kind       TEXT NOT NULL,
    item_id    TEXT NOT NULL DEFAULT '',
    params     JSONB NOT NULL DEFAULT '{}',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, slot),
    CONSTRAINT setting_bindings_scope_ck CHECK (scope = 'global' OR scope LIKE 'user:%')
);
CREATE INDEX IF NOT EXISTS setting_bindings_item_idx ON setting_bindings (kind, item_id);

-- Per-user egress-proxy selections moved into setting_bindings. The copy runs
-- once, while the columns still exist; a value that no longer matches an item
-- id simply resolves to "no selection".
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_name = 'users' AND column_name = 'agent_proxy') THEN
        INSERT INTO setting_bindings (scope, slot, kind, item_id)
        SELECT 'user:' || username, 'proxy.agent', 'proxy', agent_proxy
        FROM users WHERE coalesce(agent_proxy, '') <> ''
        ON CONFLICT (scope, slot) DO NOTHING;
        INSERT INTO setting_bindings (scope, slot, kind, item_id)
        SELECT 'user:' || username, 'proxy.browser', 'proxy', browser_proxy
        FROM users WHERE coalesce(browser_proxy, '') <> ''
        ON CONFLICT (scope, slot) DO NOTHING;
        ALTER TABLE users DROP COLUMN agent_proxy, DROP COLUMN browser_proxy;
    END IF;
END $$;

-- preview_domains: first-come subdomain claims under ROUNDPEN_PREVIEW_DOMAIN.
-- name.{domain} serves one sandbox port until the claim is released or moved
-- to another port; no FK to sandboxes on purpose, so a workspace that comes
-- back under a new id can inherit its old address.
CREATE TABLE IF NOT EXISTS preview_domains (
    name       TEXT PRIMARY KEY,
    sandbox_id TEXT NOT NULL,
    port       INTEGER NOT NULL,
    owner      TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS preview_domains_owner_idx ON preview_domains (owner);

-- Standing routines. Run sessions are agent_sessions with kind=routine so they
-- do not become the assistant's primary chat (that list is newest-first).
ALTER TABLE agent_sessions
    ADD COLUMN IF NOT EXISTS kind TEXT NOT NULL DEFAULT 'chat';

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'agent_sessions_kind_ck'
    ) THEN
        ALTER TABLE agent_sessions
            ADD CONSTRAINT agent_sessions_kind_ck CHECK (kind IN ('chat', 'routine', 'worker'));
    END IF;
END $$;

CREATE SEQUENCE IF NOT EXISTS routine_key_seq;
CREATE SEQUENCE IF NOT EXISTS routine_run_key_seq;

CREATE TABLE IF NOT EXISTS routines (
    id                      TEXT PRIMARY KEY,
    key                     TEXT NOT NULL UNIQUE,
    user_id                 TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    assignee_assistant_id   TEXT REFERENCES assistants (id) ON DELETE SET NULL,
    created_by_assistant_id TEXT REFERENCES assistants (id) ON DELETE SET NULL,
    created_by_session_id   TEXT NOT NULL DEFAULT '',
    issue_id                TEXT REFERENCES issues (id) ON DELETE SET NULL,
    title                   TEXT NOT NULL,
    brief                   TEXT NOT NULL DEFAULT '',
    autonomy                TEXT NOT NULL CHECK (autonomy IN ('read', 'browse')),
    hosts                   JSONB NOT NULL DEFAULT '[]',
    cron                    TEXT NOT NULL,
    timezone                TEXT NOT NULL,
    deliver_im              BOOLEAN NOT NULL DEFAULT FALSE,
    max_duration_sec        INTEGER NOT NULL DEFAULT 900
        CHECK (max_duration_sec BETWEEN 60 AND 7200),
    max_tokens              INTEGER NOT NULL DEFAULT 0
        CHECK (max_tokens >= 0),
    state                   JSONB NOT NULL DEFAULT '{}',
    status                  TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'paused', 'archived')),
    next_run_at             TIMESTAMPTZ,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS routines_due_idx
    ON routines (next_run_at) WHERE status = 'active';
CREATE INDEX IF NOT EXISTS routines_user_idx
    ON routines (user_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS routines_assignee_idx
    ON routines (assignee_assistant_id, status);

CREATE TABLE IF NOT EXISTS routine_runs (
    id               TEXT PRIMARY KEY,
    key              TEXT NOT NULL UNIQUE,
    routine_id       TEXT NOT NULL REFERENCES routines (id) ON DELETE CASCADE,
    user_id          TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    assistant_id     TEXT REFERENCES assistants (id) ON DELETE SET NULL,
    session_id       TEXT NOT NULL DEFAULT '',
    status           TEXT NOT NULL
        CHECK (status IN (
            'queued', 'running', 'waiting_user',
            'succeeded', 'failed', 'skipped_overlap', 'skipped_stale', 'cancelled'
        )),
    scheduled_at     TIMESTAMPTZ NOT NULL,
    started_at       TIMESTAMPTZ,
    finished_at      TIMESTAMPTZ,
    wait_started_at  TIMESTAMPTZ,
    summary          TEXT NOT NULL DEFAULT '',
    artifacts        JSONB NOT NULL DEFAULT '[]',
    error            TEXT NOT NULL DEFAULT '',
    deliver_error    TEXT NOT NULL DEFAULT '',
    assist_ticket_id TEXT NOT NULL DEFAULT '',
    budget_left_sec  INTEGER,
    segment_index    INTEGER NOT NULL DEFAULT 1
        CHECK (segment_index >= 1 AND segment_index <= 48),
    continue_from    TEXT NOT NULL DEFAULT '',
    tokens_used      INTEGER NOT NULL DEFAULT 0
        CHECK (tokens_used >= 0),
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- Long-task columns: CREATE TABLE IF NOT EXISTS will not widen an existing table.
ALTER TABLE routines
    ADD COLUMN IF NOT EXISTS max_tokens INTEGER NOT NULL DEFAULT 0;
ALTER TABLE routine_runs
    ADD COLUMN IF NOT EXISTS segment_index INTEGER NOT NULL DEFAULT 1;
ALTER TABLE routine_runs
    ADD COLUMN IF NOT EXISTS continue_from TEXT NOT NULL DEFAULT '';
ALTER TABLE routine_runs
    ADD COLUMN IF NOT EXISTS tokens_used INTEGER NOT NULL DEFAULT 0;
DO $$
BEGIN
    ALTER TABLE routines DROP CONSTRAINT IF EXISTS routines_max_duration_sec_check;
    ALTER TABLE routines DROP CONSTRAINT IF EXISTS routines_max_duration_sec_ck;
EXCEPTION
    WHEN undefined_object THEN NULL;
END $$;
DO $$
BEGIN
    ALTER TABLE routines
        ADD CONSTRAINT routines_max_duration_sec_ck
        CHECK (max_duration_sec BETWEEN 60 AND 7200);
EXCEPTION
    WHEN duplicate_object THEN NULL;
END $$;
DO $$
BEGIN
    ALTER TABLE routines DROP CONSTRAINT IF EXISTS routines_max_tokens_ck;
    ALTER TABLE routines
        ADD CONSTRAINT routines_max_tokens_ck
        CHECK (max_tokens >= 0);
EXCEPTION
    WHEN duplicate_object THEN NULL;
END $$;
DO $$
BEGIN
    ALTER TABLE routine_runs DROP CONSTRAINT IF EXISTS routine_runs_segment_index_ck;
    ALTER TABLE routine_runs
        ADD CONSTRAINT routine_runs_segment_index_ck
        CHECK (segment_index >= 1 AND segment_index <= 48);
EXCEPTION
    WHEN duplicate_object THEN NULL;
END $$;
DO $$
BEGIN
    ALTER TABLE routine_runs DROP CONSTRAINT IF EXISTS routine_runs_tokens_used_ck;
    ALTER TABLE routine_runs
        ADD CONSTRAINT routine_runs_tokens_used_ck
        CHECK (tokens_used >= 0);
EXCEPTION
    WHEN duplicate_object THEN NULL;
END $$;
CREATE INDEX IF NOT EXISTS routine_runs_routine_idx
    ON routine_runs (routine_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS routine_runs_one_open_idx
    ON routine_runs (routine_id)
    WHERE status IN ('queued', 'running', 'waiting_user');


-- Account owner explicitly opts each class of unattended jobs in.
CREATE TABLE IF NOT EXISTS user_opencode_preferences (
    user_id TEXT PRIMARY KEY REFERENCES users (username) ON DELETE CASCADE,
    routine TEXT NOT NULL DEFAULT '',
    worker TEXT NOT NULL DEFAULT ''
);

-- Keep the web chat default independent of background choices and of the
-- administrator's shared model gateway. Empty means the configured assistant.
ALTER TABLE user_opencode_preferences ADD COLUMN IF NOT EXISTS chat TEXT NOT NULL DEFAULT '';

-- Personal OpenCode Go keys are sealed with the installation secret.
CREATE TABLE IF NOT EXISTS user_opencode_go (
    user_id TEXT PRIMARY KEY REFERENCES users (username) ON DELETE CASCADE,
    api_key TEXT NOT NULL CHECK (api_key LIKE 'enc:v1:%')
);

-- Only the user's own interactive Codex Runs may access this login.
CREATE TABLE IF NOT EXISTS user_codex (
    user_id TEXT PRIMARY KEY REFERENCES users (username) ON DELETE CASCADE,
    auth TEXT NOT NULL CHECK (auth LIKE 'enc:v1:%')
);

-- Per-user Google OAuth clients and connector grants (Gmail + Calendar read-only).
CREATE TABLE IF NOT EXISTS user_google_oauth_clients (
    user_id       TEXT PRIMARY KEY REFERENCES users (username) ON DELETE CASCADE,
    client_id     TEXT NOT NULL DEFAULT '',
    client_secret TEXT NOT NULL DEFAULT '',
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS user_connector_grants (
    id               TEXT PRIMARY KEY,
    user_id          TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    kind             TEXT NOT NULL DEFAULT 'google',
    subject          TEXT NOT NULL DEFAULT '',
    email            TEXT NOT NULL DEFAULT '',
    access_token     TEXT NOT NULL DEFAULT '',
    refresh_token    TEXT NOT NULL DEFAULT '',
    token_expires_at TIMESTAMPTZ,
    scopes           TEXT NOT NULL DEFAULT '',
    source           TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, kind)
);
ALTER TABLE user_connector_grants ADD COLUMN IF NOT EXISTS source TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS user_connector_grants_user_idx ON user_connector_grants (user_id);

CREATE TABLE IF NOT EXISTS connector_oauth_states (
    state        TEXT PRIMARY KEY,
    user_id      TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    verifier     TEXT NOT NULL DEFAULT '',
    redirect_uri TEXT NOT NULL DEFAULT '',
    redirect_to  TEXT NOT NULL DEFAULT '',
    expires_at   TIMESTAMPTZ NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Per-user MCP server connections. Secret material (API key, OAuth tokens,
-- DCR client secret) is secretbox-sealed at rest; plaintext when the box is
-- not configured (tests).
CREATE TABLE IF NOT EXISTS user_mcp_connections (
    id               TEXT PRIMARY KEY,
    user_id          TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    server_id        TEXT NOT NULL,
    auth_kind        TEXT NOT NULL DEFAULT 'oauth',      -- oauth | api_key
    status           TEXT NOT NULL DEFAULT 'connected',  -- connected | needs_reauth | error
    account_label    TEXT NOT NULL DEFAULT '',
    api_key          TEXT NOT NULL DEFAULT '',
    access_token     TEXT NOT NULL DEFAULT '',
    refresh_token    TEXT NOT NULL DEFAULT '',
    token_expires_at TIMESTAMPTZ,
    scopes           TEXT NOT NULL DEFAULT '',
    token_endpoint   TEXT NOT NULL DEFAULT '',
    client_id        TEXT NOT NULL DEFAULT '',
    client_secret    TEXT NOT NULL DEFAULT '',
    resource         TEXT NOT NULL DEFAULT '',
    tools            JSONB NOT NULL DEFAULT '[]'::jsonb,
    tools_synced_at  TIMESTAMPTZ,
    last_error       TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, server_id)
);
CREATE INDEX IF NOT EXISTS user_mcp_connections_user_idx ON user_mcp_connections (user_id);

-- In-flight MCP OAuth flows. The row carries the full flow context
-- (discovery result, DCR client, PKCE verifier) so the callback does not
-- re-run discovery.
CREATE TABLE IF NOT EXISTS mcp_oauth_states (
    state                  TEXT PRIMARY KEY,
    user_id                TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    server_id              TEXT NOT NULL,
    verifier               TEXT NOT NULL DEFAULT '',
    redirect_uri           TEXT NOT NULL DEFAULT '',
    redirect_to            TEXT NOT NULL DEFAULT '',
    resource               TEXT NOT NULL DEFAULT '',
    authorization_endpoint TEXT NOT NULL,
    token_endpoint         TEXT NOT NULL,
    client_id              TEXT NOT NULL,
    client_secret          TEXT NOT NULL DEFAULT '',
    scopes                 TEXT NOT NULL DEFAULT '',
    expires_at             TIMESTAMPTZ NOT NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Web Push subscriptions (PWA system notifications)
CREATE TABLE IF NOT EXISTS push_subscriptions (
    endpoint    TEXT PRIMARY KEY,
    user_id     TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    p256dh      TEXT NOT NULL,
    auth        TEXT NOT NULL,
    user_agent  TEXT NOT NULL DEFAULT '',
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS push_subscriptions_user_idx
    ON push_subscriptions (user_id);

-- Per-user directory in the fnOS user's own files (not @appshare).
CREATE TABLE IF NOT EXISTS user_workspace_roots (
    user_id    TEXT PRIMARY KEY REFERENCES users (username) ON DELETE CASCADE,
    path       TEXT NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Agent Projects (coordinator + local repo path under projects/<slug>/).
CREATE SEQUENCE IF NOT EXISTS project_key_seq;

CREATE TABLE IF NOT EXISTS projects (
    id                        TEXT PRIMARY KEY,
    key                       TEXT NOT NULL UNIQUE,
    user_id                   TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    name                      TEXT NOT NULL,
    icon                      TEXT NOT NULL DEFAULT '',
    slug                      TEXT NOT NULL,
    repo_path                 TEXT NOT NULL,
    repo_url                  TEXT NOT NULL DEFAULT '',
    coordinator_assistant_id  TEXT REFERENCES assistants (id) ON DELETE SET NULL,
    coordinator_session_id    TEXT NOT NULL DEFAULT '',
    status                    TEXT NOT NULL DEFAULT 'active'
        CHECK (status IN ('active', 'archived')),
    created_at                TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, slug)
);
CREATE INDEX IF NOT EXISTS projects_user_idx
    ON projects (user_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS projects_coordinator_idx
    ON projects (coordinator_assistant_id)
    WHERE coordinator_assistant_id IS NOT NULL;


-- Project workers + issues.project_id (P1 delegate).
DO $$
BEGIN
    ALTER TABLE agent_sessions DROP CONSTRAINT IF EXISTS agent_sessions_kind_ck;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'agent_sessions_kind_ck'
    ) THEN
        ALTER TABLE agent_sessions
            ADD CONSTRAINT agent_sessions_kind_ck
            CHECK (kind IN ('chat', 'routine', 'worker'));
    END IF;
END $$;

ALTER TABLE issues
    ADD COLUMN IF NOT EXISTS project_id TEXT REFERENCES projects (id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS issues_project_idx
    ON issues (project_id, updated_at DESC)
    WHERE project_id IS NOT NULL;

CREATE SEQUENCE IF NOT EXISTS project_worker_key_seq;

CREATE TABLE IF NOT EXISTS project_workers (
    id           TEXT PRIMARY KEY,
    key          TEXT NOT NULL UNIQUE,
    project_id   TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    user_id      TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    session_id   TEXT NOT NULL DEFAULT '',
    issue_id     TEXT REFERENCES issues (id) ON DELETE SET NULL,
    title        TEXT NOT NULL,
    brief        TEXT NOT NULL DEFAULT '',
    role         TEXT NOT NULL DEFAULT 'implementer'
        CHECK (role IN ('implementer', 'reviewer', 'tester')),
    status       TEXT NOT NULL DEFAULT 'queued'
        CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'cancelled')),
    error        TEXT NOT NULL DEFAULT '',
    review_json  TEXT NOT NULL DEFAULT '',
    user_decision TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at   TIMESTAMPTZ,
    finished_at  TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS project_workers_project_idx
    ON project_workers (project_id, created_at DESC);
CREATE INDEX IF NOT EXISTS project_workers_user_queue_idx
    ON project_workers (user_id, status, created_at);
CREATE UNIQUE INDEX IF NOT EXISTS project_workers_one_running_per_user_idx
    ON project_workers (user_id)
    WHERE status = 'running';


-- Code-dev worker roles
ALTER TABLE project_workers
    ADD COLUMN IF NOT EXISTS role TEXT NOT NULL DEFAULT 'implementer';
DO $$
BEGIN
    ALTER TABLE project_workers DROP CONSTRAINT IF EXISTS project_workers_role_ck;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'project_workers_role_ck'
    ) THEN
        ALTER TABLE project_workers
            ADD CONSTRAINT project_workers_role_ck
            CHECK (role IN ('implementer', 'reviewer', 'tester'));
    END IF;
END $$;

ALTER TABLE project_workers
    ADD COLUMN IF NOT EXISTS review_json TEXT NOT NULL DEFAULT '';
ALTER TABLE project_workers
    ADD COLUMN IF NOT EXISTS user_decision TEXT NOT NULL DEFAULT '';
DO $$
BEGIN
    ALTER TABLE project_workers DROP CONSTRAINT IF EXISTS project_workers_user_decision_ck;
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'project_workers_user_decision_ck'
    ) THEN
        ALTER TABLE project_workers
            ADD CONSTRAINT project_workers_user_decision_ck
            CHECK (user_decision IN ('', 'passed', 'changes_requested'));
    END IF;
END $$;

-- Project subscriptions: GitHub PR / CI webhooks → coordinator notify (P2).
CREATE SEQUENCE IF NOT EXISTS project_subscription_key_seq;

CREATE TABLE IF NOT EXISTS project_subscriptions (
    id            TEXT PRIMARY KEY,
    key           TEXT NOT NULL UNIQUE,
    project_id    TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    user_id       TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    kind          TEXT NOT NULL
        CHECK (kind IN ('github_pr', 'github_ci')),
    repo          TEXT NOT NULL DEFAULT '',
    secret        TEXT NOT NULL DEFAULT '',
    enabled       BOOLEAN NOT NULL DEFAULT TRUE,
    last_event_at TIMESTAMPTZ,
    last_status   TEXT NOT NULL DEFAULT '',
    last_summary  TEXT NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS project_subscriptions_project_idx
    ON project_subscriptions (project_id, kind);
CREATE UNIQUE INDEX IF NOT EXISTS project_subscriptions_project_kind_idx
    ON project_subscriptions (project_id, kind);
ALTER TABLE project_subscriptions
    ADD COLUMN IF NOT EXISTS last_status TEXT NOT NULL DEFAULT '';
ALTER TABLE project_subscriptions
    ADD COLUMN IF NOT EXISTS last_summary TEXT NOT NULL DEFAULT '';

-- Browser capability on by default for every assistant. One-shot data flip so
-- later schema replays do not undo an intentional detail-page toggle off.
ALTER TABLE assistants
    ALTER COLUMN capabilities SET DEFAULT '{"shell":true,"browser":true,"mobile":false,"desktop":false}';
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM schema_migrations WHERE id = 'assistant_browser_default_v1'
    ) THEN
        UPDATE assistants
        SET capabilities = jsonb_set(COALESCE(capabilities, '{}'::jsonb), '{browser}', 'true'::jsonb, true)
        WHERE COALESCE(capabilities->>'browser', 'false') <> 'true';
        INSERT INTO schema_migrations (id, hash, applied_at)
        VALUES ('assistant_browser_default_v1', 'applied', now());
    END IF;
END $$;

-- Proactive recall: per-user cooldown and last digest fingerprint.
CREATE TABLE IF NOT EXISTS proactive_state (
    user_id          TEXT PRIMARY KEY REFERENCES users (username) ON DELETE CASCADE,
    last_notified_at TIMESTAMPTZ,
    last_digest_hash TEXT NOT NULL DEFAULT '',
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Issue Kanban board scan cooldown (sysadmin periodic board review).
CREATE TABLE IF NOT EXISTS issue_board_scan_state (
    user_id          TEXT PRIMARY KEY REFERENCES users (username) ON DELETE CASCADE,
    last_notified_at TIMESTAMPTZ,
    last_digest_hash TEXT NOT NULL DEFAULT '',
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- NAS scene pack: per-user enable flag + mapping from template key → assistant.
CREATE TABLE IF NOT EXISTS nas_scene_prefs (
    user_id    TEXT PRIMARY KEY REFERENCES users (username) ON DELETE CASCADE,
    enabled    BOOLEAN NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS nas_scene_assistants (
    user_id       TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    template_key  TEXT NOT NULL,
    assistant_id  TEXT NOT NULL REFERENCES assistants (id) ON DELETE CASCADE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, template_key)
);

CREATE INDEX IF NOT EXISTS nas_scene_assistants_assistant_idx
    ON nas_scene_assistants (assistant_id);

-- Product-keyed seed routines (e.g. morning OnThisDay). No FK to routines so a
-- user-deleted routine is not recreated on the next Ensure.
CREATE TABLE IF NOT EXISTS nas_scene_routines (
    user_id    TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    seed_key   TEXT NOT NULL,
    routine_id TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, seed_key)
);

CREATE INDEX IF NOT EXISTS nas_scene_routines_routine_idx
    ON nas_scene_routines (routine_id);

-- User-configured download clients (qBittorrent, …) for NAS media assistants.
CREATE TABLE IF NOT EXISTS download_backends (
    id                 TEXT PRIMARY KEY,
    user_id            TEXT NOT NULL REFERENCES users (username) ON DELETE CASCADE,
    name               TEXT NOT NULL,
    type               TEXT NOT NULL DEFAULT 'qbittorrent'
        CHECK (type IN ('qbittorrent', 'aria2', 'webhook')),
    base_url           TEXT NOT NULL,
    username           TEXT NOT NULL DEFAULT '',
    password           TEXT NOT NULL DEFAULT '',
    default_save_path  TEXT NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS download_backends_user_idx
    ON download_backends (user_id, updated_at DESC);
-- The first user message and its Run share an ID, including pre-upgrade turns.
CREATE TABLE IF NOT EXISTS agent_runs (
    id TEXT PRIMARY KEY,
    session_id TEXT NOT NULL REFERENCES agent_sessions(id) ON DELETE CASCADE,
    ordinal INTEGER NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('running','approval','finished','review','failed','cancelled','interrupted')),
    retry_of TEXT REFERENCES agent_runs(id) ON DELETE SET NULL,
    repository TEXT NOT NULL DEFAULT '',
    git JSONB NOT NULL DEFAULT '{}',
    patch BYTEA,
    started_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at TIMESTAMPTZ,
    UNIQUE (session_id, ordinal)
);
CREATE INDEX IF NOT EXISTS agent_runs_recent_idx ON agent_runs (started_at DESC, id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS agent_runs_active_idx ON agent_runs(session_id)
    WHERE status IN ('running','approval');
ALTER TABLE agent_messages ADD COLUMN IF NOT EXISTS run_id TEXT REFERENCES agent_runs(id) ON DELETE CASCADE;
CREATE INDEX IF NOT EXISTS agent_messages_run_idx ON agent_messages(run_id, created_at, id);

DO $backfill$
BEGIN
    IF EXISTS (SELECT 1 FROM agent_messages WHERE role='user' AND run_id IS NULL) THEN
        CREATE TEMP TABLE legacy_run_rows ON COMMIT DROP AS
        SELECT id, session_id, role, meta, created_at,
            count(*) FILTER (WHERE role='user') OVER
              (PARTITION BY session_id ORDER BY created_at, id) AS ordinal
        FROM agent_messages;
        INSERT INTO agent_runs(id, session_id, ordinal, status, started_at, finished_at)
        SELECT max(id) FILTER (WHERE role='user'), session_id, ordinal,
            CASE WHEN bool_or(meta->>'stopReason'='cancelled') THEN 'cancelled'
                 WHEN bool_or(meta->>'type'='error') THEN 'failed'
                 WHEN NOT bool_or(role='assistant') THEN 'interrupted'
                 WHEN bool_or(role='tool' AND (meta->>'status'='failed'
                       OR (meta->>'title'='Bash' AND meta->'output'->>'exitCode'<>'0'))) THEN 'review'
                 ELSE 'finished' END,
            min(created_at), max(created_at)
        FROM legacy_run_rows WHERE ordinal > 0 GROUP BY session_id, ordinal
        ON CONFLICT DO NOTHING;
        UPDATE agent_messages m SET run_id=r.id
        FROM legacy_run_rows l JOIN agent_runs r USING (session_id, ordinal)
        WHERE m.id=l.id AND m.run_id IS NULL
          AND COALESCE(m.meta->>'type','') NOT IN ('routine_result','routine_misrouted');
    END IF;
END;
$backfill$;

-- Keep physical working copies distinct, even for identical Git origins.
ALTER TABLE projects ADD COLUMN IF NOT EXISTS automatic boolean NOT NULL DEFAULT false;
ALTER TABLE projects ADD COLUMN IF NOT EXISTS pinned boolean NOT NULL DEFAULT false;
ALTER TABLE projects ADD COLUMN IF NOT EXISTS parent_id text REFERENCES projects(id) ON DELETE SET NULL;
ALTER TABLE projects ADD COLUMN IF NOT EXISTS recap_hash text NOT NULL DEFAULT '';
ALTER TABLE projects ADD COLUMN IF NOT EXISTS recap text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS project_copy_idx ON projects(user_id, repo_path);
CREATE INDEX IF NOT EXISTS projects_parent_idx ON projects(parent_id);
ALTER TABLE agent_sessions ADD COLUMN IF NOT EXISTS project_id text REFERENCES projects(id) ON DELETE SET NULL;
CREATE UNIQUE INDEX IF NOT EXISTS project_session_idx ON agent_sessions(user_id, project_id, assistant_id)
    WHERE status='active' AND project_id IS NOT NULL;
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS project_id text REFERENCES projects(id) ON DELETE SET NULL;
ALTER TABLE agent_runs ADD COLUMN IF NOT EXISTS project_detached boolean NOT NULL DEFAULT false;
CREATE INDEX IF NOT EXISTS project_runs_idx ON agent_runs(project_id, started_at DESC, id DESC);

-- Called only after a Git baseline was captured. Creating a view never creates
-- a coordinator, clones, or writes to the workspace. Archived paths stay muted.
CREATE OR REPLACE FUNCTION roundpen_repo_project(owner_id text, repo text, activity timestamptz)
RETURNS text LANGUAGE plpgsql AS $project$
DECLARE pid text;
BEGIN
    IF repo IS NULL OR repo='' THEN RETURN NULL; END IF;
    IF NOT EXISTS (SELECT FROM projects WHERE user_id=owner_id AND repo_path=repo) THEN
        INSERT INTO projects(id,key,user_id,name,slug,repo_path,automatic,created_at,updated_at)
        VALUES (gen_random_uuid()::text, 'PRJ-' || nextval('project_key_seq'), owner_id,
            CASE WHEN repo='.' THEN 'workspace' ELSE left(regexp_replace(repo, '^.*/', ''),120) END,
            'repo-' || gen_random_uuid()::text,repo,true,activity,activity)
        ON CONFLICT (user_id,repo_path) DO NOTHING;
    END IF;
    SELECT p.id INTO pid FROM projects p LEFT JOIN projects parent ON parent.id=p.parent_id
      WHERE p.user_id=owner_id AND p.repo_path=repo AND p.status='active'
        AND (p.parent_id IS NULL OR parent.status='active');
    RETURN pid;
END
$project$;

-- Coordinator and worker prompts need no Git tracking to belong to a project.
UPDATE agent_runs r SET project_id=p.id
FROM agent_sessions s JOIN projects p ON p.user_id=s.user_id AND p.coordinator_assistant_id=s.assistant_id
WHERE s.id=r.session_id AND r.project_id IS NULL AND NOT r.project_detached;
WITH copies AS MATERIALIZED (
    SELECT s.user_id,r.repository,max(r.started_at) AS activity
    FROM agent_runs r JOIN agent_sessions s ON s.id=r.session_id
    WHERE r.project_id IS NULL AND NOT r.project_detached AND r.repository<>'' AND r.git->>'base' <> ''
    GROUP BY s.user_id,r.repository
), resolved AS MATERIALIZED (
    SELECT user_id,repository,roundpen_repo_project(user_id,repository,activity) AS pid FROM copies
)
UPDATE agent_runs r SET project_id=c.pid FROM agent_sessions s JOIN resolved c ON c.user_id=s.user_id
WHERE s.id=r.session_id AND c.repository=r.repository AND r.project_id IS NULL AND NOT r.project_detached
    AND r.git->>'base' <> '' AND c.pid IS NOT NULL;

-- Personal installations are independent from device-wide purchase receipts.
ALTER TABLE assistants ADD COLUMN IF NOT EXISTS skill_pack text;
CREATE UNIQUE INDEX IF NOT EXISTS assistants_active_skill_pack
  ON assistants(user_id, skill_pack) WHERE skill_pack IS NOT NULL AND status='active';
CREATE TABLE IF NOT EXISTS skill_pack_receipts (
  device text NOT NULL,
  sku text NOT NULL,
  receipt bytea NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (device,sku)
);

-- A device can share its license, never its users' watchlists or alert history.
CREATE TABLE IF NOT EXISTS stock_watches (
    user_id text NOT NULL REFERENCES users(username) ON DELETE CASCADE,
    code text NOT NULL,
    version uuid NOT NULL DEFAULT gen_random_uuid(),
    paused boolean NOT NULL DEFAULT false,
    config jsonb NOT NULL,
    snapshot jsonb NOT NULL,
    PRIMARY KEY (user_id, code)
);

-- Only NAS-side adapters may decrypt personal credentials.
CREATE TABLE IF NOT EXISTS skill_credentials (
    user_id text NOT NULL REFERENCES users(username) ON DELETE CASCADE,
    sku text NOT NULL,
    provider text NOT NULL,
    sealed text NOT NULL CHECK (sealed LIKE 'enc:v1:%'),
    revision uuid NOT NULL DEFAULT gen_random_uuid(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY(user_id,sku,provider)
);

-- Each row belongs to one NAS member and one registered skill.
CREATE TABLE IF NOT EXISTS skill_tracking (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    sku text NOT NULL,
    user_id text NOT NULL REFERENCES users(username) ON DELETE CASCADE,
    version uuid NOT NULL DEFAULT gen_random_uuid(),
    active boolean NOT NULL DEFAULT true,
    next_check timestamptz NOT NULL,
    sealed text NOT NULL CHECK (sealed LIKE 'enc:v1:%')
);
CREATE INDEX IF NOT EXISTS skill_tracking_due ON skill_tracking(sku,next_check) WHERE active;
CREATE INDEX IF NOT EXISTS skill_tracking_owner ON skill_tracking(user_id,sku);

-- One daily digest per member, independent of their other tracking rules.
CREATE UNIQUE INDEX IF NOT EXISTS skill_tracking_yats_member
    ON skill_tracking(user_id) WHERE sku='yatslist';

-- Local-only attribution. No message bodies or user-supplied fields in the queue.
CREATE TABLE IF NOT EXISTS skill_metrics_state (
    singleton BOOLEAN PRIMARY KEY CHECK (singleton),
    seed BYTEA NOT NULL,
    destination TEXT NOT NULL,
    cursor_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    since_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS skill_metrics_preferences (
    user_id TEXT PRIMARY KEY REFERENCES users(username) ON DELETE CASCADE,
    enabled BOOLEAN NOT NULL,
    since_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS skill_metrics_sessions (
    session_id TEXT PRIMARY KEY REFERENCES agent_sessions(id) ON DELETE CASCADE,
    sku TEXT NOT NULL,
    template TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS skill_metrics_orders (
    ref TEXT PRIMARY KEY,
    paid BOOLEAN NOT NULL DEFAULT false,
    user_id TEXT NOT NULL REFERENCES users(username) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS skill_metrics_outbox (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(username) ON DELETE CASCADE,
    event JSONB NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS skill_metrics_pending ON skill_metrics_outbox(created_at);
CREATE INDEX IF NOT EXISTS agent_runs_finished_idx ON agent_runs(finished_at) WHERE finished_at IS NOT NULL;

-- Start expanded collection at upgrade, never from the skill collector's older cursor.
ALTER TABLE skill_metrics_state ADD COLUMN IF NOT EXISTS product_since_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE skill_metrics_state ADD COLUMN IF NOT EXISTS product_cursor_at TIMESTAMPTZ NOT NULL DEFAULT now();
CREATE INDEX IF NOT EXISTS agent_followup_time_idx ON agent_messages(created_at)
 WHERE role='user' AND meta->>'type'='follow_up';
CREATE INDEX IF NOT EXISTS assist_ticket_resolved_time_idx ON assist_tickets(resolved_at) WHERE resolved_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS routine_run_start_time_idx ON routine_runs(started_at) WHERE started_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS worker_session_time_idx ON agent_sessions(created_at) WHERE kind='worker';

-- Match the runner's public answer boundary for pre-upgrade transcripts.
-- A later follow-up supersedes earlier replies, including an empty one.
UPDATE agent_runs r SET status = 'review'
WHERE r.status = 'finished' AND (
    SELECT a.content = '(no response)' OR btrim(a.content) = ''
        OR a.meta->>'answerStart' = char_length(a.content)::text
    FROM agent_messages a
    WHERE a.run_id = r.id AND a.role = 'assistant' AND a.meta->>'type' = 'assistant'
        AND a.created_at >= (SELECT max(u.created_at) FROM agent_messages u
            WHERE u.run_id = r.id AND u.role = 'user' AND (u.id = r.id OR u.meta->>'type' = 'follow_up'))
    ORDER BY a.created_at DESC, a.id DESC LIMIT 1
);

-- Existing schedules get a fresh attempt after the scheduler identity fix.
ALTER TABLE routines ADD COLUMN IF NOT EXISTS consecutive_failures INTEGER NOT NULL DEFAULT 0;

-- Preserve the text of verified historical deliveries, but stop treating
-- them as answers in whichever chat happened to be most recently active.
UPDATE agent_messages m
SET role='event', run_id=NULL, meta=jsonb_build_object('routineKey',r.key,'routineRunKey',e.key,
    'title',r.title,'status',e.status,'summary',e.summary,'type',
    CASE WHEN r.created_by_session_id=m.session_id THEN 'routine_result' ELSE 'routine_misrouted' END)
FROM routine_runs e JOIN routines r ON e.routine_id=r.id AND e.user_id=r.user_id
JOIN agent_sessions s ON s.user_id=r.user_id AND s.assistant_id=e.assistant_id
WHERE m.session_id=s.id AND m.role='assistant' AND m.meta IS NULL
    AND m.content LIKE 'RTN-% RUN-%（%'
    AND e.key=split_part(split_part(m.content,' ',2),'（',1)
    AND m.created_at BETWEEN e.finished_at AND e.finished_at + interval '1 minute'
    AND m.content=r.key||' '||e.key||'（'||e.status||'）：'||e.summary;
