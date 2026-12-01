CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_user_identity_issuer_subject ON user_identity (issuer, subject);
