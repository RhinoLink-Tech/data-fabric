-- Runs only in the isolated demo cluster, on first startup.
BEGIN;
REVOKE ALL ON DATABASE df_permission_demo, postgres, template1 FROM PUBLIC;
REVOKE ALL ON SCHEMA public FROM PUBLIC;

CREATE SCHEMA permission_demo;
CREATE TABLE permission_demo.orders (
    id integer PRIMARY KEY,
    region text NOT NULL,
    customer text NOT NULL,
    amount integer NOT NULL
);
INSERT INTO permission_demo.orders (id, region, customer, amount) VALUES
    (1001, '华东', '张三', 8000),
    (1002, '华南', '李四', 6000),
    (1003, '华东', '王五', 3000);

DO $setup$
DECLARE
    admin_pwd text := rtrim(pg_read_file('/run/df-private/admin_password'), E'\r\n');
    reader_pwd text := rtrim(pg_read_file('/run/df-private/reader_password'), E'\r\n');
BEGIN
    IF admin_pwd !~ '^[0-9a-f]{64}$' OR reader_pwd !~ '^[0-9a-f]{64}$' OR reader_pwd = admin_pwd THEN
        RAISE EXCEPTION 'Supply two different 64-character lowercase hex demo passwords';
    END IF;
    EXECUTE format('CREATE ROLE df_demo_reader LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE
                    NOINHERIT NOREPLICATION NOBYPASSRLS CONNECTION LIMIT 8 PASSWORD %L', reader_pwd);
END
$setup$;

GRANT CONNECT ON DATABASE df_permission_demo TO df_demo_reader;
GRANT USAGE ON SCHEMA permission_demo TO df_demo_reader;
GRANT SELECT ON TABLE permission_demo.orders TO df_demo_reader;
ALTER ROLE df_demo_reader SET default_transaction_read_only = on;
ALTER ROLE df_demo_reader SET search_path = pg_catalog, permission_demo;
COMMIT;
