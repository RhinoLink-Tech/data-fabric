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