# Table, Column and Row Authorization

Table and column-level authorization adds optional read and metadata permissions inside an already-authorized data source. Data-source ownership and tenant checks still run first. The feature is disabled by default.

## Configuration

Add `table_authorization` to `configs/config.yaml`. Policies are keyed by the data-source ID and match a caller by `user_id`, `tenant_id`, or both. When both are present, both must match.

~~~yaml
table_authorization:
  enabled: true
  data_sources:
    0a12b345-6789-4abc-8def-0123456789ab:
      admin_override: false
      rules:
        - tenant_id: analytics
          read:
            - catalog: lake
              schema: reporting
              table: daily_summary
              columns: [date, total, region]
            - catalog: lake
              schema: sales
              table: "*"
          metadata:
            - catalog: lake
              schema: reporting
              table: daily_summary
        - user_id: analyst-01
          read:
            - schema: private
              table: customer_rollup
              columns: [customer_id, display_name]
          metadata:
            - schema: private
              table: customer_rollup
              columns: [customer_id, display_name]
~~~

Each scope has `catalog`, `schema`, and `table` components. A component equal to `"*"` matches any value at that level. Omitted components match only an omitted component; use `"*"` when the grant should span catalogs or schemas. Table names and scope values are compared exactly.

A scope may also include `columns`, an exact-name allowlist. Omit `columns` to keep the existing table-wide behavior. When provided, only listed columns can be referenced by SQL or exposed by metadata under that scope. An explicit empty list denies every column. If multiple matching scopes apply, their column grants are combined; a matching scope with `columns` omitted grants all columns. Column names are compared exactly, including case.
Column rules apply to top-level physical columns. Fields inside a JSON or structured column follow the parent column permission and are not independently allowlisted.

`read` and `metadata` are independent permissions:

- `read` is required for SQL validation, query execution, and every pagination or streaming continuation.
- `metadata` is required for MCP `list_tables` and `describe_table`. A metadata grant does not allow reading rows, and a read grant does not reveal table names or columns.
- `columns` inside a `read` scope is checked for every resolved column used by the query, including projections, predicates, joins, grouping, ordering, and expressions. The same read policy is rechecked for query execution and page/stream continuations.
- `columns` inside a `metadata` scope filters `describe_table`; hidden names are also removed from primary-key and index column lists; index names are withheld because they are arbitrary and may embed hidden names. Foreign keys and arbitrary table properties are omitted when column filtering applies because they may reveal hidden column names or remote schema details.

A data source with no policy, or a table that matches no caller rule, is denied while authorization is enabled. A request referencing multiple tables must be authorized for every physical table.

## Gateway row rules for PostgreSQL and MySQL

Use a registered read-only source with a trusted schema. The gateway can
apply a common policy to PostgreSQL and MySQL without a separate database
login for each user. Database privileges and native row security continue to
apply. Anyone who can query the database directly is outside the gateway
boundary. Restrict source credentials, source administration and network
access accordingly.

~~~yaml
table_authorization:
  enabled: true
  data_sources:
    registered-source-id:
      row_rules:
        - tenant_id: tenant-a
          user_id: agent-a
          read:
            - schema: sales
              table: orders
              columns: [id, status]
          metadata:
            - schema: sales
              table: orders
              columns: [id, status]
          filters:
            - {column: tenant_key, from: tenant_id}
            - {column: owner_key, from: user_id}
            - {column: region, from: fixed, value: east}
~~~

- Each rule requires an exact tenant and subject, one schema and table, an
  explicit read column list and 1–8 equalities combined with AND. Metadata
  is optional and limited to the same table. A given tenant, user and table
  can appear only once. Use lowercase ASCII identifiers up to 63 bytes,
  starting with a letter or underscore. Catalog names and wildcards are
  unsupported. Use text keys with consistent encoding and normalized values.
- The authenticated subject and tenant must match the rule. The gateway
  binds those matched values or a configured fixed string as driver
  parameters. Guest SQL cannot supply the policy values. A fixed value is
  visible to policy administrators and retained in versions. Avoid secrets.
  The database account must be able to read the filter columns. The Agent
  does not need to see them or be able to select them.
- Use a dedicated source policy. Do not mix `row_rules` with `rules` or
  administrator override on that source. Older readers see no ordinary
  grant. Upgrade all gateways and the pinned SQLGlot script together before
  enabling row rules. Managed validation checks the registered type and
  tenant for new grants. It does not inspect the actual database schema or
  prove that the chosen field represents the intended business boundary.
- After ordinary source, table and column checks, the gateway builds a new
  statement from a restricted AST plan. It supports one table, explicit
  columns or a single `COUNT(column)`, optional equality predicates on
  readable columns with positional parameters joined by AND, and one
  column for sorting non-aggregate queries. Use `$1`, `$2` in PostgreSQL
  and `?` in MySQL. Use request batch size for paging. Unsupported source
  types, missing plans, literals in WHERE, joins, nested statements, CTEs,
  SELECT *, SQL LIMIT and set operations fail closed for row-protected reads.
- The same filtered statement and arguments drive result counts, pages
  and streams. Changes to row grants on that source invalidate existing
  continuations after policy propagation, including unaffected users on
  that source. A request already started can finish with its pinned policy.
  A new request is required to observe a changed policy.
