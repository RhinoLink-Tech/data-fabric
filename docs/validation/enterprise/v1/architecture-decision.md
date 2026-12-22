# Proposed decision E01 — identity and authorization boundaries

Status: **proposed**, 2026-12-22. Source baseline: `2ba21d8cd91451979d6b4b1b33b9485a64276fda`. Applies to the synthetic [v1 matrix](matrix.json) and [#958](https://github.com/RhinoLink-Tech/data-fabric/issues/958). The relevant maintainers still need to review the trust model and select an enforcement design for [#962](https://github.com/RhinoLink-Tech/data-fabric/issues/962).

## Decision proposed for the reference

- Use one self-hosted deployment, PostgreSQL 17, one non-shared source record per tenant and independent principal identifiers for people and applications. Both source records may refer to the same physical fixture table. Source ownership and tenant checks are necessary but do not filter its rows.
- Start from the existing source authorization and the explicitly enabled table/column policy, with `admin_override: false` and separate read and metadata grants. An omitted `columns` list grants all columns for the matching table. An explicit empty list grants none. Multiple matching grants combine, so review the effective union before activation.
- Define the desired row scope as tenant plus region. Resolve it from a trusted authenticated identity and a server-side grant, not a caller-provided SQL predicate. A region value such as east is never a tenant identifier. A database view or native database row policy may be used only after its ownership, bypass behavior, execution role, connection reuse, counts and continuation paths have been verified for this PostgreSQL profile.
- Apply row restriction before results, counts, aggregation and pagination. The internal `tenant_id` and `region` attributes may drive the policy without being projected to the reader. Unsupported SQL or transports must be rejected or remain disabled rather than silently falling back to unfiltered rows.
- Give applications independent credentials. Never use the local stdio system identity as a remote user's credential. On this baseline, source-level administrators can access any source, and local stdio is trusted; a production profile must constrain the network, process and database credentials. The matrix's approval and audit roles without implicit business-data rights are desired behavior, not current role separation.
- Record policy changes and access outcomes using correlation ID, principal, source, transport, decision and active policy revision where available. Current access audit has no column identifiers and can have permanent gaps when persistence fails. Tenant-scoped auditor access and secure export are [#965](https://github.com/RhinoLink-Tech/data-fabric/issues/965).

## Entry points and trust boundaries

| Entry | Current identity and enforcement boundary | E01 status |
| --- | --- | --- |
| REST | JWT-authenticated routes reach source and optional table/column checks. SQL validation can return HTTP 200 with `valid: false`; transport status alone is not an authorization result. | Existing routes and policy components are tested separately. The E01 row matrix has not run through REST. |
| Remote MCP | OIDC-validated identity and scope enter the gateway. Source, metadata, read and continuation checks apply according to configuration. | Existing component tests cover selected cases. The E01 row matrix and identity provider are not end-to-end verified. |
| WorkBuddy | An actual connected WorkBuddy client must authenticate to its configured MCP service. Its UI and connector configuration do not themselves enforce database row access. | Real client, deployment and private-network path await [#967](https://github.com/RhinoLink-Tech/data-fabric/issues/967). |
| Management | Existing policy publishing and access-event querying require admin. A source admin is not equivalent to a tenant-limited auditor. | Dedicated approver/auditor, scoped export and access review await #959 and #965. |
| Local MCP stdio | A trusted local system principal. When admin override is enabled it can bypass table rules. | Not an acceptable stand-in for an independently authenticated enterprise client. |
| Direct database | Database accounts and network policy are a separate authorization boundary. Gateway policy does not constrain a direct database connection. | Verify owner/bypass settings and least-privilege database roles when selecting the row enforcement mechanism. |
| History and export | Query history is bounded, process-local and user-scoped. It is not durable tenant-scoped access audit. No general export entitlement follows from a data grant. | Compare to #963 and #965; neither history nor cached output proves current permission. |

The stricter tenant handler depends on the configured deployment. Shared-source and owner rules vary with that configuration. The reference therefore uses two non-shared source records and verifies the actual caller/source mapping. Source admin rights, read grants, metadata grants, row scope and database privileges are separate decisions.

## Changes, revocation and faults

The existing managed table policy pins a revision per request and checks each continuation. An already-running request can finish with its pinned snapshot. In the documented reference topology, stale table-policy replicas fail closed after the declared three-second freshness window. Those bounds apply to that mechanism and topology only. They are not yet an expiry or revocation promise for row policies, identity-provider group changes, database accounts or cached data.

The dependent work must specify an enforcement point and maximum window for each such change, then test an existing cursor, a new request, another owner and restoration from a backup. The future test must distinguish business denial, HTTP or MCP result, and audit classification. For example, a foreign REST continuation can be reported as 404 and recorded as an error, rather than an audit event labeled deny.

The PostgreSQL reference database in E01 is only an isolated answer calculator. Its superuser and trusted local socket are test controls and cannot establish a real user's row permissions. Any future candidate run must record gateway image provenance, deployment and config, database identity and version, policy revisions, independent REST and MCP clients, exact cases, and the versions of any actual WorkBuddy client.

## Open decisions before implementation

1. Determine whether the first supported profile uses database-native row policies, separately owned restricted views or another enforceable mechanism. Validate view owner, role bypass, superuser, pool reset and cancellation explicitly.
2. Define a trustworthy principal-to-database-identity mapping and how to propagate changes to active connections and cursors.
3. Decide what happens on audit storage loss and how to record evidence gaps without claiming reconstruction.
4. Fix the supported SQL shapes and client paths for the first release. Maintain a separate list of unsupported paths.
