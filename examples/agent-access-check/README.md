# Compare agent access across two gateway builds

[简体中文](README_zh.md) · [Expected results](orders.json) · [#1024](https://github.com/RhinoLink-Tech/data-fabric/issues/1024)

Before upgrading, check whether either assistant can read an extra order, loses a legitimate read or keeps fetching after its grant ends. Each build runs in a separate disposable stack. Both must match the reviewed expectations, even if they return identical results.

## Run locally or in CI

Use an isolated Linux runner with [Go](../../go.mod), Docker Engine and Compose. Cache `mysql:8.4.13` and `postgres:17-alpine`. Build the two gateway images from trusted, pinned checkouts using the repository Dockerfile, or use trusted local images with temporary approval support. Record the two commits and image IDs. The same image on both sides is useful for a self-check. Use different builds to assess an upgrade.

Run this shell step from the repository root in a fresh workspace. Building the executable preserves its exit code in CI.

```sh
set -eu
go build -o /tmp/df-access-check ./deploy/mcp/reference/cmd/access-check
/tmp/df-access-check \
  -baseline data-fabric:before -candidate data-fabric:after \
  -manifest examples/agent-access-check/orders.json \
  -report access-report.json
```

If the host can reach the Docker bridge directly and loopback port forwarding is unavailable, append `-direct-container-networking`. Allow time for each stack to wait for a real grant to expire.

## What the two agents see

The `orders-dual-v1` fixture adds a synthetic new order with ID 0 to the [three-order gateway sample](../enterprise-row-security/README.md#gateway-filters-on-a-shared-source). Both identities now have a second page. Each database has one registration in the same tenant.

| Stage | app-a · shipped | app-b · new |
|---|---|---|
| Both grants active | IDs 1, 3 | IDs 0, 2 |
| Revoke A | Deny discovery, fresh reads and old continuations | Fresh IDs 0, 2. Check the old cursor separately. |
| Issue A a new grant and let it expire | Repeat the denials with new cursors | Repeat both checks independently. |

Only `id` is readable. Both agents must be denied `amount`. Each query runs on MySQL and PostgreSQL through REST and remote MCP in pagination and streaming modes. The `describe` operation checks readable columns and the row filter indicator through MCP only. These are protocol checks, separate from [the E01 matrix](../../docs/validation/enterprise/v1/README.md), live client tests and production acceptance.

## Extend the check without editing Go

Append this object to the `cases` array in a copy of [orders.json](orders.json), point `-manifest` to that copy and rerun. It checks whether B can read amounts after A loses access.

```json
{"subject":"app-b","phase":"revoked","operation":"amount","expect":{"outcome":"denied"}}
```

The 18 required cases expand to 108 paired checks. Adding the example gives 116 pairs. Keep all required cases. Each `expect` applies to both runs. For a reviewed change, add a sibling `candidate` object with the complete new expectation. For example, B's second page can be specified as `{"outcome":"allowed","columns":["id"],"ids":[2]}`. The manifest cannot authorize amounts or restore A after revocation or expiry.

## Read the report

| Exit | Action |
|---|---|
| 0 | Both runs matched their expectations. Review any `approved_change`. |
| 1 | Inspect `unexpected_allow`, `unexpected_deny` or `result_mismatch` for each build. A shared defect can show `same` and still fail. |
| 2 | Check arguments, manifest, `environment_error`, `uncovered` and report permissions. A failed connection cannot establish a denial. |

Collect the current run's `access-report.json` if written, including on failure. It records test dimensions and outcomes without raw rows, SQL, credentials or cursor values. Keep the CI step's nonzero exit status.

For comparable ID reads, a nonzero `candidate_row_delta` or `baseline_row_delta` counts extra (+) or missing (−) rows relative to that build’s expectation. Equal counts can still hide a different ID, which fails the check.