- With visible and readable columns, MCP `describe_table` includes
  `row_filter_enforced: true` for gateway row rules. This is a capability
  hint for the current caller. Only authorized metadata is returned.
  A missing hint says nothing about independent database-native security.

See the [two-connector acceptance run](../../examples/enterprise-row-security/README.md#gateway-filters-on-a-shared-source)
for the test data, expected IDs and scope-change checks.

## SQL resolution

Queries are parsed using the target data-source dialect. Physical tables inside joins, nested queries, and CTE definitions are checked; CTE names and derived-table aliases are not treated as separate physical tables. If SQL contains a table-valued function or a source the parser cannot resolve, the request is denied. For a table with a column allowlist, the analyzer also fails closed on `SELECT *` (including `COUNT(*)`), CTE or derived-table column lineage, unqualified columns across multiple sources, `JOIN ... USING`, `NATURAL JOIN`, and any column reference it cannot map to a physical table. Qualify join columns with table aliases and select explicit columns to keep the mapping unambiguous. These restrictions apply only when the resolved table has a column allowlist; table-only scopes retain their prior behavior.

Unqualified table names are resolved from `DataSource.Config.Schema`. Trino, Presto, and OpenLooKeng also use `DataSource.Config.Database` as the default catalog; MySQL-family connections use their configured database as the default schema. If the default cannot be determined, a grant with an explicit schema does not match an unqualified reference. Use a schema wildcard only when the grant is intended to cover any schema.

Table authorization requires the configured SQLGlot AST analyzer. If table authorization is enabled and AST analysis is unavailable, query requests fail closed.

## Metadata behavior

`list_tables` filters table identities before serializing its response. `describe_table` checks metadata permission before reading columns, indexes, or keys, then removes columns outside the configured allowlist. Pass the optional `schema` argument when the same table name exists in multiple schemas. An unqualified ambiguous table name is rejected. Column denials and unresolved column-policy denials are written to structured application logs with caller and table context; raw SQL and result values are not logged by this policy check.

### Selecting columns in an Agent

When table authorization is enabled, MCP `describe_table` also returns
`readable_columns` at the top level. The list follows schema order and
contains the intersection of visible metadata and the caller's current
read grants. A read permission alone cannot reveal a hidden name. If the
caller can inspect a table but cannot read any visible columns, the value
is `[]`. The field is absent on older servers and when policy is disabled.
Absence confers no rights.

Select explicit names from this list. Do not infer row scope, wildcard
access or future permission from a description. The gateway rechecks SQL
and continuations independently. For a working example with distinct
PostgreSQL logins see the [isolated order fixture](../../examples/enterprise-row-security/README.md).

## Versioned policy updates

The first enabled startup seeds revision 1 from `table_authorization` in the shared metadata database. The database head becomes authoritative after that point; YAML is bootstrap configuration and cannot disable or replace an existing managed policy. This uses the metadata database already required by the service and adds no mandatory runtime service. Keep every owner pointed at the same transactional metadata database, not an asynchronously lagging read replica.

Administrators can inspect and preflight policy changes before publishing:

- REST: `GET /internal/table-policy`, `GET /internal/table-policy/versions/{revision}`, `GET /internal/table-policy/publications`, and `POST /internal/table-policy/validate`. Publication history accepts an optional integer `limit` from 1 through 100 and returns up to 50 records by default. An invalid limit returns HTTP 400.
- REST publication: `POST /internal/table-policy/publish` with `expectedRevision` and a complete `policy` object.
- Remote MCP: `get_table_policy`, `validate_table_policy`, `publish_table_policy`, and `list_table_policy_publications`. These tools are registered only while managed table authorization is active.

All endpoints and tools require the administrator role. Publication uses compare-and-swap: a stale `expectedRevision` conflicts instead of overwriting a newer policy. Invalid policies leave the active revision unchanged. Successful publication stores the immutable version, advances the head, and writes the publisher/outcome record in one metadata transaction. If that record cannot be committed, the policy is not activated and the API reports that audit was not recorded. Historical versions are read-only; rollback republishes a prior configuration as a new, higher revision.

Each REST request and MCP tool call pins one immutable policy snapshot. New requests and every query continuation recheck the active policy; a continuation denied after revocation is retired. An already-running request may finish using the snapshot it pinned at its boundary.

Healthy replicas poll every 250 ms. The declared revocation propagation window is at most 3 seconds. Owners expose the dynamic table-policy revision and freshness at `/internal/replica`, separately from the static routing/authentication `policyRevision`. A replica that has not successfully synchronized for 3 seconds fails closed for table queries and table metadata, including continuations. Keep routes closed until all serving owners report the intended fresh revision. The reference two-replica acceptance verifies this contract.

The publication history is transactional with policy activation. General access-audit write failures retain the existing behavior documented in [Access audit events](audit-events.md); this feature does not promise that every access event is durably stored.

The `admin_override` option is off unless explicitly enabled. When enabled, administrator table access is still logged with the caller, data source, permission, and a bounded list of table names.

MCP over stdio uses the trusted local system caller with the administrator role. If `admin_override` is enabled for a source, local stdio requests bypass its table rules. Remote MCP requests use their authenticated caller identity.
