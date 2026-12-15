CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_verification_code_lockout_email
    ON verification_code_lockout (email);
