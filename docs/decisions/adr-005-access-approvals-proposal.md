# ADR-005 Time-limited access approvals for managed sources

| Field | Value |
| --- | --- |
| Status | Proposed for review. The [opt-in gateway preview](../security/temporary-access.md) integrates independent review, activation and lease validation. Distributed publication and recovery remain open. |
| Tracking | [#963](https://github.com/RhinoLink-Tech/data-fabric/issues/963) under [#957](https://github.com/RhinoLink-Tech/data-fabric/issues/957), release checks in [#975](https://github.com/RhinoLink-Tech/data-fabric/issues/975) |
| Prerequisite | [#962](https://github.com/RhinoLink-Tech/data-fabric/issues/962) must establish an independently verifiable row boundary for each supported connector. |
| Baseline | `0a140514b590e02fbe8be77c0844216663a8a07a` |

## Problem and existing boundaries

A reviewer approves an application for the east department of tenant A
until noon. At noon, a second page must be refused even if the
expiry worker stopped, yesterday's policy was republished, or the original
connection is still open. An unrelated member must retain valid access.

The baseline offers three useful mechanisms with different limits.

- [Source access](../../internal/security/datasource_authz.go) checks ownership,
  tenant and administrator privileges. `Caller.Key()` returns a user ID alone.
  A managed approval needs the verified tenant and principal kind as well.
- [Table authorization](../../internal/security/table_authorization.go)
  separates read from metadata. Matching grants combine additively and an
  omitted column list grants every column. There is no expiry or row scope
  on `TableAccessRule`.
- [ADR-004](adr-004-versioned-table-policy-publication.md) and
  [TablePolicyManager.Publish](../../internal/security/table_policy_manager.go)
  commit an immutable version, a shared head and a publication record together.
  Owners pin a snapshot per request. The three-second freshness bound applies
  to that table policy alone. [Saved-query checks](../../internal/service/query_authorization.go)
  reauthorize a continuation, but do not check an approval deadline.

## What can be tested now

The [review store](../../internal/security/approval/store.go) handles
submission, independent review, inspection and withdrawal before publication.
Review stops at `approved_pending_publication`. Only a separate activation
by the bound reviewer, with current execution evidence and an open time
window, can create an eligible lease. A pending approval never permits a read.
The standalone package has no public endpoints. See [lease checks](../../internal/security/approval/lease.go).

On every check, resolve the authenticated beneficiary against the actual
metadata primary. Verify the exact subject, resource and binding generations,
active slot, activation event and database time. Revalidate before releasing
a buffered page. A lease carries its request ID and version for fencing
continuations. A revoked and subsequently reissued grant cannot resume an
old result. An observed expiry is journaled before the slot can be reused.
Keep the enforced deadline distinct from its potentially later observation.
The package relies on the caller to confirm the real execution boundary.
It does not grant authority to an HTTP client to set readiness or versions.
The state machine below describes the proposed full deployment.

The [request types](../../internal/security/approval/request.go) use exact
subject, resource and row-binding IDs. This first implementation accepts
simple ASCII schema, table and column identifiers up to 63 bytes, a named
row binding, separate explicit read and metadata lists, a purpose and UTC
seconds. It excludes SQL predicates and wildcards. A member requests for
themselves. A registered human sponsor submits for an application. A second
authorized person may approve the exact scope or reject it. The request and
its event share a transaction. One open request is allowed per tenant,
subject and source relation. Losing concurrent commands must reload.

The explicit test migration creates `df_access_requests` and
`df_access_review_events`. The application does not run it on startup.
The tests use a synthetic authority resolver and deterministic clock for
boundary cases. A real resolver must use verified request context and lock
the current authority records in the supplied transaction. Identity and
binding versions must change on withdrawal or replacement. The store
rechecks those versions and reads database time. It reports an expired
request at its deadline without a cleanup worker. Resubmission retires the
expired record and logs that transition before opening the replacement.
This checks the request deadline only. Execution-time expiry still needs
independent gateway enforcement.

Run `go test -race ./internal/security/approval` with CGO enabled.
The MySQL test skips unless `DF_APPROVAL_TEST_MYSQL_DSN` points to an
empty, disposable schema. It creates tables and leaves synthetic records
in that schema. Supply the DSN privately and discard the database after
the run. SQLite is a local test backend here. These checks do not establish
support for a managed production deployment.

Before exposing an endpoint, implement and verify the identity resolver,
tenant-scoped request discovery, idempotent operations, publication jobs,
grant invalidation, execution checks and audit linkage described below.

## Proposed first deployment

Use the existing primary transactional MySQL metadata database and one
managed PostgreSQL order relation. Restrict the first implementation to a
verified member or independent application, one registered source and exact
relation, one prevalidated row binding, and explicit read and metadata column
sets. A binding identifies an approved execution identity and row boundary
from #962. Never accept a caller-supplied SQL predicate or filter rows after
retrieval. Other connectors and general policy expressions are outside scope.

Mark the source as approval-required before routing traffic. Every owner must
recognize the designation. Missing configuration, mixed binaries, disabled
authorization or an unavailable grant store must leave that route closed.
Require strict tenant mapping, enabled table authorization, AST validation
and `admin_override: false`. Close alternate routes to the same protected data.
Keep trusted stdio, database-direct access, unguarded exports, history replay
and unbounded streams outside the deployment. A WorkBuddy call must use the
same authenticated remote MCP checks. Client testing remains part of #967.

## Request, decision and effective state

The server resolves the tenant and canonical subject from verified identity
mapping (#959). Require distinct policy user IDs for members and applications
within a tenant. A member may request access for themselves. A registered
application sponsor may request access for the application under its own
principal. Record the requester separately from the beneficiary. A reviewer
must currently manage the requested tenant, source, relation, row scope,
columns and duration. Reject the requester, beneficiary and application
sponsor as reviewers. Administrative or audit duties confer no data grant.

Specify purpose, explicit column lists for each operation, a named row scope
and absolute UTC bounds `[valid_from, expires_at)`. An empty list disables its
operation. Omit that operation's entire table scope when generating policy.
Reject omitted lists, wildcards, empty overall scope and invalid time bounds.
The first release accepts the exact proposed scope or rejects it.
Any change, expansion or renewal requires a new request and review.

| State | Entry condition | Read eligibility |
| --- | --- | --- |
| `pending` | Request stored with no decision | None |
| `rejected` | Authorized reviewer declines | Terminal, none |
| `publishing` | Approval recorded and publication queued or awaiting execution evidence | None |
| `publish_failed` | Conflict, invalid binding, failed publication or failed confirmation | None, reconcile before resubmission |
| `active` | Activation transaction verified the current grant and execution evidence | Only while all runtime checks below pass |
| `expired` | Authoritative time reaches the upper bound, even before state cleanup | Terminal, none |
| `revoked` | Authorized withdrawal, scope revocation or deactivation invalidates the grant | Terminal, none |

The effective state is derived on every read. A future start remains
unavailable. Show blocked or unknown when evidence is unavailable. Keep the
review decision, publication outcome, denial time and cleanup confirmation
as separate facts. A late acknowledgment cannot reopen a terminal generation.

## Durable records and concurrency

Proposed records share the metadata primary. Use tenant-scoped keys and
canonical, case-sensitive identifiers throughout.

| Record | Minimum persisted data and constraints |
| --- | --- |
| `access_requests` | Request ID, tenant, requester, subject kind and ID, source and relation, row binding ID/version, explicit column sets, purpose, bounds, identity and source generations, decision actor/time, state and CAS version. Freeze submitted fields. |
| `access_grant_slots` | Unique key on tenant, subject kind and ID, source and relation. One current request, monotonically increasing generation, active flag, approved projection digest, policy revision, row proof version, activation and invalidation times and reason. Retain invalidation markers. |
| `access_operations` | Unique tenant, actor and idempotency key with payload digest and recorded outcome. Durable work keyed by request, generation and action, with lease expiry, attempts, expected head, committed revision and reconciliation status. |
| `access_events` | Append-only transitions with tenant, request/operation IDs, actor, subject, source, generation, old/new state, decision reason code, policy publication ID/revision, row evidence reference and UTC time. |

Allow one pending or live request per slot. Repeating an identical command
returns its recorded outcome after authorization. Reject changed payloads
under a reused key. Serialize transitions with a consistent lock order across
writers, including identity/source records, slot, request and policy head.
Require the observed version and generation for every conditional update.
A losing reviewer or stale worker may not overwrite the winner.

### From review to activation

1. In one primary transaction recheck the actor, subject, source, timeframe
   and expected request version. Commit the decision, event and durable work
   together. The slot remains closed. A rejection queues no publication.
2. Resolve the immutable row binding. Preflight the full enabled table policy
   using `TablePolicyManager.Validate` plus a comparison of effective scopes.
   Generate exact tenant and user matches. Preserve unrelated grants. Reject
   broader overlapping rules, unrestricted scopes and unrepresented changes.
   Use a single managed publication path for REST and MCP. Reject direct edits
   or historical replays that would bypass it.
3. Recheck the operation generation, current authority and expected head in
   the publication transaction. Reuse ADR-004's CAS and journal semantics.
   The current `Publish` opens its own transaction. Extract a transaction-aware
   helper before implementation so the version, head, journal, operation
   linkage and event commit together. Install a snapshot only after commit.
   A journal failure rolls everything back. On conflict record the failed
   attempt without advancing the head, re-read and require fresh review for
   changed scope. Never force an overwrite.
4. Collect evidence outside the transaction. Each serving REST and MCP owner
   must report the intended fresh revision and exact effective projection.
   Confirm the #962 execution binding independently with an allowed and a
   denied synthetic control. Bind evidence to the serving membership, boot
   identifiers, request generation and source version. Keep the slot closed
   for missing, stale or contradictory evidence.
5. In a final transaction revalidate the generation, decision, time, owner
   evidence, row binding and head. Activate the slot and record the event
   atomically. A changed head requires revalidation. A new owner must prove
   readiness before accepting requests. A table publication alone cannot
   open the slot.

### Execution and withdrawal

For each REST query, count, metadata operation and remote MCP tool call,
including every continuation, use a fresh primary read of the grant and
authoritative UTC time. Reject a missing, duplicate, ambiguous, inactive or
out-of-window grant. Refuse access on an unavailable primary, untrusted clock,
disabled subject/source, changed binding or unverifiable policy. Do not use a
lagging replica, cached allow, UI state, token lifetime or background sweep
as authority.

Require **all** of source access, current identity and generation, live slot,
fresh pinned policy, operation-specific column checks and proven database row
isolation. Check the approved projection against both the pinned and current
effective scopes. A later policy revision with provably unchanged scope for
this slot should preserve unrelated access. An uncertain projection blocks
the affected slot. Never derive a row permission from a table revision.

Bind cursors to tenant, verified subject kind and ID, transport, source,
binding and grant generation. Recheck the saved query and grant on every
page. Retire a denied owner's cursor. A different principal cannot acquire it.
For the first bounded request profile, repeat the grant check immediately
before releasing a buffered page, including counts and metadata. If the grant
changed or expired during execution, discard the page and release resources.
Record the final check time. Bytes already released cannot be recalled.

- **Revocation.** A scoped operator or reviewer closes the slot, advances
  its generation, records the effective time and queues cleanup in one
  transaction. Subject or source deactivation invalidates the corresponding
  generation immediately. Re-enabling it must not reactivate old grants.
  If commit is uncertain, report unconfirmed, reconcile by operation ID and
  isolate the affected route until independently verified.
- **Expiry.** Deny at `now >= expires_at` even with no running worker. Record
  the deadline separately from the later observation and cleanup times.
  Rebuild the current policy from valid grants under CAS and remove obsolete
  bindings only when no other valid grant needs them. A failed cleanup leaves
  the expired or revoked generation closed and raises an operator alert.
- **Restart and recovery.** Start closed. Reconcile pending jobs against the
  committed journal, generation and observed execution state. Reclaim expired
  leases without repeating a committed publication. Recheck readiness before
  serving. Rollback publishes a new revision intersected with current grants.
  After restoring old metadata, keep managed traffic closed until invalidations
  are independently reconciled. If their history cannot be verified, invalidate
  all restored grants and require fresh approvals.

## Management and audit

The applicant sees their own scope, effective interval and blocked reason.
Reviewers see the requested scope and its effective differences within their
assigned authority. Operators see publication progress, row verification,
per-owner freshness and outstanding cleanup. The UI submits versioned
commands and never fabricates approval, convergence or successful revocation.

Correlate tenant-scoped decisions, changes and access events by request,
grant generation, operation, transport, policy revision and correlation ID.
Keep purpose in the protected request. Omit credentials, raw SQL, bind values
and result rows from events. Restrict audit views and exports independently
of business reads (#965). Missing transition evidence prevents activation.
[Existing access-event writes](../security/audit-events.md) can fail after
execution. Alert on these gaps and mark evidence incomplete. Never invent
missing events or claim complete retention.

## Minimum acceptance before enabling the path

Use only synthetic orders from #958 and independently authenticated subjects.
Record the candidate, engine/driver, clocks, owners, policy versions, row
binding and correlation IDs. Repeat on REST and remote MCP. Verify WorkBuddy
separately. Mark missing controls as blocked, never as successful checks.

| Exercise | Required observation |
| --- | --- |
| A-east member and A-east application | Member reads E01 and E02, ID and status. App reads the same two IDs only. Counts and one-row pages agree. Neither sees S01 or B01. Metadata follows its own approved list. |
| Self-approval, foreign reviewer, widened scope, duplicate and concurrent decisions | Unauthorized changes fail. Exactly one decision wins, with one publication at most. A rejected request stays closed. |
| Stale CAS, journal failure, partial publication, stale owner or missing row proof | No activation. Preserve unrelated scopes. Crash after commit and before acknowledgment, then restart and reconcile without duplicate publication. |
| Stop expiry worker and cross the deadline | A fresh call, an old cursor and a buffered page checked at or after expiry return no data. An independently granted A-south member still reads S01 only. |
| Revoke, disable subject and disable source in separate runs | Record each effective time and actual denial on both transports with old credentials and cursors. Check an unaffected principal or an independent source as appropriate. |
| Primary unavailable, historical republish and restore of a pre-revocation backup | Unverifiable access is denied. An expired or revoked generation never returns. A tenant-scoped auditor can trace one allow, change and denial without seeing business rows or another tenant's events. |

Clean up temporary policy projections, bindings, jobs and cursors in the
isolated fixture. Preserve only redacted evidence. These are proposed
acceptance criteria. No test run or production authorization change is claimed.
