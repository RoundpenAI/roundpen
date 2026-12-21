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
