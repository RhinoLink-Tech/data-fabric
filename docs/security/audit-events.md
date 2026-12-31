# Access audit events

Data Fabric stores structured access events in its metadata database for REST
API requests and MCP tool calls. Remote MCP authentication failures are logged
without retaining bearer tokens. Events include the verified actor and tenant
when available, transport, operation, data-source ID, decision, reason code,
HTTP status when applicable, duration, returned row count, timestamp, and
correlation ID. Table names are recorded when explicit in the request or
resolved by the table-policy analyzer. When managed table authorization is
active, events include the policy revision pinned to that request. Column
identifiers are not currently produced by that analyzer. Policy publication
outcomes are stored separately in the metadata database transaction that
activates a revision; failure to write that record prevents activation.

Query text, bind values, credentials, result rows, and model reasoning are not
stored. SQL is represented by an HMAC-SHA-256 fingerprint derived from the
configured JWT signing secret when one is configured. For local MCP stdio
deployments without a JWT secret, the process creates an ephemeral key, so
fingerprints are not comparable across restarts. HMAC prevents the audit table
alone from serving as a dictionary for common SQL statements. Keep the signing
secret stable when comparing fingerprints across restarts; rotating it
intentionally changes the fingerprint namespace.

## Configuration

```yaml
audit:
  enabled: true
  retention_days: 90
```

The default retention is 90 days. Expired events are pruned at startup and
daily. Release mode requires auditing to remain enabled. Audit write failures
are reported to the service log and counted by the bounded
`data_fabric_audit_persist_failures_total` Prometheus metric when a recorder is
configured; they do not change a completed query's result. See the
[observability guide](../observability.md#audit-persistence-failures) for alert
and recovery steps. Failed events are not automatically replayed, so an outage
can leave a permanent audit gap even when the query itself succeeded. Public
acceptance case A27 injects this failure only in the disposable synthetic
reference stack, checks the bounded failure counter, restores the metadata
database, and verifies a later correlated audit event.

## Review write gaps

When access auditing is enabled, open **权限管理 → 审计写入缺口 → 查看缺口**
in the embedded console, or call the endpoint below. Both require a verified
global `admin` role even when general management authentication is off.
An application, approver or tenant auditor role alone grants no access.
The endpoint accepts no filters and returns up to 50 summaries ordered by
most recent failure. Responses carry `Cache-Control: no-store`.

```http
GET /api/v1/audit/gaps
Authorization: Bearer <admin-token>
```

Example of the `data` field after one writer resumed inserting events:

```json
{
  "gaps": [
    {
      "transport": "mcp-http",
      "failedWrites": 2,
      "firstFailureAt": "2026-12-01T08:15:00Z",
      "lastFailureAt": "2026-12-01T08:15:04Z",
      "recoveredAt": "2026-12-01T08:16:10Z"
    }
  ],
  "truncated": false,
  "retentionDays": 90
}
```

- Times are UTC observations of failed access-event writes. One MCP request
  can produce several events. Counts cannot identify affected people, rows,
  requests or tenants. A timed-out insert may have committed.
- A later successful event from the same process and transport sets
  `recoveredAt`. This can include the audit event for a management read.
  A null value means recovery was not observed, including when a writer
  exited. A restart or another replica's success cannot close the old gap.
- The window can include intermittent successes. Writers keep at most one
  pending summary per transport (`rest`, `mcp-http`, `mcp-stdio`, `other`).
  A failure before the previous recovery is saved extends the same window.
  Once recovery is saved, the next failure starts a new window.
- `truncated` only describes the response limit. An empty list cannot prove
  completeness. A 503 means the history could not be read. Check each
  replica's failure counter and service logs in either case.

With auditing enabled, startup creates the additive `audit_write_gaps` table
in the metadata database. Include it in backups and retain it across rollback.
Summaries contain an internal ID, the transport, count and times only.
The server applies the event retention period to the last failure and
prunes expired summaries at startup and daily. The table shares the metadata
database's trust boundary. An administrator of that database can edit it.

Each REST or MCP server tries to persist changed summaries every five seconds
and on graceful shutdown. Only summaries are retried. A reader sees durable
summaries from all writers sharing the database and local pending changes.
A process crash or prolonged metadata outage can lose unsaved observations.
Older releases do not emit summaries. This view covers the gateway's access
recorder, including rejected and discarded async events. Policy publication
and approval transactions keep their own rollback rules.

## Review events

Only callers with the `admin` role may list events, even when
`security.enable_auth` is disabled for the management API:

```http
GET /api/v1/audit/events?limit=100&offset=0&decision=deny
Authorization: Bearer <admin-token>
```

Available filters are `actor_id`, `tenant_id`, `transport`, `operation`,
`data_source_id`, `decision` (`allow`, `deny`, or `error`), `correlation_id`,
`from`, and `to`.
Time filters use RFC 3339. The endpoint returns at most 500 records per page,
ordered newest first. `queryFingerprint` is a correlation value, not executable
SQL and not a substitute for database-native query logs.
