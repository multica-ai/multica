-- name: InsertUserAcquisition :exec
-- First-touch attribution is immutable: ON CONFLICT DO NOTHING guarantees
-- repeat calls or races never overwrite the original signup channel.
INSERT INTO user_acquisition (
    user_id,
    channel,
    utm_source,
    utm_medium,
    utm_campaign,
    utm_content,
    utm_term,
    referrer_host,
    landing_path,
    signup_surface,
    raw_source
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11
)
ON CONFLICT (user_id) DO NOTHING;

-- name: GetUserAcquisition :one
SELECT * FROM user_acquisition
WHERE user_id = $1;
