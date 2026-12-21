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
