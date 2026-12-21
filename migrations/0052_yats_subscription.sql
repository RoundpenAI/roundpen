-- One daily digest per member, independent of their other tracking rules.
CREATE UNIQUE INDEX IF NOT EXISTS skill_tracking_yats_member
    ON skill_tracking(user_id) WHERE sku='yatslist';
