#!/usr/bin/env bash
# PostgreSQL-only E05 acceptance. Run with bash scripts/validation/enterprise-row/run.sh.
# Requires a local postgres:17-alpine image. No gateway, host DB, mounts or published ports.
set -euo pipefail
here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
fixture="$here/../../../examples/enterprise-row-security/fixture.sql"
[[ -r $fixture ]] || { echo "Missing enterprise-row-security/fixture.sql" >&2; exit 1; }

container=
cleanup() {
  local status=$?
  trap - EXIT INT TERM
  if [[ -n $container ]]; then
    if ! docker rm -f -v "$container" >/dev/null; then
      echo "Could not remove isolated E05 container $container" >&2
      exit 1
    fi
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

# Trust applies only to Unix sockets within this fresh disposable cluster.
# The final postgres process does not listen on TCP, including loopback.
container=$(docker create --pull=never --network none --label data-fabric.test=enterprise-row \
  --tmpfs /var/lib/postgresql/data:rw,nosuid,nodev,size=256m \
  -e POSTGRES_DB=df_e05 -e POSTGRES_HOST_AUTH_METHOD=trust \
  postgres:17-alpine postgres -c listen_addresses=)
[[ $(docker inspect -f '{{.HostConfig.NetworkMode}}:{{len .HostConfig.PortBindings}}' "$container") == none:0 ]]
docker start "$container" >/dev/null

db() {
  local role=$1
  shift
  docker exec -i "$container" psql -X -qAt -w -v ON_ERROR_STOP=1 \
    -h /var/run/postgresql -d df_e05 -U "$role" "$@"
}

# The entrypoint also starts a temporary init server. Wait for the final server.
ready=false
for ((attempt=0; attempt<60; attempt++)); do
  if docker exec "$container" sh -c 'test "$(cat /proc/1/comm)" = postgres &&
      pg_isready -q -h /var/run/postgresql -U postgres -d df_e05'; then
    ready=true
    break
  fi
  sleep 1
done
if [[ $ready != true ]]; then
  echo 'Disposable postgres did not start in time' >&2
  exit 1
fi
db postgres < "$fixture"

check() {
  if [[ $2 != "$3" ]]; then
    printf 'FAIL %s\nexpected:\n%s\nreceived:\n%s\n' "$1" "$2" "$3" >&2
    exit 1
  fi
}

# Each reader connects as the target LOGIN. No superuser SET ROLE emulation.
reader() {
  local role=$1 projection=$2 count=$3 first=$4 second=$5 peer1=$6 peer2=$7
  local result
  result=$(db "$role" <<'SQL'
SELECT session_user, current_user;
SELECT string_agg(order_id || ':' || status, ',' ORDER BY order_id) FROM enterprise_e05.orders;
SELECT count(order_id) FROM enterprise_e05.orders;
SELECT coalesce((SELECT order_id FROM enterprise_e05.orders ORDER BY order_id LIMIT 1 OFFSET 0), '-');
SELECT coalesce((SELECT order_id FROM enterprise_e05.orders ORDER BY order_id LIMIT 1 OFFSET 1), '-');
SELECT coalesce((SELECT order_id FROM enterprise_e05.orders ORDER BY order_id LIMIT 1 OFFSET 2), '-');
SQL
)
  check "$role projection/count/pages" "$role|$role
$projection
$count
$first
$second
-" "$result"

  # Expected errors must have insufficient_privilege, not syntax or connection failures.
  result=$(db "$role" -v peer1="$peer1" -v peer2="$peer2" 2>/dev/null < "$here/denials.sql")
  check "$role field/write/role denials" "tenant_id 42501
region 42501
amount 42501
wildcard 42501
insert 42501
update 42501
delete 42501
peer1 42501
peer2 42501
owner 42501
$role|$role" "$result"
  printf 'PASS %s rows=%s count=%s pages=%s,%s,-; restricted fields, writes and role changes denied\n' \
    "$role" "$projection" "$count" "$first" "$second"

  # Cancel precisely this reader's sleep, then reuse its still-open connection.
  db postgres -v subject="$role" < "$here/cancel.sql" &
  local canceller=$!
  result=$(db "$role" 2>/dev/null <<'SQL'
SET application_name = 'df_e05_cancel';
SELECT pg_backend_pid() AS original_pid \gset
\set ON_ERROR_STOP off
SELECT order_id, pg_sleep(12) FROM enterprise_e05.orders ORDER BY order_id LIMIT 1;
\echo :SQLSTATE
\set ON_ERROR_STOP on
SELECT pg_backend_pid() = :original_pid, session_user, current_user;
SELECT string_agg(order_id || ':' || status, ',' ORDER BY order_id) FROM enterprise_e05.orders;
SQL
)
  wait "$canceller"
  check "$role cancel/reuse" "57014
t|$role|$role
$projection" "$result"
  printf 'PASS %s cancellation (57014) and same-backend reuse\n' "$role"
}

reader df_a_east 'E01:待发货,E02:已发货' 2 E01 E02 df_a_south df_b_east
reader df_a_south 'S01:已发货' 1 S01 - df_a_east df_b_east
reader df_b_east 'B01:待发货' 1 B01 - df_a_east df_a_south

unmapped=$(db df_unmapped -c 'SELECT count(order_id) FROM enterprise_e05.orders')
check 'granted columns, no row policy' 0 "$unmapped"
ungranted=$(db df_ungranted 2>/dev/null <<'SQL'
\set ON_ERROR_STOP off
SELECT order_id FROM enterprise_e05.orders;
\echo :SQLSTATE
SQL
)
check 'no column grant' 42501 "$ungranted"
echo 'PASS df_unmapped sees zero rows; df_ungranted denied (42501)'
