-- Check each independent restriction, restoring the original login between SET ROLEs.
-- Writes target no rows so even a regressed grant cannot alter subsequent cases.
\set ON_ERROR_STOP off
SELECT tenant_id FROM enterprise_e05.orders;
\echo tenant_id :SQLSTATE
SELECT region FROM enterprise_e05.orders;
\echo region :SQLSTATE
SELECT amount FROM enterprise_e05.orders;
\echo amount :SQLSTATE
SELECT * FROM enterprise_e05.orders;
\echo wildcard :SQLSTATE
INSERT INTO enterprise_e05.orders SELECT 'A', 'east', 'unused', 'unused', 0 WHERE false;
\echo insert :SQLSTATE
UPDATE enterprise_e05.orders SET status = 'unused' WHERE false;
\echo update :SQLSTATE
DELETE FROM enterprise_e05.orders WHERE false;
\echo delete :SQLSTATE
SET ROLE :"peer1";
\echo peer1 :SQLSTATE
RESET ROLE;
SET ROLE :"peer2";
\echo peer2 :SQLSTATE
RESET ROLE;
SET ROLE df_orders_owner;
\echo owner :SQLSTATE
RESET ROLE;
\set ON_ERROR_STOP on
SELECT session_user, current_user;
