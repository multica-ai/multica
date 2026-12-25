-- MUL-11576: retire lark_user_binding's legacy composite foreign key
-- (workspace_id, multica_user_id) to member (MUL-11569). The drop runs alone,
-- so it holds only lark_user_binding and member (see 966).
SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

ALTER TABLE lark_user_binding DROP CONSTRAINT IF EXISTS lark_user_binding_member_fk;
