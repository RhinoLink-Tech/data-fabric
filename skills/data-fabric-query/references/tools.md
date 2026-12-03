# Connected tool contracts

These are the current Data Fabric MCP tool names and payloads. A client may
namespace or adapt them: discover its advertised tools and input schemas, then
map the capabilities below to those tools. Do not invent a missing tool or
assume that installing this skill connects a server.

## Discover and inspect

| Capability / tool | Arguments | Successful payload |
| --- | --- | --- |
| `list_source_types` | Optional exact `type`, `category`, `format` and boolean `include_details` | Registered types and verification overview; set include_details=true for operations, authentication and limitations. Not configured sources. |
| `list_data_sources` | `limit`, `offset` optional | `{"data_sources":[{"id":"…","name":"…","type":"…","status":"active"}],"count":1}` |
| `get_data_source_info` | `datasource_id` | One source object, including `id`, `name`, `type`, `status`, and non-secret connection metadata. |
| `list_tables` | `datasource_id` | Table names are in `entries`, aligned with `columns`. When present, `table_identities` aligns with `entries` and supplies each visible name and available schema, catalog and type. |
| `describe_table` | `datasource_id`, `table_name`; optional `schema` | `{"datasource_id":"…","table":{"name":"…","schema":"…","columns":[{"name":"…","type":"…","nullable":true}]}}` |

Use source IDs returned by discovery. `data_sources` can be `null` when
`count` is zero; treat this as an empty list. Only sources visible to the
current caller are returned. Connection credentials are not returned by these
tools, and this skill contains none.

When `owned_by_caller` is present, it indicates whether the source's owner and
tenant exactly match the current caller. `false` can mean a source is shared
with the caller. Ownership alone does not grant management permission: scope,
current grants and operation-specific authorization are checked by the server.
Older servers and calls without an identifiable caller may omit this field;
do not infer ownership or permission from its absence.

Table metadata may also include `primaryKey`, `indexes`, `foreignKeys`, and
table `properties`. Enumerate tables before describing a selected table.
Supply a discovered schema when the same table name occurs in multiple
schemas; do not guess one. Check that the returned `table.schema` confirms
the intended schema; if ambiguity remains or the schema does not match,
report the metadata limitation rather than assuming it was resolved.
Table discovery itself can be batched: check its
`nextUri` before claiming the list is complete.

## Manage an existing source

These tools are conditional: discover them on the connected remote server and
check its advertised schema. They require the `data-fabric.sources.manage`
scope and source ownership or administrator permission. Deletion additionally
requires exact ownership and tenant match even for administrators. Confirm the intended
source and operation with the user before making changes.

| Tool | Arguments | Result |
| --- | --- | --- |
| `list_manageable_data_sources` | Optional `limit`, `offset` | A page of management-eligible source IDs, names, types, statuses and `owned_by_caller`. Follow `next_offset` while `has_more` is true. |
| `rename_data_source` | `datasource_id`, `name` | Source ID, name and status. |
| `set_data_source_status` | `datasource_id`, `status` (`active` or `inactive`) | Source ID and resulting status. |
| `test_data_source_connection` | `datasource_id` | Source ID and connection success; MySQL/PostgreSQL and opt-in restricted MariaDB only. Ordinary deployments reject TLS connection tests; a service with the restricted onboarding policy supports verified TLS. PostgreSQL connection testing is disabled when protocol debugging is enabled. |
| `delete_data_source` | `datasource_id`, `confirmation_name` | Source ID and deletion result; exact name required. |

The management inventory requires the management scope and any configured
current grant. Non-admins see only their exact owner-and-tenant matches; admins
may see more, but deletion still requires ownership. Its result is a point in
time, not a guarantee that a later mutation will succeed. Older servers may
not advertise this tool: do not infer management permission from a visible
source or from `owned_by_caller`. These existing-source tools do not create
sources or change connection settings. Delete is permanent; the client must
obtain explicit human confirmation of the source name and ID independently. The
server's name check cannot establish that a person confirmed.

## Add a source through the separately authenticated browser

These tools must be enabled and advertised by the connected service.
Discover both and their advertised schemas before use. Their presence alone is
not proof that the WorkBuddy client, deployment and identity are configured.

| Tool | Arguments | Result |
| --- | --- | --- |
| `begin_data_source_onboarding` | None | `flow_id`, `url`, `message`; the URL requires separate browser authentication and is not itself an access grant. |
| `get_data_source_onboarding_status` | `flow_id` from begin | `status` is `pending`, or `completed` with `datasource_id`. Errors are not completion. |

