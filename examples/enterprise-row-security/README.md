# Gateway row filtering and PostgreSQL native isolation

This [#962](https://github.com/RhinoLink-Tech/data-fabric/issues/962) example
tests the database side of the enterprise authorization design. Two tenants
both call a region `east`. Each reader issues the same query against one table
without supplying a tenant or region.

~~~sql
SELECT order_id, status FROM enterprise_e05.orders ORDER BY order_id;
SELECT count(order_id) FROM enterprise_e05.orders;
~~~

| PostgreSQL login | Tenant | Region | Ordered IDs | Count |
| --- | --- | --- | --- | --- |
| `df_a_east` | A | east | E01, E02 | 2 |
| `df_a_south` | A | south | S01 | 1 |
| `df_b_east` | B | east | B01 | 1 |
| `df_unmapped` | No matching row policy | — | Empty | 0 |
| `df_ungranted` | No column grant | — | Rejected | SQLSTATE 42501 |

## Reproduce in a disposable cluster

From the repository root, use Bash and Docker with a locally cached
`postgres:17-alpine` image. The [runner](../../scripts/validation/enterprise-row/run.sh)
uses a fresh container with networking disabled, no published ports, and
local Unix sockets. It removes the container and its temporary data on exit.

~~~bash
docker image inspect postgres:17-alpine --format '{{.Id}}'
bash scripts/validation/enterprise-row/run.sh
~~~

The reference run used PostgreSQL 17.11 on Linux amd64 with local image ID
`sha256:266d3c257594e195b309ae9d1805e54c788f1d7b375f56bf6c367aac6c917e7b`.
Record the actual image ID when reproducing the checks because the tag can move.

[fixture.sql](fixture.sql) creates cluster-wide roles. Load it only in a
fresh, isolated test cluster as its bootstrap superuser. It creates the
`enterprise_e05` schema in the selected database and leaves `public.orders`
and database-wide privileges untouched. It assumes the fresh database's
default CONNECT permission. Existing roles or a conflicting schema cause
setup to fail. The fixture contains no passwords. Socket-local trust is
confined to the test container and must never be used for a deployed gateway.

## What enforces the result

PostgreSQL applies row-level security before returning rows or computing
counts. Each SELECT policy names a specific login, checks `SESSION_USER`
and fixes both tenant and region. A client cannot select the scope with a
query parameter or session variable. Each reader logs in directly and has
no membership in another reader or the non-login owner. Row security is
enabled and forced on the table. Superusers and roles with BYPASSRLS remain
outside this boundary.

Readers with column grants may select only `order_id` and `status`. They
cannot read `tenant_id`, `region` or `amount`, or write to the table.
The two negative controls distinguish an empty visible set from an explicit
privilege error. Neither role is a fallback for unmapped gateway users.

## Run through REST and remote MCP

From the repository root, build a gateway image from the same checkout.
The second command uses only locally cached images. It requires Go, Docker
Compose, `mysql:8.4.13` for reference metadata and sample data, and
`postgres:17-alpine`. It creates a short-lived reference project with its
own OIDC issuer, generated credentials, REST service and remote MCP service.
Use an isolated test host. The reference profile binds host ports to loopback.
On Linux, pass `-direct-container-networking` when the runner needs to use the
disposable Docker bridge.

~~~bash
docker build -t data-fabric:e05 .
go run ./deploy/mcp/reference/cmd/enterprise-row -image data-fabric:e05
~~~

The fixture registers three sources against **one physical table**. Each
source uses its own fixed PostgreSQL login and pool. A setup identity in each
tenant owns the registrations. Policy publication matches tenant and subject
together for both read and metadata, without shared sources or admin override.
These aliases represent independently authenticated clients. The two
`app-a` subjects intentionally have the same name.

| Client alias | Verified tenant / subject | Login | Discoverable and readable columns | IDs |
| --- | --- | --- | --- | --- |
| `app-a` | tenant-a / app-a | df_a_east | order_id, status | E01, E02 |
| `app-b` | tenant-a / app-b | df_a_south | order_id, status | S01 |
| `app-a-tenant-b` | tenant-b / app-a | df_b_east | order_id, status | B01 |
| `east-agent` | tenant-a / east-agent | df_a_east | order_id | E01, E02 |
| `unmapped-peer` | tenant-a / unmapped-peer | No orders grant | None | Denied |

An Agent should use its assigned source ID, call `list_tables`, and pass the
returned schema and table to `describe_table`. For `east-agent` the
`readable_columns` list contains just `order_id`. Request only that column,
without supplying a tenant or region. Stop on denial and ask for the
missing permission through the organization's approval process. Never
change credentials or try a peer's source to finish the task.

The runner compares exact rows, counts, columns and one-row pages in both
pagination and streaming modes. It checks a filtered read, an aggregate
self-join, denied use of restricted columns in a join or subquery, tenant and
source boundaries, and attempts to resume another subject's cursor. The MCP
`list_tables`, `search_schema` and `describe_table` checks are separate from
the REST query checks.

The last step opens four cursors and removes only the tenant-a `app-a`
rule through a versioned REST publication. After the MCP owner converges,
new reads, table discovery and all four continuations must be denied or
empty as appropriate. The Agent, the other region and tenant-b keep their
grants. This is withdrawal of a gateway policy. It does not drop the
database login. Already executing requests can finish on their pinned
snapshot under [ADR-004](../../docs/decisions/adr-004-versioned-table-policy-publication.md).

## Gateway filters on a shared source

The same REST and remote MCP command also tests ordinary PostgreSQL and
MySQL `orders` tables in the disposable stack. Neither sample table needs
native row security. Each database uses one shared registration for two
signed callers. The gateway binds a mandatory status equality and exposes
only `id`. Both callers issue `SELECT id FROM orders ORDER BY id`.

| Caller in tenant-a | Fixed status | IDs before change | Count |
|---|---|---|---|
| app-a | shipped | 1, 3 | 2 |
| app-b | new | 2 | 1 |

The run checks an out-of-scope bound ID, forbidden columns and unsupported
query shapes, counts, independent continuations and the Agent metadata
hint. It changes only app-a's row condition to `new` on each database.
After propagation, all eight old continuations across two databases, two
transports and two execution modes must be denied. Fresh app-a requests
must see only ID 2. The database-only runner above covers the native
PostgreSQL fixture separately.

See [gateway row rules](../../docs/security/table-level-authorization.md#gateway-row-rules-for-postgresql-and-mysql)
for configuration, trust assumptions and the supported SQL subset.

## Temporary approval scenario

Use an isolated, locally built gateway image containing the
[temporary access preview](../../docs/security/temporary-access.md).
Reuse the direct container networking setup above on a compatible Docker host.

~~~bash
go run ./deploy/mcp/reference/cmd/enterprise-row \
  -image data-fabric-e05:approvals-local -direct-container-networking -check-approvals
~~~

The scenario removes the initial standing test grants, publishes reviewed
templates and requests only `id` from the permitted `id` and `amount` columns.
Both pending and approved requests must be denied until separately activated.
For revocation and natural expiry, verify eight old cursors are denied in
each run across both databases, REST and MCP, pagination and streaming.
Check fresh reads and discovery stop for the affected subject and a second
subject's grant still works. The runner uses disposable registrations,
synthetic identities and a shared metadata primary.

To [compare two gateway builds](../agent-access-check/README.md), use the
separate four-order fixture. It opens a second page for both identities and
checks each version against the same reviewed expectations.

### Verify revocation on multiple replicas

Append `-replicas` to the approval command. The test uses two API owners
and two remote MCP owners, a routing ingress and a shared metadata primary.
The requester uses the first API owner and the reviewer uses the second.
The test verifies the owner of each open cursor and checks all 16 old
cursors after each of revocation and natural expiry. It restarts the
second API and MCP owners after revocation, then checks both the revoked
and independent application before the original grant deadline.

The routed MCP test session lasts 300 seconds in this scenario, longer
than the grant under test. An expired transport session or a network
error cannot satisfy the expected table denial. Both modes check effective
access against live columns, the tenant-scoped review journal and
observed REST and MCP decisions. All identities are synthetic.

## Limits

The native PostgreSQL scenario assumes fixed, pre-provisioned bindings. Do not switch the
login of an existing pool or expose its database credentials. Tenant peers
may see source registrations under existing source-discovery rules. Access
to the protected table and its metadata is checked separately. The fixture
does not establish a universal connector policy, production identity mapping,
distributed activation, export safety, delegated user access, live
WorkBuddy behavior or a revocation guarantee for in-flight data. Those
require independent evidence under [#975](https://github.com/RhinoLink-Tech/data-fabric/issues/975).
