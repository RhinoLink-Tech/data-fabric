# Operator-managed sample sources

The hosted WorkBuddy service can provision the same operator-supplied
**synthetic** test databases as separate, tenant-scoped Data Fabric source
records. This is optional, disabled by default, and is
intended for evaluation data. It does not copy records between tenants or make
a production database safe to share.

Set `DATA_FABRIC_WORKBUDDY_SHARED_TEST_CATALOG` to the path of an
administrator-controlled JSON file inside the service container. The file must
be a regular file, no larger than 64 KiB, with no group or other permission
bits. Mount it read-only from a secret store or another protected location.
Do not commit it, its credentials, or its encryption keys.

The array accepts at most 16 entries. Each entry needs a unique `key` and
`name`, a supported source `type`, a connection `config`, and
`"readOnly": true`. The boolean is an operator declaration: it does not grant
or verify database privileges. The database account must independently have
only the privileges required for the intended read-only task.

A connection is accepted only if it passes the instance's source-type,
address, port and TLS policies. Public IPv4 and extended hosted source types
are **independent, default-off** operator opt-ins; see
[verified TLS data sources](workbuddy-tls-sources.md). Use the instance's
source-type discovery response to see what is actually available.

The gateway validates the entire catalog at startup and refuses to start if
any entry fails policy. In particular, restricted ClickHouse and TiDB entries
require TLS and a verified server identity, including for synthetic sources on
a private network. Do not assume a previously working plaintext catalog will
work after an upgrade. Prepare and verify replacement endpoints before changing
the running gateway; do not remove entries as a shortcut because removal can
deactivate users' managed sample records.
## Check a candidate before replacing the gateway

Run the candidate image's `workbuddy-check-shared-catalog` command with the
candidate deployment's configuration and the intended catalog mounted
read-only. The command uses the same startup policy and catalog parser without
opening a database or contacting the identity provider. It exits nonzero for
an invalid catalog or policy. An incompatible entry is identified by its
one-based index and supported source type, without printing its host,
credentials or catalog contents. For this preflight an empty catalog is
rejected: intentionally removing all samples requires a separate review.

For example, with a protected environment file containing the candidate's
non-secret server, MCP and WorkBuddy settings:

```sh
docker run --rm --network none \
  --env-file /secure/candidate-nonsecret.env \
  --mount type=bind,src=/secure/catalog.json,dst=/run/secrets/catalog.json,readonly \
  -e DATA_FABRIC_WORKBUDDY_SHARED_TEST_CATALOG=/run/secrets/catalog.json \
  --entrypoint /app/main "$CANDIDATE_IMAGE" workbuddy-check-shared-catalog
```

Use the same onboarding and self-service settings, source-type gates, allowed
networks and ports, synthetic Trino pin, and public-address setting as the
candidate gateway. If it uses an operator CA, also mount that CA read-only and
set `DATA_FABRIC_WORKBUDDY_CA_FILE` to the mounted path. The catalog must have
the same protection and be readable by the candidate image's user. A wrapper
that supplies configuration at startup must provide the same effective values
to this command. Do not place passwords in shell arguments or commit the
environment file or catalog.

This validates configuration and policy only: it does not test actual TLS
handshakes, source connectivity, source account privileges, OIDC, database
migrations, the self-service template ID, the credential vault, user access,
or the deployment's rollback path. Verify those separately. Compare intended
catalog keys with the currently deployed catalog in a private environment:
this offline command does not read existing records and cannot detect removed
entries. Removing catalog entries can deactivate already-provisioned samples.
Before cutover, verify that the candidate image, effective configuration and
protected catalog are the same ones that passed the check; a subsequent file
or configuration change invalidates the result.

On successful self-service provisioning, each identity receives its own
metadata record. Removing an entry from the catalog causes its managed record
to be marked inactive on that identity's next provisioning. Clearing a previously
configured catalog path also causes its managed records to become inactive on
subsequent provisioning. Credential
rotation is applied to the managed record during provisioning. Existing
permissions, audit and tenant checks still apply.

The optional synthetic Trino coordinator is a narrowly pinned test fixture,
not a general-purpose public Trino connector. Configure it only for the
approved synthetic environment and keep its network and read-only boundaries.

Run `TestSharedCatalogMySQLLifecycle` with a **new disposable MySQL database**
in `DF_SHARED_TEST_MYSQL_DSN` to check tenant separation and revocation. The
test creates tables and must never target an existing service database.

## Isolated TLS rehearsal

For a disposable example of the ClickHouse and TiDB restricted connection
paths, run `bash scripts/contracts/run_hosted_synthetic_tls_rehearsal.sh`
from a Git checkout with Go, OpenSSL, Docker, and local images
`alpine:3.22`, `mysql:8.4.13`, `pingcap/tidb:v8.5.8`, and
`clickhouse/clickhouse-server:26.8.20.9-alpine`. The script tests the committed
checkout, creates a temporary internal network, synthetic databases and
short-lived certificates, and removes its temporary resources afterward. It
does not use an existing service, source catalog, or production data.

The fixture's temporary keys and credentials are deliberately disposable; do
not use them or their file permissions in a deployment. Passing this test
does not validate your network addresses, trusted CA, stored user records,
existing tokens, upgrade procedure, or rollback. Verify those separately.
