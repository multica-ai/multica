-- One explicit private subscription per automation. A new subscription ID
-- fences queued results from a previous binding or opt-in.
CREATE TABLE feishu_result_subscription (
    autopilot_id uuid PRIMARY KEY,
    id uuid NOT NULL DEFAULT gen_random_uuid(),
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    installation_id uuid NOT NULL,
    binding_id uuid NOT NULL,
    binding_generation text NOT NULL,
    app_id text NOT NULL,
    enabled_at timestamptz NOT NULL DEFAULT now()
);

-- Keep only a reference and digest. Never copy task output or credentials.
CREATE TABLE feishu_result_delivery (
    run_id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    subscription_id uuid NOT NULL,
    output_hash bytea NOT NULL,
    state text NOT NULL DEFAULT 'pending'
        CHECK (state IN ('pending','sending','sent','cancelled','failed','uncertain')),
    attempts integer NOT NULL DEFAULT 0,
    first_attempt_at timestamptz,
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    message_id text,
    last_error text,
    updated_at timestamptz NOT NULL DEFAULT now()
);
