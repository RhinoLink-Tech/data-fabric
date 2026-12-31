# One source, two agents, separate access

[简体中文](agent-access-check-zh.md) · [Track the checks](https://github.com/RhinoLink-Tech/data-fabric/issues/1020)

**Can you add an assistant without copying a database password, then withdraw just one assistant's access?** Use two identities in the same tenant and one tenant-owned registration per database. Both ask for the same data. The gateway applies the configured row and column rules.

| Synthetic request | Support assistant A | Intake assistant B |
| --- | --- | --- |
| Show the order IDs in ascending order. | Shipped orders · 1 and 3 | New orders · 2 |
| Include the amount too. | Reject the query | Reject the query |
| Run the ID query again after A loses access. | Deny the new request and the old continuation | Return 2 on a fresh request |

These are client expectations. Check both amount requests manually. The first row uses the [gateway filter fixture](../../examples/enterprise-row-security/README.md#gateway-filters-on-a-shared-source). The last row uses [temporary grants](../security/temporary-access.md) in a separate run. The [quick start](../../README.md#quick-start) checks isolation between tenants. A one-time WorkBuddy query narrows the caller's existing access and leaves grants unchanged.

## Reproduce with synthetic identities

From a clean checkout on an isolated Linux host, use [Go](../../go.mod), Docker Engine, Compose and a reachable Docker bridge. Cache the two database images first. Each Go command starts its own disposable stack with generated credentials. Keep the terminal open through the natural expiry check.

```sh
docker pull mysql:8.4.13
docker pull postgres:17-alpine
docker build -t data-fabric:access-check .
go run ./deploy/mcp/reference/cmd/enterprise-row -image data-fabric:access-check -direct-container-networking
go run ./deploy/mcp/reference/cmd/enterprise-row -image data-fabric:access-check -direct-container-networking -check-approvals
```

1. **Change a row rule.** In the first run, find the MySQL and PostgreSQL gateway checks. Both subjects issue `SELECT id FROM orders ORDER BY id`. After A's filter changes to new orders, fresh A reads return only 2. The separate PostgreSQL native isolation check uses multiple registrations.
2. **Remove access.** In the second run, pending and approved requests cannot read until activated. A can then read ID 1 on a one-row page. For each of revocation and natural expiry, expect eight denied continuations across two databases, REST and remote MCP, pagination and streaming. Check for both `PASS revoked` and `PASS expired`, with A's fresh reads and discovery blocked and B's fresh reads successful.

These are protocol checks. Record the Git revision and image IDs. Use the [supported query shapes](../security/table-level-authorization.md#gateway-row-rules-for-postgresql-and-mysql) when preparing a separate client test.

## Repeat with real clients

Use your own isolated test deployment with the same synthetic orders and grants. Connect [two MCP clients](../mcp-deployment.md) under different identities. Record each client version and compare with REST. Only count a client when you observe the actual call. A client that cannot target the same test environment or pause after page one remains unverified for that check.

1. Ask each assistant which columns it can read. Confirm only `id` is readable. Then use the requests above. Start a fresh ID query with a batch size of one and pause A after the first page.
2. Wait for revocation to take effect. Try A's old continuation and a fresh query. Expect `TABLE_ACCESS_DENIED` on both. Check B's new query separately. Test natural expiry with a new grant. A login failure or network error is inconclusive.
3. Record B's old cursor separately if one exists. A policy change can invalidate other cursors on the same source. An in-flight operation can finish under its [pinned policy](../decisions/adr-004-versioned-table-policy-publication.md).
4. Compare the answer with the [result contract](../query-result-semantics.md). A final page ends this query. A limit still applies, an interrupted read is incomplete, and `totalCount: null` means the total is unknown.

For each setup, record active minutes, waiting time, steps, duplicated credentials and maintainer help separately for A, adding B, changing scope and revoking access. Repeat with your existing roles, views or tools under equivalent restrictions. Mark missing comparisons as unknown. Share only sanitized outcomes in [#1005](https://github.com/RhinoLink-Tech/data-fabric/issues/1005). Keep tokens, connection details, cursors and real records private.
