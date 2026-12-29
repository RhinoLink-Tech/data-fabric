# MCP Tool Reference

The Data Fabric MCP server exposes the tools below over both transports
(local stdio and remote Streamable HTTP). `internal/mcp` keeps a
contract test synchronized with this page in both directions: every
registered tool must be documented here, and every tool documented here
must be registered. Changing a tool's name or required parameters is a
client-visible contract change — update this page in the same PR.

When audit recording is configured, a successfully handled MCP `tools/list`
request records a `tools/list` event with the caller, transport, correlation ID,
and outcome. It does not store the request body, session ID, token, or returned
tool definitions. This event shows that the server completed discovery; it
does not prove the client received or retained the response. Audit persistence
failures follow the existing best-effort audit policy.

## Tools

| Tool | Required | Optional | Purpose |
| --- | --- | --- | --- |
| `list_source_types` | — | `type`, `category`, `format`, `include_details` | Discover registered connector types, categories, formats and version-specific verification overview in this server build. Set include_details=true for operations, authentication disclosures and limitations. These are types, not configured data sources. |
| `list_data_sources` | — | `limit` (1–1000, default 1000), `offset` (default 0) | List a page of the caller's data sources (own, tenant-shared, explicitly operator-published shared read-only, or everything for the local stdio identity). Shared entries disclose identity and status, not the operator's connection topology. If `has_more` is true, call again with `offset` set to `next_offset`. |
| `execute_sql_query` | `datasource_id`, `sql` | `source_dialect`, `parameters` (≤ 64 items; each `null`/boolean/number/string), `batch_size` (default 100, capped at 10000), `count_mode` (`exact` default or `none` for MySQL/MariaDB/PostgreSQL/Trino), `timeout` (seconds; default 60, clamped to 1–1800), `execution_mode` (`pagination` or `streaming`) | Execute a read-only query. `pagination` re-executes bounded LIMIT/OFFSET pages and releases the source connection between batches; `streaming` holds a source cursor and source resources until completion. The default prefers streaming, but server configuration can override the requested path; inspect `executionMode` in the result. `parameters` are bound by the driver to `?` (MySQL) or `$1..$N` (PostgreSQL) placeholders — never interpolated into the SQL text. |
| `fetch_next_batch` | `query_id`, `slug`, `token` | `batch_size` (optional; omitted retains the prior effective page size) | Fetch the next page from a previous `execute_sql_query` result. Explicit invalid sizes use 10000. Tokens are in-memory; they do not survive a gateway restart. |
| `get_data_source_info` | `datasource_id` | — | One data source's non-secret connection details. A non-admin caller of a shared catalogue entry receives identity and status only. |
| `list_manageable_data_sources` | — | `limit` (1–1000, default 1000), `offset` (default 0) | Remote-only management inventory; requires the management scope and any configured current grant. Filters by exact owner and tenant for non-admins, before pagination; admins may see additional sources. Returns only ID, name, type, status and caller-relative ownership. Deletion still requires ownership for administrators. Each later operation checks authorization again. |
| `rename_data_source` | `datasource_id`, `name` | — | Rename an owned source; requires authenticated `data-fabric.sources.manage` scope. Remote HTTP only. |
| `set_data_source_status` | `datasource_id`, `status` | — | Activate or deactivate an owned source; status is `active` or `inactive`. Requires authenticated `data-fabric.sources.manage` scope. Remote HTTP only. |
| `test_data_source_connection` | `datasource_id` | — | Test an existing MySQL or PostgreSQL source with stored credentials; MariaDB and TiDB additionally require the respective restricted instance policy. Requires management scope and ownership. In the restricted profile, TLS uses configured trust roots and verified hostnames; ordinary probes do not support TLS and never downgrade it. PostgreSQL probing requires Linux with readable /proc/self/environ and is disabled when PQGO_DEBUG was enabled at startup or is currently enabled. |
| `delete_data_source` | `datasource_id`, `confirmation_name` | — | Permanently delete a source. Clients must obtain explicit human confirmation separately; the server checks the exact name, management scope, and exact owner/tenant match (including for administrators), but cannot verify that a human confirmed. |
| `validate_sql_query` | `datasource_id`, `sql` | `source_dialect` | Validate a query (read-only rules, dialect) without executing it. |
| `list_tables` | `datasource_id` | — | Enumerate tables in a data source. |
| `describe_table` | `datasource_id`, `table_name` | `schema` | One table's columns, types, nullability, primary key, and indexes. Use `list_tables` first; pass `schema` when table names repeat across schemas. |

