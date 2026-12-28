-- MUL-11258: minting a code checks whether its sign-in link was already used
-- (CreateCLILoginCode), and redeeming one deletes the link's other unredeemed
-- codes (ConsumeCLILoginCode). Both look rows up by code_challenge, which had
-- no index, so each request scanned the whole table, including every
-- used-link marker kept for 24 hours across all users.
CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_cli_login_code_challenge
    ON cli_login_code (code_challenge);
