-- name: GetUser :one
SELECT * FROM "user"
WHERE id = $1;

-- name: GetUserByEmail :one
SELECT * FROM "user"
WHERE email = $1;

-- name: GetUsersByIDs :many
-- Batch lookup from the GLOBAL user table (not gated on membership, so departed
-- members still render). Used to enrich attribution initiator / originator refs on
-- task responses without an N+1 (MUL-4302 §9). Returns display and Git identity fields.
SELECT id, name, email, avatar_url, github_user_id, github_login, git_name, git_email FROM "user"
WHERE id = ANY(@ids::uuid[]);

-- name: CreateUser :one
INSERT INTO "user" (name, email, avatar_url)
VALUES ($1, $2, $3)
RETURNING *;

-- name: UpdateUser :one
-- Patches the user-controlled profile fields. Each parameter follows
-- COALESCE-on-NULL semantics so the handler can omit any field it
-- doesn't intend to write.
--
-- `timezone` (Viewing-tz preference) participates in
-- the same shape but uses sqlc.narg + a sentinel-string convention:
-- the handler passes the empty string "" to mean "clear back to NULL"
-- (browser-detected fallback), an IANA name like "Asia/Shanghai" to
-- pin a value, and `sqlc.narg('timezone') IS NULL` (no value at all)
-- to leave the existing column untouched. Folding it into UpdateUser
-- rather than carrying a dedicated UpdateUserTimezone keeps the
-- profile-patch shape uniform between Preferences fields.
UPDATE "user" SET
    name = COALESCE($2, name),
    avatar_url = COALESCE($3, avatar_url),
    language = COALESCE($4, language),
    profile_description = COALESCE(sqlc.narg('profile_description'), profile_description),
    timezone = CASE
        WHEN sqlc.narg('timezone')::text IS NULL THEN timezone
        WHEN sqlc.narg('timezone')::text = ''    THEN NULL
        ELSE sqlc.narg('timezone')::text
    END,
    git_name = CASE
        WHEN sqlc.narg('git_name')::text IS NULL THEN git_name
        WHEN sqlc.narg('git_name')::text = ''    THEN NULL
        ELSE sqlc.narg('git_name')::text
    END,
    git_email = CASE
        WHEN sqlc.narg('git_email')::text IS NULL THEN git_email
        WHEN sqlc.narg('git_email')::text = ''    THEN NULL
        ELSE sqlc.narg('git_email')::text
    END,
    chinese_holiday_calendar = COALESCE(sqlc.narg('chinese_holiday_calendar')::boolean, chinese_holiday_calendar),
    updated_at = now()
WHERE id = $1
  -- A tombstone takes no personal data, even from a request that was
  -- already in flight when the account was deleted.
  AND deleted_at IS NULL
RETURNING *;

-- name: UpdateUserGitHubIdentity :one
UPDATE "user" SET
    github_user_id = $2,
    github_login = $3,
    updated_at = now()
WHERE id = $1
  AND deleted_at IS NULL
RETURNING *;

-- name: ClearUserGitHubIdentity :one
UPDATE "user" SET
    github_user_id = NULL,
    github_login = NULL,
    updated_at = now()
WHERE id = $1
  AND deleted_at IS NULL
RETURNING *;

-- name: MarkUserOnboarded :one
-- learned_new_layout: onboarding just introduced the new layout, so the tour
-- made for people who knew the old one is not due any more.
UPDATE "user" SET
    layout_tour_seen_at = CASE
        WHEN sqlc.arg('learned_new_layout')::boolean THEN COALESCE(layout_tour_seen_at, now())
        ELSE layout_tour_seen_at
    END,
    onboarded_at = COALESCE(onboarded_at, now()),
    updated_at = now()
WHERE id = sqlc.arg('id')
RETURNING *;

-- name: MarkLayoutTourSeen :one
UPDATE "user" SET
    layout_tour_seen_at = COALESCE(layout_tour_seen_at, now()),
    updated_at = now()
WHERE id = $1
RETURNING *;

-- name: PatchUserOnboarding :one
-- Partial update of the user's onboarding decision fields. Currently only the
-- questionnaire JSONB is patchable — the v2 attempt at persisting Step 3
-- runtime choice on the user row was reverted; that state now lives in a
-- frontend Zustand transient store.
UPDATE "user" SET
    onboarding_questionnaire = COALESCE(sqlc.narg('questionnaire'), onboarding_questionnaire),
    updated_at = now()
WHERE id = sqlc.arg('id')
  -- A tombstone takes no personal data, even from a request that was
  -- already in flight when the account was deleted.
  AND deleted_at IS NULL
RETURNING *;

