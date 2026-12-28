-- Only target the sleeping reader on this container's dedicated test database.
SELECT set_config('df_test.reader', :'subject', false) AS reader \gset
DO $cancel$
DECLARE
  deadline timestamptz := clock_timestamp() + interval '8 seconds';
  target integer;
BEGIN
  LOOP
    PERFORM pg_stat_clear_snapshot();
    SELECT pid INTO target
      FROM pg_stat_activity
      WHERE datname = current_database()
        AND usename = current_setting('df_test.reader')
        AND application_name = 'df_e05_cancel'
        AND state = 'active' AND wait_event = 'PgSleep';
    IF target IS NULL THEN
      IF clock_timestamp() >= deadline THEN
        RAISE EXCEPTION 'reader query did not enter pg_sleep';
      END IF;
      PERFORM pg_sleep(0.03);
      CONTINUE;
    END IF;
    IF NOT pg_cancel_backend(target) THEN
      RAISE EXCEPTION 'reader cancellation failed';
    END IF;
    RETURN;
  END LOOP;
END
$cancel$;
