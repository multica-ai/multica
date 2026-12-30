-- How many verification codes were emailed to an address for one purpose, and
-- when the next one may be. verification_code cannot answer this: its rows are
-- deleted shortly after the code expires. Rows here are deleted once they no
-- longer limit anything (DeleteStaleVerificationCodeSends).
--
-- email is the address without its +tag (verificationCodeLimitEmail). purpose
-- holds the same values as verification_code.purpose.
CREATE TABLE IF NOT EXISTS verification_code_send (
    email             TEXT NOT NULL,
    purpose           TEXT NOT NULL,
    window_started_at TIMESTAMPTZ NOT NULL,
    sent_count        INTEGER NOT NULL,
    next_send_at      TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (email, purpose)
);
