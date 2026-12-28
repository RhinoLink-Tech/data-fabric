# Temporary access for members and applications

This opt-in preview of [#963](https://github.com/RhinoLink-Tech/data-fabric/issues/963)
uses the same [gateway row rules](table-level-authorization.md#gateway-row-rules-for-postgresql-and-mysql)
for PostgreSQL and MySQL. One person requests access. A different, assigned
reviewer approves and activates it. The beneficiary then reads with their
own credentials. The gateway checks the grant on each protected request
and again before releasing a buffered result.

## Set up an isolated pilot

Use a new active, tenant-owned test source, a database login with minimal
read-only permissions and a gateway with the SQLGlot row filter installed.
Shared sources are excluded. Every REST and remote MCP owner must run
compatible code, use the same metadata primary and authenticate callers
in the same tenant and subject namespace. Keep unverified owners out of
the serving pool. Enabling the switch runs schema setup for
`df_access_requests` and `df_access_review_events` at startup. Back up the
metadata database and check migration permissions before opting in.

~~~yaml
security:
  enable_auth: true
  enforce_read_only: true
  enable_access_approvals: true
table_authorization:
  enabled: true
~~~

The switch defaults to false and can be set with
`SECURITY_ENABLE_ACCESS_APPROVALS`. These keys supplement the normal
authenticated gateway configuration. Publish a complete versioned policy
using the administrator interface. Preserve unrelated sources. Changing
a seed file does not change a managed policy that already has a head.

For an existing source, publish removal of ordinary grants, standing row
rules and administrator override first. Confirm denial on each owner before
enrolling it. The following fragment goes under one specific source ID in
`data_sources`. Use the actual schema and IDs from the test deployment.

~~~json
{
  "approval": {
    "bindings": [{
      "name": "shipped-orders",
      "kind": "application",
      "sponsor": "requester",
      "reviewer": "reviewer",
      "subject_version": 1,
      "max_seconds": 600,
      "rule": {
        "tenant_id": "tenant-a",
        "user_id": "app-a",
        "read": [{"schema":"sales","table":"orders","columns":["id","amount"]}],
        "metadata": [{"schema":"sales","table":"orders","columns":["id","amount"]}],
        "filters": [{"column":"status","from":"fixed","value":"shipped"}]
      }
    }]
  }
}
~~~

- The template sets the maximum scope. Publishing it alone grants no reads.
  Only one binding per tenant and subject is allowed per source. Choose
  one exact table, explicit read columns, optional metadata columns, one
  to eight equality filters and a duration limit of 1 to 86,400 seconds.
- Use a distinct human sponsor for an application. For a member, set
  `kind` to `member`, omit `sponsor` and have the beneficiary apply.
  The requester needs `access_requester`. The independent person named
  in `reviewer` needs `access_reviewer`. Administrator status alone cannot
  approve. Verify the tenant, role and identity mapping at the issuer.
- Assign unique IDs to people and applications within each tenant. The
  operator maintains `subject_version` and sponsorship. Advance the version
  on identity changes and withdraw affected access before reassigning IDs.
  This pilot has no live directory lookup or delegated user identity.
- Changes to any binding on the source invalidate the source's previous
  grants, including changes via policy rollback. The server assigns the
  generation. Publishing a change to another source preserves this
  generation. Changes to the source registration timestamp also invalidate
  existing grants. To close a source, publish `{"approval":{"bindings":[]}}`
  and verify denial on every owner. A managed approval source cannot be
  converted directly back to ordinary grants.

## Exercise the request lifecycle

Use authenticated JSON requests on the management API. The service takes
the caller and tenant from the verified identity. Do not put secrets in
the purpose or row values. Both can be persisted.

| Request | Who and what to check |
| --- | --- |
| `GET /api/v1/access-requests` | The assigned requester or reviewer sees their scopes and current requests. Up to 100 assigned scopes can be listed. |
| `POST /api/v1/access-requests` | The requester submits the exact binding and selected columns, purpose and time window. The server returns a pending request with an ID and version. |
| `GET /api/v1/access-requests/{id}` | Read the current state and version before a decision or after an uncertain response. |
| `POST /api/v1/access-requests/{id}/approve` or `/reject` | The assigned reviewer decides on the frozen request. Approval alone leaves it in `approved_pending_publication` and reads remain blocked. |
| `POST /api/v1/access-requests/{id}/activate` | The same reviewer confirms activation within the validity window. The gateway rechecks the current policy and registration on the primary. |
| `POST /api/v1/access-requests/{id}/withdraw` | The requester withdraws before activation. |
| `POST /api/v1/access-requests/{id}/revoke` | The requester or assigned reviewer revokes active access. |

For submission, copy `source_id`, `kind`, `subject`, `schema`, `table` and
`row_scope` from one catalogue item. Set `expected_generation` to its
`generation`. Include both `read` and `metadata` arrays. For this example
use `["id"]` for each. At least one read column is required. Use `[]` for
no discovery. Include a short `purpose` and integer UTC Unix seconds for
`valid_from` and `expires_at`. The start is inclusive and expiry is exclusive.
Every decision takes only `{"expected_version": N}` with the current numeric
version substituted for N. On conflict, reload and review the current state.

As `app-a`, run `SELECT id FROM sales.orders ORDER BY id` using a bounded
request. Check only shipped IDs are returned. The amount and status must
stay hidden. Verify fresh reads, counts, continuations and MCP discovery
after revocation and after expiry. The deadline is enforced using primary
time even if an expiry event is recorded later on observation. A replacement
grant has a different ID and cannot resume an old cursor.

## Check effective access and trace an approval

An administrator can use **核对权限** on a published policy. Call
`POST /internal/table-policy/effective` with `expectedRevision`, `sourceId`,
`subject`, `schema` and `table` to do the same check programmatically.
The request has no role or tenant fields. The gateway uses the operator's
tenant and evaluates an ordinary principal on an active, non-shared
registration. The preview requires explicit schema and table names. It checks
the primary revision and registration before and after the schema probe,
applies the query engine's column grants and rechecks any temporary lease.
A missing or deferred grant yields no preview. Administrator override is
reported separately. The preview is a point-in-time result and does not
verify that an external account still exists.

With temporary approvals enabled, new or changed row scopes are checked
against physical fields during validation and publication. Filter columns
are limited to variable-length text. Removal remains possible when a
source is down. Changing the schema out of band requires revalidation.

With access approvals and audit recording enabled, a separate authenticated
`access_auditor` can call `GET /api/v1/access-requests/{id}/audit`. Only the
auditor's tenant is eligible. Query filters are rejected. The response joins
the versioned review steps and up to 100 recent transport observations using
the request ID. It excludes the purpose, raw SQL, bind values, credentials
and row contents. The response indicates truncation. A missing journal
version blocks the report. Transport observations are asynchronous and
subject to retention. Denials without a confirmed request binding cannot
be attributed to a grant. An empty list does not prove absence of activity.

For a recovered instance, follow the [fresh restore procedure](../operations/mcp-profile-backup-recovery.md#prepare-a-fresh-restore).
Pending, approved and active temporary requests need new applications on
the restored copy. Reconcile standing policies and identities separately.

## Evidence and limits

Run the [isolated acceptance scenario](../../examples/enterprise-row-security/README.md#temporary-approval-scenario)
with synthetic data. It exercises REST and remote MCP, including bounded
pagination and streaming. The gateway refuses an unbounded stream on this
path. A stale policy, missing activation evidence or unavailable primary
blocks the protected response. Data already handed to a client or transport
cannot be recalled.

Activation checks the owner's current policy and the primary registration.
It gives no proof of readiness on every replica or the physical table's
current schema. Verify those independently before routing traffic. This
preview leaves distributed publication receipts, complete upgrade and rollback,
enterprise directory lifecycle, export paths and a live WorkBuddy session
open under [#975](https://github.com/RhinoLink-Tech/data-fabric/issues/975).
See [ADR-005](../decisions/adr-005-access-approvals-proposal.md) for the
proposed deployment design.
