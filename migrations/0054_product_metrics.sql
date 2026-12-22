-- Start expanded collection at upgrade, never from the skill collector's older cursor.
ALTER TABLE skill_metrics_state ADD COLUMN IF NOT EXISTS product_since_at TIMESTAMPTZ NOT NULL DEFAULT now();
ALTER TABLE skill_metrics_state ADD COLUMN IF NOT EXISTS product_cursor_at TIMESTAMPTZ NOT NULL DEFAULT now();
CREATE INDEX IF NOT EXISTS agent_followup_time_idx ON agent_messages(created_at)
 WHERE role='user' AND meta->>'type'='follow_up';
CREATE INDEX IF NOT EXISTS assist_ticket_resolved_time_idx ON assist_tickets(resolved_at) WHERE resolved_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS routine_run_start_time_idx ON routine_runs(started_at) WHERE started_at IS NOT NULL;
CREATE INDEX IF NOT EXISTS worker_session_time_idx ON agent_sessions(created_at) WHERE kind='worker';