-- name: AdvanceWhatsNewSeenVersion :one
-- Only moves forward: an older client reporting an older release must not
-- resurface highlights a newer client already dismissed. Both sides are
-- validated MAJOR.MINOR.PATCH strings, so the int[] casts cannot fail and
-- compare numerically (0.7.10 > 0.7.9). No row comes back when the stored
-- version is already at or past the requested one.
UPDATE "user" SET
    whats_new_seen_version = sqlc.arg('version')::text,
    updated_at = now()
WHERE id = sqlc.arg('id')
  AND (
    whats_new_seen_version IS NULL
    OR string_to_array(whats_new_seen_version, '.')::int[] < string_to_array(sqlc.arg('version')::text, '.')::int[]
  )
RETURNING *;

-- name: ClaimStarPromptShowing :one
-- Grants one showing of the star prompt, atomically, so two tabs or devices
-- reacting to the same moment cannot both show it. No row comes back when the
-- user already starred, used up the showings, or is inside the cooldown.
UPDATE "user" SET
    star_prompt_shown_count = star_prompt_shown_count + 1,
    star_prompt_last_shown_at = now()
WHERE id = sqlc.arg('id')
  AND star_prompt_starred_at IS NULL
  AND star_prompt_shown_count < sqlc.arg('max_showings')::int
  AND (star_prompt_last_shown_at IS NULL OR star_prompt_last_shown_at <= sqlc.arg('shown_before')::timestamptz)
RETURNING *;

-- name: MarkStarPromptStarred :one
-- Keeps the first confirmed star time; repeating the call is a no-op.
UPDATE "user" SET
    star_prompt_starred_at = COALESCE(star_prompt_starred_at, now())
WHERE id = $1
RETURNING *;

-- name: DismissStarPrompt :one
-- Retires the prompt permanently without recording a confirmed GitHub star.
UPDATE "user" SET
    star_prompt_shown_count = GREATEST(star_prompt_shown_count, sqlc.arg('max_showings')::int),
    star_prompt_last_shown_at = COALESCE(star_prompt_last_shown_at, now())
WHERE id = sqlc.arg('id')
RETURNING *;

-- name: JoinCloudWaitlist :one
-- Records interest in cloud runtimes. Does NOT mark onboarding
-- complete — the user still has to pick a real path (CLI / Skip)
-- in Step 3. Repeating the call overwrites email + reason.
UPDATE "user" SET
    cloud_waitlist_email = $2,
    cloud_waitlist_reason = $3,
    updated_at = now()
WHERE id = $1
  -- A tombstone takes no personal data, even from a request that was
  -- already in flight when the account was deleted.
  AND deleted_at IS NULL
RETURNING *;

-- name: GetUserDeletedAt :one
-- Account state for the auth check: NULL while the account is live.
SELECT deleted_at FROM "user"
WHERE id = $1;

-- name: GetUserAccountState :one
-- What the auth check needs: both are NULL while the account is live.
SELECT deleted_at, suspended_at FROM "user"
WHERE id = $1;

-- name: SuspendUser :one
-- Suspending an account that is already suspended keeps the first record.
UPDATE "user" SET
    suspended_at = COALESCE(suspended_at, now()),
    suspended_by = CASE WHEN suspended_at IS NULL THEN sqlc.arg(actor)::text ELSE suspended_by END,
    suspended_reason = CASE WHEN suspended_at IS NULL THEN sqlc.arg(reason)::text ELSE suspended_reason END
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: UnsuspendUser :one
UPDATE "user" SET
    suspended_at = NULL,
    suspended_by = NULL,
    suspended_reason = NULL
WHERE id = $1
RETURNING *;

-- name: LockUserForDeletion :one
-- Serializes concurrent deletion requests for one account.
SELECT * FROM "user"
WHERE id = $1
FOR UPDATE;

-- name: TombstoneUser :one
-- Turns a live account into a tombstone: the id stays so authored content
-- keeps a valid author, every personal field is cleared, and the email is
-- replaced so the address can sign up again as a new account.
UPDATE "user" SET
    deleted_at = now(),
    name = '',
    email = 'deleted-' || id::text || '@deleted.invalid',
    avatar_url = NULL,
    profile_description = '',
    onboarding_questionnaire = '{}'::jsonb,
    cloud_waitlist_email = NULL,
    cloud_waitlist_reason = NULL,
    language = NULL,
    timezone = NULL,
    starter_content_state = NULL,
    whats_new_seen_version = NULL,
    layout_tour_seen_at = NULL,
    github_user_id = NULL,
    github_login = NULL,
    git_name = NULL,
    git_email = NULL,
    chinese_holiday_calendar = NULL,
    updated_at = now()
WHERE id = $1
  AND deleted_at IS NULL
RETURNING *;
