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
        WHERE m.id=l.id AND m.run_id IS NULL;
    END IF;
END;
$backfill$;
