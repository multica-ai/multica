SET LOCAL lock_timeout = '2s';
SET LOCAL statement_timeout = '10s';

DROP TRIGGER IF EXISTS issue_stage_order_reset ON issue;
DROP FUNCTION IF EXISTS forget_issue_stage_order();
DROP TABLE IF EXISTS issue_stage_order;
