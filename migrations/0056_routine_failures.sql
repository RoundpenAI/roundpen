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