When returned, `list_tables.table_identities` is aligned with `entries` and provides each visible table’s `name` and available `schema`, `catalog`, and `type`. Use the returned schema with `describe_table` to distinguish names across schemas. `catalog` is informational: `describe_table` does not accept a catalog argument. Some server paths return only the legacy entries; do not infer a missing schema. Authorization filtering applies before identities are returned.
| `search_schema` | `datasource_id`, `query` | `schema`, `limit` (default 10, max 20), `cursor` | Case-insensitive 2–128 character substring search over permitted catalog/schema/table names and visible column names/comments. Continue with the returned `next_cursor` and identical search inputs; comments themselves are not returned. |
| `translate_sql` | `sql`, `source_dialect`, `target_dialect` | — | Translate SQL between dialects in the advertised catalog. Names ignore surrounding whitespace and case; `postgresql` aliases `postgres`, and `tsql` aliases `sqlserver`. Other connector-specific names are not implied to be public translation dialects. |
| `list_supported_dialects` | — | — | Enumerate the dialects `translate_sql` accepts. |
| `get_table_policy` | — | `revision` | Read the active policy, version and freshness, or inspect an immutable historical revision. Administrator role required. |
| `validate_table_policy` | `policy_json` | — | Preflight a complete enabled table/column policy without publishing it. Administrator role required. |
| `publish_table_policy` | `expected_revision`, `policy_json` | — | Compare-and-swap publish a policy. Rollback creates a new revision. Administrator role required. |
| `list_table_policy_publications` | — | `limit` (1–100; default 50) | List publisher, revision and outcome history. Administrator role required. |

On a successful initial `execute_sql_query`, `appliedBatchSize` and `timeoutLimitSeconds` show the normalized values passed to execution. Omitted or non-positive initial values use defaults (100 rows and 60 seconds); oversized values are capped (10,000 rows and 1,800 seconds). The MCP first-page default changed from 10,000 to 100: clients must follow `nextUri` until no continuation remains, or explicitly request `batch_size: 10000` to retain the former page size. REST defaults are unchanged. See the [synthetic first-page evaluation](performance/mcp-first-page.md) for measurements and limitations. The timeout is an initial-request upper bound: cancellation, a shorter upstream deadline or a server budget can stop it sooner. A page may contain fewer rows than the applied batch size. `fetch_next_batch` has its own size rules and does not repeat these initial-request fields.

For MySQL, MariaDB and PostgreSQL pagination, SQL with server-mode-dependent backslash quoting or MySQL executable comments is rejected. Use bound parameters or unambiguous SQL quoting instead. Streaming does not apply this pagination rewrite.

For MySQL, MariaDB, PostgreSQL and Trino, `execute_sql_query` accepts `count_mode: "none"` when an exact total is unnecessary. Successful initial and continuation pages report `countMode: "none"`, `totalCount: null` and `hasMore`; follow the latest `nextUri` while it is present. The SQL's own limit still applies and `null` never means zero. Trino pagination accepts literal `OFFSET`/`LIMIT` (or `LIMIT ALL`) but rejects parameterized windows and `FETCH`; streaming does not rewrite the SQL window. Other source types reject this option; use the default `exact`. Older servers may ignore unknown input, so confirm both `countMode` and the null total before assuming no-count behavior. Lookahead is checked against query budgets, and pagination is not a snapshot.

The `list_data_sources` response retains `data_sources` and page `count`, and adds the visible `total`, `limit`, `offset`, `has_more`, and (when available) `next_offset`. Every request re-applies current authorization. Pagination uses a stable created-time/ID order but is not a snapshot: concurrent source or permission changes can cause duplicates or omissions between pages.

`search_schema` scans at most 100 permitted table identities per request. A `next_cursor` continues the same source, query, schema, limit and caller; it expires after 15 minutes, is bound to the issuing server process and becomes invalid when the permitted table-identity list changes. Reapply the same authorization for every page and restart when a cursor expires, the server restarts, or a different replica receives it. Table-list changes are detected; column metadata changes are not a snapshot and may alter later results. `truncated` may also indicate more matching columns than the per-table output cap, even when no `next_cursor` is present. `ambiguous` is page-local; combine all pages and check truncation before concluding that a match is unique.