A verified HTTP/OIDC identity, management scope and matching server-side grant
are required. The browser user must authenticate as the same issuer, subject
and tenant as the MCP user. Direct them to the exact returned URL and have them
enter the connection details and secret only in the authenticated browser;
never put credentials in chat or MCP arguments. Check status after the user
reports completion, not by repeated polling. Pending means creation is not
complete. On expiration start a fresh flow if requested; on unavailable or
permission errors ask the administrator to check configuration and grants.

The opt-in secure setup workflow defaults to MySQL/PostgreSQL and restricts
IPv4 destinations and ports. Newer source builds can separately enable
experimental MariaDB, openGauss and TiDB candidates; openGauss and TiDB require verified TLS
and their drivers are not in the experimental Core build. The actual wizard policy, available
driver, permissions and deployed version determine which types can be used.
If either tool is unavailable, direct the user to an administrator or supported
management UI; do not invent an operation or claim completion.

## Update source connection settings when enabled

| Tool | Arguments | Result |
| --- | --- | --- |
| `begin_data_source_update` | `datasource_id` | `flow_id`, `url`, and source ID; browser login and current management authorization remain required. |
| `get_data_source_update_status` | `flow_id`, `datasource_id` | `pending` or `completed`; do not infer success from an error. |

Only use if both tools are advertised. Credentials are entered in the
separately authenticated browser, never chat. Respect the server's permitted
source types and network policy. In-flight queries can continue and connection
changes are not a claim of immediate cross-instance revocation.

## Validate and execute

| Tool | Required arguments | Optional arguments |
| --- | --- | --- |
| `validate_sql_query` | `datasource_id`, `sql` | `source_dialect` |
| `execute_sql_query` | `datasource_id`, `sql` | `source_dialect`, `parameters`, `batch_size`, `timeout` |
| `fetch_next_batch` | `query_id`, `slug`, `token` | `batch_size` |

Validation returns either `{"valid":true,"sql":"…"}` or
`{"valid":false,"error":"…"}`. **A rejected validation can have
`isError` absent or false**: inspect `valid` inside the JSON payload and do not
execute when it is false. Validation does not execute the query and does not
establish that every connector can run or count it successfully.

For execution, explicitly send a modest `batch_size` appropriate to the task;
the accepted positive range is 1–10000, with a default of 10000. `timeout` is
in seconds, accepts 1–1800, and defaults to 60. The fetch tool also defaults to
10000 rows per page and has no configurable `timeout` argument.

`parameters` is an ordered array of at most 64 JSON scalars: null, boolean,
number, or string. Objects and nested arrays are unsupported. Use the driver's
supported placeholders instead of inserting values into SQL text. The
validation tool does not accept a `parameters` argument. When using
`source_dialect`, keep it consistent between validation and execution; the
gateway performs translation, so do not also translate the same SQL twice.

## Read batches and continue only when needed

Successful execution and continuation use this shape:

```json
{
  "queryId": "returned-query-id",
  "slug": "returned-slug",
  "token": "returned-current-token",
  "nextUri": "/api/v1/fetch/...",
  "executionMode": "streaming",
  "columns": [{"name": "label", "type": "string", "nullable": false}],
  "entries": [["example"]],
  "totalCount": 42
}
```

Each row in `entries` is an array whose positions match `columns`. SQL NULL is
JSON `null`; the string `"NULL"` is still text. Binary-typed values are base64
strings; text-typed values, including exact decimal text, remain strings.
Preserve these distinctions when presenting results.

For the next MCP call, map the latest response's **`queryId` to `query_id`**
and pass its `slug` and `token` unchanged, with the same explicit
`batch_size` used for execution. Use the connected continuation tool
rather than making a new HTTP request to `nextUri`. After each successful
page, replace the stored continuation values with those in that response.
Tokens rotate, are single-use, and are tied to the caller and in-memory
session. Do not issue concurrent continuation calls or replay an old token.

An absent or empty `nextUri` means the result is exhausted, even if `token`
is present. A non-empty `nextUri` means more rows are available, not that they
must all be fetched. Stop once the requested information or agreed row budget
is satisfied, and disclose when the answer uses only part of the result.
`totalCount` is supplied by the gateway and may involve an extra backend
count; do not substitute the number of rows fetched for the total.

