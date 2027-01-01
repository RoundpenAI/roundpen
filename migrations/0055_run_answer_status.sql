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
