# First Adopter and Supported Profile

**Status:** the adopter profile in [#454](https://github.com/RhinoLink-Tech/data-fabric/issues/454) is defined. The maintainer accepted a completed external-team evaluation in [#458](https://github.com/RhinoLink-Tech/data-fabric/issues/458); detailed evidence is held privately. The broader adopter, workflow and value hypotheses below still need further validation. Commercial validation was deferred in [#459](https://github.com/RhinoLink-Tech/data-fabric/issues/459). Accountable repository maintainer: [@LuckyCaptain-go](https://github.com/LuckyCaptain-go).

## Product statement

**English:** Data Fabric is a self-hosted, read-only data access gateway for teams that need to govern a data source once and reuse it from more than one internal application through REST and MCP.

**中文：** Data Fabric 是面向团队的自托管只读数据访问网关，让团队统一登记和治理数据源，并通过 REST 与 MCP 在多个内部应用中复用。

This is a positioning hypothesis, not a claim that every connector, client or SQL dialect is production supported. The intended value is less repeated connection, credential, permission and audit setup across applications. The value must be measured against each team's current workflow.

## First-adopter hypothesis

| Role | Hypothesis to validate |
| --- | --- |
| First team | A platform or data engineering team that operates at least two internal AI-enabled applications and owns access to a shared relational source. |
| Operator | The platform/data engineer who provisions the gateway, source credentials, tenant mapping, policy and upgrades. |
| Daily user | Internal application developers or operations analysts who need bounded, read-only answers from that source. |
| Security/data approver | The source owner or security lead who approves the allowed tables/columns and verifies denied access. |
| Budget owner | Likely the platform/AI engineering lead; identity and willingness to pay are unknown. |

This profile is a fit only when repeated per-application source configuration, access review or audit work is a real cost. A single application with one database may be better served by its existing driver. No industry, team size, cloud, model provider or procurement pattern is asserted.

## First repeatable task

**Task hypothesis:** An internal support or operations assistant retrieves the current status of approved orders from one shared relational source. The operator registers that source and its read-only scope once. One application requests the result through REST; a second application requests the same task through MCP under its own approved application identity and tenant. The second application must reuse the registered source and policy without receiving the database credential.

The current deterministic rehearsal is the documented three-row `orders` fixture and query `SELECT customer, amount FROM orders ORDER BY amount DESC`. This proves only an engineering flow. For an external rehearsal, the team's owner must select an approved task and data slice; use synthetic or explicitly approved, minimized data and store no raw customer records in this repository.

The first product profile deliberately excludes cross-source joins, write access, masking, high-availability failover, model-quality claims and arbitrary SQL compatibility. Federation and other connectors remain demand-triggered.

## Recommended technical evaluation profile

| Dimension | Proposed first profile | Current evidence and limitation |
| --- | --- | --- |
| Gateway release | Formal **v2.1.0** is published for one `linux/amd64` host. This does not promise HA, SLA, production capacity or universal external fit. | The [release](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.1.0) records source SHA `4021936f37a635491a223e0a823dcb234e0bb0aa`, image digest `sha256:e272299b8514c668172ec7cef8d00e07d7725e186bca2751683dec41edbe67ae`, exact-source CI and published-image acceptance. Release tracking #442 is closed; #446 and #458 have accepted evidence within their recorded scopes. |
| Metadata | MySQL 8.4.13; the default Compose profile pins the metadata and sample-source images by digest. | The configured immutable reference is mysql:8.4.13@sha256:a0225d1ea6631c8bc2385dc4c2faba17bbf1834ecf369e1659a9a382bd8d5dd7. The optional PostgreSQL source profile is configured separately. |
| First query source | MySQL 8.4.13, one source, one read-only database user with only the required `SELECT` privilege. | The support catalog records a live contract for MySQL 8.4.13. It also records MySQL 8.0.46; no other MySQL version is implied. |
| Optional second source profile | PostgreSQL 17.11 or 18.6, one source at a time, with a read-only role. | Both exact versions appear in the source support catalog. The current PostgreSQL Compose override uses the moving `postgres:18` tag and must be pinned before a release promise. |
| Operations | One Compose deployment, one API process and one MCP process sharing MySQL metadata; no replicas. API remains loopback-bound; MCP uses Streamable HTTP over TLS. | Owner-bound query cursors are process-local and are lost on owner restart. Routing does not provide failover. Persist the credential keyring across restart and backup. |
| Capacity and returned results | Each API and MCP process independently allows 4 active query/stream reservations total and 2 per validated tenant. A query has a 64 MiB returned-result budget; the default SQL connection pool permits at most 10 open connections per source and process. | Limits are process-local and do not create a cluster-wide tenant quota. The historical [resource envelope](../performance/resource-envelope.md) measured a bounded synthetic profile with gateway cgroup limits; it is not a whole-deployment or production guarantee. The returned-result budget does not bound process heap or source scans; see [observability guidance](../observability.md#current-query-and-cursor-capacity). |
| Identity | REST management uses the configured HS256 bearer token. Remote MCP uses an externally issued OIDC-signed JWT with configured issuer, audience and scope. Map both paths to the intended tenant/principal; do not use admin identity for normal query work. | The quickstart does not run an identity provider or mint the OIDC token. REST and MCP have distinct token setup. Opaque tokens and ID tokens are not accepted by remote MCP. |
| Client | One REST consumer and one MCP Streamable HTTP client. Use the documented Claude Code flow for the MCP rehearsal; record its exact version. | No model vendor is required for deterministic SQL acceptance. An actual AI task must separately record client, model and prompt versions. |
| Operations and support | Follow the versioned installation, upgrade, key backup and recovery procedure. Use GitHub Discussions for usage questions, issue forms for reproducible bugs, and private vulnerability reporting for security issues. | The project is community-maintained and publishes no response-time SLA. Current support and security policy do not promise older-release support. |
| SQL and source limits | Read-only operations in the listed connector contract; expect a documented SQL compatibility subset. | A registered connector is not a verified version. See [source support](../data-source-support.md), [read-only behavior](../readonly-access.md), [deployment guide](../mcp-deployment.md) and [known runtime limits](../roadmap.md#current-operating-limits). |

The formal release includes a public image, provenance and exact-digest clean-runner acceptance. Release tracking #442 closed on 2026-12-02; the separate first-use rehearsal #446 and external-team evaluation #458 are accepted with the limits recorded in those issues. Keep the support catalog as the authority for exact connector evidence.

## Alternatives on the same task

This is a comparison plan, not a claim that a comparative evaluation has already run.

| Path | Likely fit | Same-task setup to compare |
| --- | --- | --- |
| Existing workflow / direct driver in each app | One app, one source, or a team already satisfied with its own access and audit controls. It avoids another service. | Give both apps the same least-privilege database role. Measure repeated credential/configuration, query implementation, authorization, audit and operations effort separately for app 1 and app 2. |
| A source-specific MCP server or [DBHub v1.6.0](https://github.com/bytebase/dbhub/releases/tag/v1.6.0) (latest published release checked 2026-11-08) | A team that mainly needs one MCP connection. DBHub's [public README](https://github.com/bytebase/dbhub) describes multiple relational engines and configured databases, read-only mode, row limiting and query timeout. Its [current CLI documentation](https://github.com/bytebase/dbhub/blob/main/docs/config/command-line.mdx) describes optional HTTP bearer-token allowlists; configure them explicitly, and do not treat a shared token alone as per-user or tenant authorization. | Pin v1.6.0 and the image digest, use equivalent least-privilege credentials and task, and record where the chosen setup can or cannot meet the same identity/tenant, REST-plus-MCP, shared-policy and audit requirements. The local same-task comparison has not been run. |
| Data Fabric | Potential fit when the same governed source needs to be reused by REST and MCP clients with explicit ownership, tenant/policy checks and auditable access. | Use the exact profile above. Count both the centralized setup saved and the extra service, MySQL metadata, OIDC, key management and upgrade work introduced. |

Compare identical source version, data slice, task, expected result, allowed and denied cases, operator responsibility and observation window. Record active operator minutes, time to first correct result, per-app integration effort, second-app reuse, duplicate secret/policy work, manual interventions, policy outcomes and recurring support effort. If a gateway alternative cannot support an equivalent boundary, record the limitation instead of silently weakening the Data Fabric test.

## Proposed evaluation rules

These thresholds are proposals for future evaluation and require agreement before a new run. They are not measured results, a retrospective acceptance rule, or an SLA.

**Task success for one evaluation:**

- The first operator reaches an authorized result in at most 30 active minutes from a clean supported profile; the second app reuses the same source and policy in at most 15 active minutes, without receiving or copying the source credential.
- Every expected row/result and ordering rule matches the pre-recorded baseline.
- Every predeclared unauthorized tenant, source, table/column or write attempt is denied. Any unexpected allow, leaked result or incorrect security attribution makes the evaluation fail regardless of speed.
- All configuration, versions, candidate SHA, artifact identity, interventions and restart/session-loss behavior are recorded.

**Continue the positioning beyond an initial three qualified team evaluations only if:**

- At least two of three teams report a recurring task that genuinely spans more than one application and want to continue using a shared gateway profile; and
- At least two teams complete second-application reuse without duplicating source credentials or policy setup, with zero unexpected authorization allows; and
- Median active operator effort across the two applications is at least 30% lower than the fastest equivalent alternative, or a budget owner identifies a concrete next procurement/paid-support step and the operator confirms that the saved effort is material.

The 30% threshold is a proposed decision rule, not a business fact. If a sample of three cannot be recruited, report the recruitment outcome and keep the decision inconclusive; do not infer demand from synthetic runs or interviews alone.

**Change the profile** if teams have a recurring need but do not need both REST and MCP, prioritize a different supported source/version, or cannot adopt the two-token/metadata deployment path. **Stop this positioning** if no qualified team demonstrates repeated cross-application governance effort after the agreed recruitment attempt, or if the product does not preserve the zero-unexpected-allow rule. Keep technical security defects as release blockers, not as ordinary product tradeoffs.

## Open-source adoption and commercial hypothesis

The first goal is repeatable open-source adoption: clear supported scope, a pinned runnable artifact, a first authorized query, second-app reuse, upgrade/recovery guidance and a credible community/security contact path. Do not add a paid-only feature gate or price claim before the task's value is observed.

**Commercial hypothesis:** if platform teams value the shared governance and maintenance outcome, the first paid option may be supported installation, upgrades/security response or managed operation. Test who owns that budget, the support work they want transferred, response expectations and recurring operating cost. No willingness-to-pay, buyer, price or sale is known today. Track maintainer support hours per adopter so any service model can be evaluated for sustainability.

## Decision and evidence log

| Decision | Current answer | Evidence / next gate |
| --- | --- | --- |
| First adopter | Platform/data team operating multiple internal applications over a governed relational source (hypothesis) | Profile defined in #454; assess applicability to further teams separately |
| First task | One read-only order-status query reused across REST and MCP | Synthetic fixture documented in `docs/mcp-deployment.md`; replace only with an approved pilot task |
| Primary source | MySQL 8.4.13 | Exact driver contract in [source support](../data-source-support.md); pin metadata and source image digests in #442 |
| Product status | v2.1.0 is the formal single-host release; no general memory or production-capacity promise | #440 docs, #441 baseline, #442 release tracking, #445 diagnostics, #451 resource evidence and #452 recovery are complete; #446 and #458 are accepted within their recorded scopes |
| Architecture changes | No new storage backend or combined REST/MCP process yet | Consider #443/#444 only if measured onboarding, resource or operations evidence calls for it |
| Model/connector expansion | No model ranking or broad connector promise | #456's release gate was accepted on redacted external-review evidence; further model and source/version claims need their own evidence |
| External adoption | One evaluation is accepted by the maintainer under #458 | Participant and operational details remain in approved private storage; the public record is not a broad adoption benchmark |
| Commercialization | Paid support/managed operations remains a hypothesis | #459 records a Change/defer decision; no offer, buyer response, sale or SLA is claimed |

### Evidence separation

- #441's local REST/MCP timing and synthetic acceptance are engineering reference evidence, not customer value, model quality, production capacity or adoption.
- The current source catalog marks exact end-to-end contracts; do not turn implementation-present or experimental entries into product promises.
- v2.1.0 is the formal release; its single-host profile does not establish universal production readiness or an SLA.
- #458 records the maintainer's external-team acceptance without publishing participant or operational details. No support cost, budget commitment or sale is recorded in this document.

## Related work

- [#439 productization tracker](https://github.com/RhinoLink-Tech/data-fabric/issues/439)
- [#440 adoption documentation and roadmap](https://github.com/RhinoLink-Tech/data-fabric/issues/440)
- [#441 public REST/MCP engineering baseline](https://github.com/RhinoLink-Tech/data-fabric/issues/441)
- [#442 pinned runnable preview and upgrade path](https://github.com/RhinoLink-Tech/data-fabric/issues/442)
- [#445 first-use diagnostics](https://github.com/RhinoLink-Tech/data-fabric/issues/445), [#446 second-application reuse](https://github.com/RhinoLink-Tech/data-fabric/issues/446), [#451 capacity/resource evidence](https://github.com/RhinoLink-Tech/data-fabric/issues/451), [#452 recovery](https://github.com/RhinoLink-Tech/data-fabric/issues/452)
- [#456 model evaluation](https://github.com/RhinoLink-Tech/data-fabric/issues/456), [#458 external adoption](https://github.com/RhinoLink-Tech/data-fabric/issues/458), [#459 support and commercial economics](https://github.com/RhinoLink-Tech/data-fabric/issues/459)