## Convert SQL without executing it

When advertised, call `list_supported_dialects` with `{}` and use its
`supported_dialects` list to select the exact identifiers. Call `translate_sql`
with `sql`, `source_dialect`, and `target_dialect`; read `translated_sql` from
the returned JSON text. Both tools require a connected, translation-enabled
server. No `datasource_id`, schema discovery, or query execution is needed.
Return the tool's SQL unchanged and report conversion errors. Conversion does
not prove syntax acceptance or semantic equivalence on a target database.

## Capability gaps and failures

When `table_identities` includes a schema, pass it to `describe_table` to select a same-named table. Catalog is informational and is not an argument to `describe_table`. Some responses have only legacy `entries`; do not guess a missing schema.

`describe_table` depends on the server's metadata support. `translate_sql`
and `list_supported_dialects` are optional and only registered when translation
is enabled. If exposed, `translate_sql` requires `sql`, `source_dialect`, and
`target_dialect`; `list_supported_dialects` takes no arguments. Missing
translation tools do not prevent a native-dialect query. Missing required
discovery, metadata, validation, or execution capabilities must be reported;
use a verified equivalent adapter or user-supplied schema where appropriate.

When WorkBuddy or another client reports that the Data Fabric connector needs
authorization, is expired, or is unavailable, no Data Fabric tool result is
available. Stop the requested tool-backed operation and have the user reconnect
the connector through that client's connector-management UI, completing the
provider's browser authorization there. Never request tokens, database
credentials, or an authorization URL in chat. After reconnecting, rediscover
the tools before retrying; do not use a manually inferred SQL rewrite as if it
were the output of `translate_sql`.

MCP success payloads are normally JSON text inside a result's `content` text
blocks; an adapter may expose that JSON directly. Inspect the wrapper before
parsing the payload:

- `isError: true` is a tool failure even when the JSON-RPC call succeeded.
- A JSON-RPC/transport error is not query data. A lost continuation response
  leaves token consumption uncertain, so do not blindly replay it.
- `valid: false` is a validation failure regardless of the wrapper flag.

For invalid SQL or an unsupported dialect/statement, revise a bounded query
using verified metadata and revalidate it. For permission denial or an
inactive/missing source, stop that path and explain the required access or
configuration correction. Do not try another identity or infer hidden source
or table existence from a denial.

For an expired/invalid session, stop pagination and explain that a fresh query
is needed. A restarted query is a new result set; do not merge its pages into
the previous partial result. For timeouts or unavailable engines, report the
failure and any partial-result limits; do not silently retry with a broader
query, larger batch, or longer timeout.

For paginated `list_data_sources` results, if `has_more` is true, call it again with `offset` set to `next_offset`. Older servers may omit these fields. Each page reflects current permissions and is not a snapshot.

For `search_schema`, when `next_cursor` is present, repeat the same source, query, schema and limit with `cursor` set to that value. Cursors are short-lived and process-bound; restart if invalid. A `truncated` response without a cursor can also mean a per-table column cap, so do not claim a unique complete result. Combine all pages before concluding a match is unique. Older servers may not support cursors.

For `execute_sql_query`, newer servers default an omitted or non-positive initial `batch_size` to 100; older servers default to 10000. Check `appliedBatchSize` when present. To request a larger first page, explicitly specify up to 10000. A short initial page is not proof of completeness: follow `nextUri` using the latest query ID, slug and token until no continuation remains, subject to the user’s requested limit.

When the task does not require an exact total and a newer service supports MySQL/MariaDB/PostgreSQL/Trino no-count queries, `count_mode: "none"` avoids a helper count. Verify `countMode: "none"`, `totalCount: null` and the boolean `hasMore` in the response: older servers can ignore the input. Follow the latest `nextUri` as needed and never interpret a null total as zero. Trino pagination only accepts literal `OFFSET`/`LIMIT` or `LIMIT ALL`; unsupported window forms return an error. Other source types can reject the option; retry with exact count only if the user's task and source budget allow it.

For `fetch_next_batch`, omit `batch_size` to retain the previous effective page size on servers that support it; explicitly set a size from 1 to 10000 to change it. Older servers may default an omitted size to 10000.

TiDB onboarding requires an administrator-verified SELECT-only source account; the wizard does not verify all database privileges. Its restricted connection test is available only when TiDB is explicitly enabled.
