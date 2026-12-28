-- Synthetic E05 fixture. Run once as the bootstrap superuser in a disposable
-- PostgreSQL 17 cluster. CREATE ROLE changes the entire cluster.
BEGIN;

DO $guard$
BEGIN
    IF current_setting('server_version_num')::integer / 10000 <> 17 THEN
        RAISE EXCEPTION 'Expected a disposable PostgreSQL 17 cluster';
    END IF;
END
$guard$;

-- The owner cannot log in. No reader receives membership in any other role.
-- This file sets no passwords. Only the gateway runner provisions temporary
-- credentials after loading the fixture in its disposable Compose project.
CREATE ROLE df_orders_owner NOLOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION;
CREATE ROLE df_a_east       LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION;
CREATE ROLE df_a_south      LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION;
CREATE ROLE df_b_east       LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION;
CREATE ROLE df_unmapped     LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION;
CREATE ROLE df_ungranted    LOGIN NOINHERIT NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION;

-- Keep the existing reference stack's public.orders and database ACLs intact.
CREATE SCHEMA enterprise_e05 AUTHORIZATION df_orders_owner;
REVOKE ALL ON SCHEMA enterprise_e05 FROM PUBLIC;
GRANT USAGE ON SCHEMA enterprise_e05 TO
    df_a_east, df_a_south, df_b_east, df_unmapped, df_ungranted;

CREATE TABLE enterprise_e05.orders (
    tenant_id text NOT NULL,
    region text NOT NULL,
    order_id text PRIMARY KEY,
    status text NOT NULL,
    amount integer NOT NULL
);
INSERT INTO enterprise_e05.orders (tenant_id, region, order_id, status, amount) VALUES
    ('A', 'east',  'E01', '待发货', 100),
    ('A', 'east',  'E02', '已发货', 200),
    ('A', 'south', 'S01', '已发货', 300),
    ('B', 'east',  'B01', '待发货', 400);

ALTER TABLE enterprise_e05.orders OWNER TO df_orders_owner;
REVOKE ALL ON enterprise_e05.orders FROM PUBLIC;
ALTER TABLE enterprise_e05.orders ENABLE ROW LEVEL SECURITY;
ALTER TABLE enterprise_e05.orders FORCE ROW LEVEL SECURITY;

-- PostgreSQL selects the applicable policy by role. SESSION_USER also binds
-- each predicate to the original login. Neither input comes from query text.
CREATE POLICY orders_a_east ON enterprise_e05.orders FOR SELECT TO df_a_east
    USING (SESSION_USER = 'df_a_east' AND tenant_id = 'A' AND region = 'east');
CREATE POLICY orders_a_south ON enterprise_e05.orders FOR SELECT TO df_a_south
    USING (SESSION_USER = 'df_a_south' AND tenant_id = 'A' AND region = 'south');
CREATE POLICY orders_b_east ON enterprise_e05.orders FOR SELECT TO df_b_east
    USING (SESSION_USER = 'df_b_east' AND tenant_id = 'B' AND region = 'east');

-- df_unmapped exercises default-deny RLS. df_ungranted has no table access.
GRANT SELECT (order_id, status) ON enterprise_e05.orders TO
    df_a_east, df_a_south, df_b_east, df_unmapped;

COMMIT;
