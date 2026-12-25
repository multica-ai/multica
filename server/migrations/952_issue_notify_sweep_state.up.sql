-- Persists the keyset scan bookmark for issue_notify_sweep so large backlogs
-- of waiting issues never starve newer idle issues behind the per-tick scan
-- limit across scheduler ticks and replicas (MUL-11687).
CREATE TABLE IF NOT EXISTS issue_notify_sweep_state (
    singleton           BOOLEAN     PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    after_pending_since TIMESTAMPTZ,
    after_issue_id      UUID,
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
