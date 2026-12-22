#!/usr/bin/env bash
# Run only the reference calculation. No host database, published port or gateway.
set -euo pipefail
cd "$(dirname "$0")/../../.."
assets=docs/validation/enterprise/v1
suite=scripts/validation/enterprise
image=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["baseline"]["postgresImage"])' "$assets/matrix.json")
[[ "$image" =~ ^postgres@sha256:[[:xdigit:]]{64}$ ]] || exit 2
if ! docker image inspect "$image" >/dev/null 2>&1; then
    registry=$(python3 -c 'import json, sys; print(json.load(open(sys.argv[1]))["baseline"]["registryImage"])' "$assets/matrix.json")
    docker pull "$registry"
    expected=${image#postgres@}
    actual=$(docker image inspect "$registry" --format '{{.Id}}')
    if [[ "$actual" != "$expected" ]]; then
        echo "The available registry image differs from the recorded local image ID." >&2
        echo "Record a new profile and rerun the checks before changing this baseline." >&2
        exit 1
    fi
    image=$registry
fi
tmp=$(mktemp -d)
container=
cleanup() {
    if [[ -n "$container" ]]; then docker rm -fv "$container" >/dev/null; fi
    rm -f "$tmp/suite.test"
    rmdir "$tmp"
}
trap cleanup EXIT
trap 'exit 130' INT TERM
CGO_ENABLED=0 GOOS=linux go test -mod=readonly -c -o "$tmp/suite.test" "./$suite"
container=$(docker run --pull never -d --network none --tmpfs /var/lib/postgresql/data:rw,size=128m \
    --mount "type=bind,src=$PWD/$assets,dst=/check/$assets,readonly" \
    --mount "type=bind,src=$tmp/suite.test,dst=/check/$suite/suite.test,readonly" \
    -e POSTGRES_DB=df_e01 -e POSTGRES_HOST_AUTH_METHOD=trust "$image" -c listen_addresses=)
for i in {1..60}; do
    # The init process temporarily runs another postgres. Wait for the final PID 1.
    if docker exec "$container" sh -c 'test "$(cat /proc/1/comm)" = postgres && pg_isready -q -U postgres -d df_e01'; then
        docker exec -u postgres -w "/check/$suite" -e DF_E01_DISPOSABLE=1 "$container" \
            ./suite.test -test.v -test.timeout=45s -test.run '^Test(EnterpriseMatrix|PostgresReference)$'
        exit 0
    fi
    sleep 1
done
echo "PostgreSQL did not become ready in the disposable container" >&2
exit 1
