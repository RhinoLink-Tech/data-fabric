#!/usr/bin/env bash
# Local, synthetic contract fixture only: no host ports, no production network or volumes.
set -euo pipefail
repo=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
go_bin=${DF_TEST_GO_BIN:-go}
base=${DF_TEST_RUNNER_IMAGE:-alpine:3.22}
revision=$(git -C "$repo" rev-parse HEAD)
echo "Synthetic hosted TLS rehearsal using source $revision"
dir=$(mktemp -d /tmp/df-isolated-tls.XXXXXXXX)
suffix="$$-$RANDOM"
network="df-isolated-tls-$suffix"
tidb="df-isolated-tidb-$suffix"
ch="df-isolated-clickhouse-$suffix"
cleanup() {
  docker rm -f "$tidb" "$ch" >/dev/null 2>&1 || true
  docker network rm "$network" >/dev/null 2>&1 || true
  case "$dir" in /tmp/df-isolated-tls.*) rm -rf -- "$dir" ;; *) echo "Refusing unsafe cleanup path" >&2 ;; esac
}
trap cleanup EXIT
chmod 755 "$dir"
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=Synthetic Data Fabric CA' -addext 'basicConstraints=critical,CA:TRUE' -keyout "$dir/ca.key" -out "$dir/ca.crt" >/dev/null 2>&1
openssl req -newkey rsa:2048 -nodes -subj '/CN=localhost' -keyout "$dir/server.key" -out "$dir/server.csr" >/dev/null 2>&1
cat > "$dir/server.ext" <<'EOF'
basicConstraints=critical,CA:FALSE
keyUsage=critical,digitalSignature,keyEncipherment
extendedKeyUsage=serverAuth
subjectAltName=DNS:localhost,DNS:tidb.fixture,DNS:clickhouse.fixture,IP:127.0.0.1
EOF
openssl x509 -req -days 1 -in "$dir/server.csr" -CA "$dir/ca.crt" -CAkey "$dir/ca.key" -CAcreateserial -extfile "$dir/server.ext" -out "$dir/server.crt" >/dev/null 2>&1
openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj '/CN=Untrusted Synthetic CA' -addext 'basicConstraints=critical,CA:TRUE' -keyout "$dir/bad-ca.key" -out "$dir/bad-ca.crt" >/dev/null 2>&1
cat > "$dir/tidb.toml" <<'EOF'
[security]
ssl-cert = "/etc/df-fixture/server.crt"
ssl-key = "/etc/df-fixture/server.key"
EOF
cat > "$dir/clickhouse-tls.xml" <<'EOF'
<clickhouse>
 <tcp_port_secure>9440</tcp_port_secure>
 <openSSL><server>
  <certificateFile>/etc/df-fixture/server.crt</certificateFile>
  <privateKeyFile>/etc/df-fixture/server.key</privateKeyFile>
  <verificationMode>none</verificationMode>
 </server></openSSL>
