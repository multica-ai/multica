CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS uq_password_login_lockout_email
    ON password_login_lockout (email);