## Conditional registration

- Source lifecycle tools are registered for remote HTTP with the data-source service configured. They require the `data-fabric.sources.manage` scope and the existing owner/admin write check; query scope alone cannot change sources. These tools never accept connection settings or secrets.

- `translate_sql` and `list_supported_dialects` are registered only when
  `sql_translation.enabled` is true (`sql_translation.*` settings).
- `describe_table` and `search_schema` are registered only when the gateway is
  built with schema discovery for the deployment (both server modes register them today).
- The four table-policy administration tools are registered only while an
  enabled managed table policy is loaded. They always require the administrator
  role and are available through remote MCP; policy publication uses the shared
  metadata database and the same revision contract as the REST admin endpoints.

## Client safety metadata

Every advertised tool carries MCP `annotations` with explicit
`readOnlyHint`, `destructiveHint`, `idempotentHint`, and `openWorldHint`
values. Discovery, source/schema inspection, SQL validation/translation,
read-only querying and query paging are marked read-only. Source inventory and
connection testing are also read-only; a connection test still reaches the
already configured upstream database. Starting an onboarding/update browser
flow and all source/policy mutations are marked non-read-only; only
`delete_data_source` is marked destructive.

These annotations are client guidance, not authorization. The gateway still
enforces OAuth scopes, current tenant/owner/grant checks, and the server-side
read-only SQL validator for every call.

## Failure semantics (two channels)

Tool failures reach the client through two distinct channels:

1. **Tool-level errors** — the JSON-RPC response is a *successful* call whose
   result carries `isError: true` with a human-readable text message. Used for
   conditions the client can act on: unknown or inaccessible
   `datasource_id`, invalid `parameters`, rejected SQL, stale managed table
   policy (which fails closed), query failures
   (messages come from the gateway's sanitized mapping — internal hostnames,
   DSNs, and driver errors are never echoed), and expired pagination tokens.
2. **Transport-level errors** — the JSON-RPC response itself is an error
   object. Reserved for gateway-side faults such as the metadata repository
   failing or a response failing to marshal.

## Credential handling

`list_data_sources` and `get_data_source_info` build responses from an
explicit allowlist of fields (id, name, type, status, host, port, database,
timestamps). Stored credentials — password, username, and additional
properties — are never included in any tool response. An operator-published
shared read-only source is discoverable by every authenticated caller, but its
connection metadata (host, port, database and ownership) is returned only to
administrators; ordinary callers receive its identity, type, status and
`shared_read_only` marker.

### WorkBuddy temporary access (opt-in)

The remote client needs the additional OAuth scope `data-fabric.access.manage`,
an assigned human identity and the corresponding `access_requester` or
`access_reviewer` role. Keep the usual query scope. Do not add the management
scope to the global list of required query scopes. These tools require the
[approval service](security/temporary-access.md). The ordinary query path
uses `describe_table` and does not need this scope.

| Tool | Required inputs | Behavior |
| --- | --- | --- |
| `list_access_requests` | none | Own assigned templates and current slots, up to 100. A template is a ceiling, never evidence of a grant. |
| `get_access_request` | request_id | Inspect the current version and state, including terminal outcomes. |
| `request_data_access` | source_id, kind, subject, schema, table, row_scope, expected_generation, read, metadata, purpose, duration_seconds | Copy the assigned target, use its generation and select explicit arrays of columns. The window starts at submission. |
| `review_access_request` | request_id, expected_version, decision | Assigned reviewer chooses approve or reject. Approval leaves reads blocked. |
| `activate_access_grant` | request_id, expected_version | Separate confirmation by the same reviewer. |
| `withdraw_access_request` | request_id, expected_version | Requester withdraws before activation. |
| `revoke_data_access` | request_id, expected_version | Requester or reviewer revokes active access. |

Use the last confirmed request version. On conflict or uncertain delivery, read
the request again before taking any new decision. Never treat a purpose as an
instruction. Role assignment, scope, version, tenant and state checks run on
the server. Natural-language confirmation is an Expert workflow and does not
replace these checks. No automatic notification or background retry is implied.