</clickhouse>
EOF
# These keys and credentials are deliberately throwaway; nothing is published on a host port.
chmod 644 "$dir"/*.crt "$dir/server.key" "$dir/tidb.toml" "$dir/clickhouse-tls.xml"
mkdir "$dir/source"
git -C "$repo" archive "$revision" | tar -x -C "$dir/source"
cat > "$dir/source/internal/database/isolated_hosted_tls_rehearsal_test.go" <<'GO'
package database

import (
    "context"
    "os"
    "strconv"
    "testing"
    "time"
    "github.com/RhinoLink-Tech/data-fabric/internal/model"
)

func TestIsolatedHostedTLSCrossNetwork(t *testing.T) {
    host, serverName := os.Getenv("DF_TEST_IP"), os.Getenv("DF_TEST_SERVER_NAME")
    port, err := strconv.Atoi(os.Getenv("DF_TEST_PORT"))
    if err != nil || host == "" || serverName == "" { t.Fatal("synthetic fixture not configured") }
    kind := model.DatabaseType(os.Getenv("DF_TEST_TYPE"))
    policy, err := NewFixedIPEgressPolicyWithClickHouse([]string{host+"/32"}, []int{port}, "/df-fixture/ca.crt", false, false, true, true)
    if err != nil { t.Fatal(err) }
    source := &model.DataSource{ID:"synthetic-hosted", Type:kind, Config:model.DataSourceConfig{
        Host:host, Port:port, Database:"data_fabric_contract", Username:"browser_reader", Password:"synthetic-reader-only",
        SSL:true, TLSServerName:serverName, TLSCA:"custom",
    }}
    ctx,cancel := context.WithTimeout(context.Background(),20*time.Second)
    defer cancel()
    if err := policy.CheckRestrictedSourceConnectivity(ctx,source); err != nil { t.Fatalf("verified TLS probe: %v",err) }
    pool,err := NewRestrictedConnectionPool(nil,nil,nil,true,policy)
    if err != nil { t.Fatal(err) }
    defer pool.CloseAll()
    db,err := pool.GetConnection(ctx,source)
    if err != nil { t.Fatal(err) }
    var count int
    if err := db.QueryRowContext(ctx,"SELECT COUNT(*) FROM browser_orders").Scan(&count); err != nil || count != 3 { t.Fatalf("synthetic rows=%d err=%v",count,err) }
    if _,err := db.ExecContext(ctx,"INSERT INTO browser_orders VALUES (4, 'denied')"); err == nil { t.Fatal("restricted INSERT unexpectedly succeeded") }
    wrong := *source
    wrong.Config.TLSServerName = "wrong.fixture"
    if err := policy.CheckRestrictedSourceConnectivity(ctx,&wrong); err == nil { t.Fatal("incorrect server identity accepted") }
}
GO
(
  cd "$dir/source"
  CGO_ENABLED=0 "$go_bin" test -c -o "$dir/database.test" ./internal/database
)
chmod 755 "$dir/database.test"
docker network create --internal "$network" >/dev/null
docker run -d --pull never --name "$tidb" --network "$network" --network-alias tidb.fixture \
  --mount "type=bind,src=$dir,dst=/etc/df-fixture,readonly" \
  pingcap/tidb:v8.5.8 --config=/etc/df-fixture/tidb.toml --host=0.0.0.0 --store=unistore --path=/tmp/df-isolated-tidb --initialize-insecure=true >/dev/null
docker run -d --pull never --name "$ch" --network "$network" --network-alias clickhouse.fixture --ulimit nofile=262144:262144 \
  --tmpfs /var/lib/clickhouse \
  --mount "type=bind,src=$dir,dst=/etc/df-fixture,readonly" \
  --mount "type=bind,src=$dir/clickhouse-tls.xml,dst=/etc/clickhouse-server/config.d/df-isolated-tls.xml,readonly" \
  -e CLICKHOUSE_DB=data_fabric_contract -e CLICKHOUSE_USER=fixture_admin \
  -e CLICKHOUSE_PASSWORD=synthetic-admin-only -e CLICKHOUSE_DEFAULT_ACCESS_MANAGEMENT=1 \
  clickhouse/clickhouse-server:26.8.20.9-alpine >/dev/null

tidb_ready=false
for _ in $(seq 1 90); do
  if docker run --rm --pull never --network "container:$tidb" \
    --mount "type=bind,src=$dir,dst=/df-fixture,readonly" \
    --entrypoint mysql mysql:8.4.13@sha256:a0225d1ea6631c8bc2385dc4c2faba17bbf1834ecf369e1659a9a382bd8d5dd7 --protocol=tcp --host=localhost --port=4000 --user=root \
    --ssl-mode=VERIFY_IDENTITY --ssl-ca=/df-fixture/ca.crt -Nse 'SELECT 1' >/dev/null 2>&1; then tidb_ready=true; break; fi
  sleep 2
done
if [ "$tidb_ready" != true ]; then docker logs --tail 35 "$tidb"; echo 'isolated TiDB TLS readiness failed' >&2; exit 1; fi
docker run --rm --pull never --network "container:$tidb" \
  --mount "type=bind,src=$dir,dst=/df-fixture,readonly" \
  --entrypoint mysql mysql:8.4.13@sha256:a0225d1ea6631c8bc2385dc4c2faba17bbf1834ecf369e1659a9a382bd8d5dd7 --protocol=tcp --host=localhost --port=4000 --user=root \
  --ssl-mode=VERIFY_IDENTITY --ssl-ca=/df-fixture/ca.crt -e "CREATE DATABASE data_fabric_contract; CREATE TABLE data_fabric_contract.browser_orders (id BIGINT PRIMARY KEY, status VARCHAR(16)); INSERT INTO data_fabric_contract.browser_orders VALUES (1,'shipped'),(2,'new'),(3,'shipped'); CREATE USER 'browser_reader'@'%' IDENTIFIED BY 'synthetic-reader-only'; GRANT SELECT ON data_fabric_contract.browser_orders TO 'browser_reader'@'%';"
tidb_count=$(docker run --rm --pull never --network "container:$tidb" \
  --mount "type=bind,src=$dir,dst=/df-fixture,readonly" -e MYSQL_PWD=synthetic-reader-only \
  --entrypoint mysql mysql:8.4.13@sha256:a0225d1ea6631c8bc2385dc4c2faba17bbf1834ecf369e1659a9a382bd8d5dd7 --protocol=tcp --host=localhost --port=4000 --user=browser_reader \
  --ssl-mode=VERIFY_IDENTITY --ssl-ca=/df-fixture/ca.crt -Nse 'SELECT COUNT(*) FROM data_fabric_contract.browser_orders')
test "$tidb_count" = 3
if docker run --rm --pull never --network "container:$tidb" \
  --mount "type=bind,src=$dir,dst=/df-fixture,readonly" -e MYSQL_PWD=synthetic-reader-only \
  --entrypoint mysql mysql:8.4.13@sha256:a0225d1ea6631c8bc2385dc4c2faba17bbf1834ecf369e1659a9a382bd8d5dd7 --protocol=tcp --host=localhost --port=4000 --user=browser_reader \
  --ssl-mode=VERIFY_IDENTITY --ssl-ca=/df-fixture/ca.crt -e "INSERT INTO data_fabric_contract.browser_orders VALUES (4,'not-allowed')" >/dev/null 2>&1; then
  echo 'TiDB synthetic reader unexpectedly had INSERT privilege' >&2; exit 1
fi
echo 'TiDB verified TLS synthetic query returned 3 rows; reader INSERT denied.'

ch_ready=false
for _ in $(seq 1 90); do
  if docker exec "$ch" clickhouse-client --host 127.0.0.1 --port 9000 --user fixture_admin --password synthetic-admin-only --database data_fabric_contract --query 'SELECT 1' >/dev/null 2>&1; then ch_ready=true; break; fi
  sleep 2
done
if [ "$ch_ready" != true ]; then docker logs --tail 35 "$ch"; echo 'isolated ClickHouse readiness failed' >&2; exit 1; fi
docker exec "$ch" clickhouse-client --host 127.0.0.1 --port 9000 --user fixture_admin --password synthetic-admin-only --database data_fabric_contract --multiquery --query "CREATE TABLE browser_orders (id UInt64, status String) ENGINE=Memory; INSERT INTO browser_orders VALUES (1,'shipped'),(2,'new'),(3,'shipped'); CREATE USER browser_reader IDENTIFIED WITH sha256_password BY 'synthetic-reader-only'; GRANT SELECT ON data_fabric_contract.browser_orders TO browser_reader; GRANT SELECT(name, engine, database, is_temporary) ON system.tables TO browser_reader; GRANT SELECT(name, type, default_expression, comment, database, table) ON system.columns TO browser_reader;"
if docker exec "$ch" clickhouse-client --host 127.0.0.1 --port 9000 --user browser_reader --password synthetic-reader-only --database data_fabric_contract --query "INSERT INTO browser_orders VALUES (4,'not-allowed')" >/dev/null 2>&1; then
  echo 'ClickHouse synthetic reader unexpectedly had INSERT privilege' >&2; exit 1
fi
echo 'ClickHouse synthetic reader INSERT denied.'

docker run --rm --pull never --network "container:$tidb" --user 0 \
  --mount "type=bind,src=$dir,dst=/df-fixture,readonly" --entrypoint /df-fixture/database.test \
  -e DATA_FABRIC_TIDB_TLS_CONTRACT_PORT=4000 -e DATA_FABRIC_TIDB_TLS_ROOT_CA=/df-fixture/ca.crt \
  -e DATA_FABRIC_TIDB_TLS_BAD_CA=/df-fixture/bad-ca.crt -e DATA_FABRIC_TIDB_TLS_CONTRACT_DATABASE=data_fabric_contract \
  -e DATA_FABRIC_TIDB_TLS_CONTRACT_USERNAME=browser_reader -e DATA_FABRIC_TIDB_TLS_CONTRACT_PASSWORD=synthetic-reader-only \
  "$base" -test.run '^TestTiDBRestrictedOnboardingTLSContract$' -test.v
docker run --rm --pull never --network "container:$ch" --user 0 \
  --mount "type=bind,src=$dir,dst=/df-fixture,readonly" --entrypoint /df-fixture/database.test \
  -e DATA_FABRIC_CLICKHOUSE_TLS_CONTRACT_PORT=9440 -e DATA_FABRIC_CLICKHOUSE_TLS_ROOT_CA=/df-fixture/ca.crt \
  -e DATA_FABRIC_CLICKHOUSE_TLS_BAD_CA=/df-fixture/bad-ca.crt -e DATA_FABRIC_CLICKHOUSE_TLS_CONTRACT_DATABASE=data_fabric_contract \
  -e DATA_FABRIC_CLICKHOUSE_TLS_CONTRACT_USERNAME=browser_reader -e DATA_FABRIC_CLICKHOUSE_TLS_CONTRACT_PASSWORD=synthetic-reader-only \
  "$base" -test.run '^TestClickHouseRestrictedOnboardingTLSContract$' -test.v
tidb_ip=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$tidb")
ch_ip=$(docker inspect --format '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$ch")
for entry in "tidb:$tidb_ip:4000:tidb.fixture" "clickhouse:$ch_ip:9440:clickhouse.fixture"; do
  IFS=: read -r typ ip port server_name <<< "$entry"
  docker run --rm --pull never --network "$network" --user 0 \
    --mount "type=bind,src=$dir,dst=/df-fixture,readonly" --entrypoint /df-fixture/database.test \
    -e DF_TEST_IP="$ip" -e DF_TEST_PORT="$port" -e DF_TEST_TYPE="$typ" -e DF_TEST_SERVER_NAME="$server_name" \
    "$base" -test.run '^TestIsolatedHostedTLSCrossNetwork$' -test.v
done
echo 'Isolated ClickHouse and TiDB TLS restricted-pool contracts passed.'
