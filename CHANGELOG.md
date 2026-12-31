# Changelog

All notable changes to this project will be documented in this file.

## [Unreleased]

### Added
- Add a tenant-scoped [request audit CSV](docs/security/temporary-access.md#export-evidence-for-one-request) and console review timeline. Download requires both audit roles and a durable preparation receipt (#965, #975).
- Let global administrators inspect observed REST and MCP [audit write gaps](docs/security/audit-events.md#review-write-gaps) from the permissions console or `GET /api/v1/audit/gaps`. A later successful write marks recovery. Missing events are never reconstructed (#965, #975).
- Package an optional WorkBuddy ingress for OIDC deployments. A one-time `permission_view` uses the caller's current read access, requires a separate confirmation and returns up to five rows. It can run without a sample database. The relay checks the authenticated upstream tool list before offering the workflow. See the [operator guide](docs/workbuddy-permission-release.md).
- Support an operator-configured member directory for previewing and publishing scoped grants. Keep the three existing Expert entry points and provide an offline comparison against the 1.0.9 archive.
- Add a disposable SQLite/Core and PostgreSQL quickstart that checks tenant isolation over REST and TLS MCP, with bilingual setup instructions and permission illustrations (#926, #1004).
- Show the intersection of visible and read-granted columns as `readable_columns` in MCP `describe_table` when table authorization is enabled (#961). Add an isolated PostgreSQL row-security fixture with REST and remote MCP checks for separate application identities, counts, pagination, streaming and policy withdrawal (#962).
- Add an offline candidate-image check for operator-managed WorkBuddy sample catalogs, using the same source policy as startup without contacting a database or identity provider.
- Document HTTP 429 troubleshooting for remote MCP and the experimental SQLite Codex path, covering shared per-peer rate buckets, `Retry-After` retries, configuration references, and the distinction from generic transport errors (#944).
- Add separately opt-in hosted source-type and public IPv4 egress policies for the WorkBuddy onboarding gateway, retaining address, port and verified TLS checks. Vendor-protocol compatibility remains limited to the tested server profiles.
- Allow an operator-provided, protected synthetic test-source catalog to provision tenant-scoped sample sources; the underlying credentials must independently enforce read-only access.

### Changed
- Refresh the optional identity and data-source onboarding pages with a consistent, responsive layout; existing authentication, source management and authorization remain in place.
- Prepare WorkBuddy Expert v1.0.4 to use the published online connector by default, with an explicit self-hosted build option. At merge time the new package had not been submitted to WorkBuddy or independently accepted by a user (#917).
- Give actionable, secret-safe failure guidance for the experimental SQLite snapshot wrapper, while retaining its existing safety checks (#931).

### Fixed
- Return an explicit unsupported error from the legacy S3 Iceberg driver's `QueryTable`, instead of reporting a requested snapshot as a successful empty result (#719).
- Reject DaMeng historical queries by timestamp or SCN as unsupported before contacting the database, instead of returning current rows as historical results (#648).
- Return an error naming the affected entry when a Hudi operation timeline contains a malformed instant, instead of reporting the operation at the zero time (#656).
- Keep the unavailable GBase 8t placeholder out of restricted browser onboarding and reject direct create, test, and update requests (#947).
- Trim one trailing statement terminator before GaussDB batch pagination, recognize dollar-quoted strings (`$$...$$` and `$tag$...$tag$`), refuse multiple statements or trailing non-comment tokens, and keep trailing `--` comments from swallowing the appended page clause (#748).
- Preserve Keycloak's configured registration profile fields, terms and reCAPTCHA in the optional Data Fabric identity theme.
- Harden experimental SQLite snapshot operations: refuse paused or restarting selected services, bound Docker commands, and preserve the primary failure when cleanup also fails. Timed-out containers may still run; ownership-safe temporary-file cleanup remains open (#933, #934, #938, #927).
- Generate new local MCP test certificates as server end entities so clients such as Codex can trust them; preserve existing certificates and keys unchanged (#926).
- Remove one trailing statement terminator before Oracle batch pagination, refuse multiple statements, and keep a trailing `--` comment from swallowing the appended page clause (#739).
- Recognize the published v2.1.0 source archive and matching image in the current external backup/recovery helper, and provide matching English and Chinese installation guidance. The already published archive and its bundled helper remain unchanged (#919, #920).

## [v2.1.0] - 2026-12-07

This formal release graduates the v2.1.0 Preview series. The preview release
records remain the detailed history for their respective published artifacts;
only the exact v2.1.0 tag, image digest, and GitHub Release identify this
formal release.

### Added
- Package the standalone WorkBuddy Skill at version 1.3.0 with explicit
  connector-first guidance: users install and authorize the self-hosted MCP
  connector before asking the Skill to operate on data. Updating a WorkBuddy
  marketplace asset remains a separate platform publication step.
- Advertise MCP tool safety annotations so compatible clients can distinguish
  read-only discovery and query operations from source-management operations.

### Fixed
- Reject invalid `limit` values on the REST table-policy publication history endpoint with HTTP 400 (#674).

## [v2.1.0-preview.3] - 2026-11-25

### Added
- Add a separately gated, TLS-only TiDB browser onboarding candidate. It requires an administrator-verified SELECT-only source account and the TiDB driver; the wizard does not verify all database privileges (#834).
- Expose caller-relative ownership in MCP source discovery and a separately authorized, paginated inventory of manageable sources (#818, #820).
- Record successful MCP tool discovery in the configured audit stream without tool arguments or credentials (#822).
- Expose authorized table identities alongside the existing MCP table-list entries on metadata-backed paths, allowing clients to distinguish same-named tables by schema (#525). Legacy paths may omit the identities.
- Add an opt-in MCP OAuth legacy-audience transition and a credential-free public discovery diagnostic. Identity-provider compatibility and client login and refresh remain separate acceptance steps (#797, #799, #800).
- Add a standalone SQL dialect conversion workflow to the repository Skill: discover supported dialects, translate without executing, and return the tool result (#758). This does not update the WorkBuddy marketplace asset.
- Extend explicit `count_mode: none` REST and MCP queries to the pinned MariaDB source profile, alongside MySQL, PostgreSQL and Trino. Unknown totals are returned as `null`; `hasMore` and continuation describe completion. Exact counting remains the default. Trino pagination accepts literal OFFSET/LIMIT windows; unsupported complex windows fail explicitly (#787–#789).
- Add bounded paging to MCP source discovery and a caller-bound continuation for schema searches over authorized tables (#769, #770).
- Add a default-off restricted browser onboarding candidate for MariaDB and openGauss, with verified TLS and configured network restrictions. These paths require the appropriate driver and separate real-client acceptance (#763–#765, #782).
- Add experimental Core and single-host SQLite metadata candidates, including an opt-in loopback Compose profile and backup/restore tooling. Neither is a published or production-supported profile (#775, #778–#785).
- Add opt-in OAuth discovery forwarding and an experimental PKCE helper for explicitly configured deployments. This does not establish automatic OAuth for every client (#587, #635, #639).

### Changed
- Existing GBase 8s and 8t source configurations now fail explicitly instead of using an unverified MySQL-wire adapter, including in read-only mode. Both remain unavailable until product-specific native connectivity is verified (#684). The current build also reports DaMeng as unavailable when its native database/sql driver is absent (#683).
- Route `gaussdb_mysql` through the MySQL wire adapter rather than the PostgreSQL adapter. Database-side read-only sessions for this type are no longer reported as enforced without live verification; use a read-only database account. Existing PostgreSQL endpoints configured as `gaussdb_mysql` must be reconfigured as `gaussdb_postgres` (#679).
- Classify standalone SQL translation input errors as HTTP 400 (or 413 for oversized SQL), keep runtime failures as server errors, and redact parser details from REST/MCP errors. Clients previously treating all conversion failures as HTTP 500 should handle the new 4xx statuses (#647).
- Standalone REST and MCP SQL translation now share the advertised dialect catalog and accept case-insensitive names plus `postgresql`/`tsql` aliases. MCP no longer accepts unadvertised dialect names merely because SQLGlot recognizes them; connector-internal query mappings are unchanged (#645).
- Default the initial MCP query page to 100 rows instead of 10,000. Clients needing a larger page can request up to 10,000 explicitly; REST defaults are unchanged (#786).
- Retain the last effective MCP page size across continuations and return normalized initial batch and timeout limits in REST and MCP responses (#771, #780).
- Allow testing an edited data source with its retained server-side credentials, subject to the existing authorization checks (#768).
- Verify running gateway credential keyrings against protected configuration and check stored credentials against historical keys before profile backup; release recovery remains a separate gate (#636, #522).
### Fixed
- Generate valid MySQL, MariaDB and PostgreSQL batch pagination for a single SQL statement ending with a semicolon, including existing limits. Ambiguous mode-dependent quoting and executable MySQL comments are rejected in pagination (#736, #737).
- Give users actionable guidance to restart an unavailable or expired browser onboarding flow from their MCP client (#823).
- Escape Redshift connection fields in the PostgreSQL connection string, so special characters cannot alter connection options. The existing lib/pq TLS default remains unchanged (#677).
- Build OceanBase Oracle connection URLs safely for registry-created drivers, apply an optional schema to each physical connection, and reject unsupported TLS requests instead of silently opening plaintext (#681, #682). Existing TLS-requesting configurations now fail explicitly.
- Apply connector-specific validation when creating or updating data sources, allowing driver defaults while rejecting invalid settings (#513).
- Recognize PostgreSQL full `timestamp` and `time` type names, including time-zone qualifiers, when mapping standardized column types (#568).
- Reject signed or non-digit millisecond suffixes in Hudi instant times instead of silently normalizing them to a different time (#672).
- Reject nonzero offsets and invalid batch sizes in MaxCompute batch pagination instead of widening the limit, which repeated earlier rows in later batches (#718).
- Reject unimplemented MaxCompute query execution and Delta vacuum operations instead of returning misleading success (#756, #774).
- Keep MCP stdio sessions decoding: the missing-configuration notice and the metadata database's GORM logger now write to stderr, so stdout carries protocol frames only (#535).

## [v2.1.0-preview.2] - 2026-11-16

### Added
- Add authorized MCP source-type discovery and scoped management of existing data sources, with owner/tenant checks and separate management scope (#569, #571, #573, #574, #575).
- Add portable Data Fabric Skill and client setup materials for Codex and WorkBuddy, including package candidates and bilingual product overview videos (#505, #538, #577, #586, #600). Marketplace publication and direct WorkBuddy HTTPS acceptance remain separate work.
- Add opt-in experimental browser-based source onboarding and updates, isolated synthetic WorkBuddy self-service provisioning, and optional OAuth resource discovery. These features require their documented identity, network and deployment restrictions and are not production-readiness claims (#580–#584, #606, #610).
- Include the root NOTICE in source and container license materials (#623).

### Changed
- Report the application build version and source revision in `/health`; the published preview.1 image retains its earlier fixed value (#545).
- Keep source URL diagnostics and responses free of embedded secrets, and preserve concurrent data source updates (#572, #578).
- Add the branded optional WorkBuddy identity theme and a disposable identity integration rehearsal (#621).

### Fixed
- Exclude generated deployment configuration, private key material and recovery payloads from source-build contexts; keep other sensitive files outside the source tree.
- Preserve exact signed integer comparisons for CSV object SQL (#526), including values beyond the precision of a floating-point number.
- Preserve another operation's concurrently created `.env` when restore preparation fails (#521).
- Map specific generic streaming types before their substrings and improve CSV result types for OSS, COS, Azure and Ozone (#595, #596).
- Bound selected-source onboarding requests by encoded UTF-8 bytes and return actionable errors for non-UTF-8 deployment or source configuration (#588, #598, #605).
- Preserve MySQL TLS server identity and handle supported scoped IPv6 and IDN host forms.
- Close a displaced pool when an old in-flight connection build is replaced (#626).
- Ignore stale data-source list responses in the management UI, so a slower earlier page request cannot overwrite the latest page or its page label (#514).
- Include PostgreSQL ordinary views in table discovery and description with type `VIEW`, so an advertised view can be described by name (#531).
- Return MySQL and MariaDB table indexes in table descriptions instead of an empty list when SHOW INDEX returns its wider result (#530).
- Return HTTP 400 `INVALID_PARAMETERS` for malformed or out-of-range explicit `batch_size` values on the REST continuation endpoint (`GET /api/v1/fetch/...`), instead of silently using the 10,000 default (#597).
- Reject mismatched existing MCP TLS certificates and private keys during initialization and doctor checks without replacing either file (#499).
- Register the local acceptance runner's synthetic source with the selected `--db-host` instead of the literal `mariadb` (#532).
- Apply SQL three-valued logic to object-storage IN/NOT IN filters, so a NULL in the list excludes unmatched rows (#527).
- Cancel the periodic token refresh with the manager's own context so shutdown cannot wait on a blocked provider call (#517).
- Return HTTP 503 `QUERY_OVERLOADED` when the gateway's query concurrency limit rejects a request, instead of reporting a source-engine failure (#524).
- Report a data-source rename that collides with an existing tenant name as HTTP 409 instead of an update failure (#516).
- Return an empty query-history page when the requested offset is at the platform maximum, instead of panicking on an overflowing offset+limit (#523).
- Mount the PostgreSQL 18 sample source volume at `/var/lib/postgresql` so the optional PostgreSQL quickstart overlay initializes instead of exiting on the old data path (#520).
- Report Oracle columns marked nullable by the catalog as nullable in table descriptions (#529).
- Honor the configured PostgreSQL schema in MCP table discovery when table authorization is disabled (#493).
- Preserve binary and float column types across object SQL derived queries and paginated result encoding (#528).
- Preserve exact signed 64-bit integer bind parameters received by MCP over HTTP and stdio (#486).
- Include the selected connector type when creating a source from the management UI and report unsuccessful connection probes as failures (#484, #485).
- Update automatically filled ports when switching connectors while preserving operator-entered values (#501).
- Recover the data source list when the current page disappears after another operator removes sources, by loading the last valid page instead of showing an empty state (#502).
- Refuse unsafe fallback counts for DISTINCT and other cardinality-changing query shapes when an exact derived count is unavailable (#492).
- Verify supported preview.1 and preview.2 source archives and matching images with the current recovery helper for encrypted backup and fresh restore without a Git checkout (#489, #817). The helper bundled in an older release does not acquire this support automatically.
- Refresh the source list when Enter is pressed in the management UI token field.
- Reject invalid MCP URL ports during DeepSeek client validation (#594).
- Retry the management UI connector catalog on Refresh and when Add is opened after a temporary `/api/v1/database/types` failure, instead of requiring a page reload (#591).
- Reject malformed OIDC issuer URLs in MCP onboarding doctor checks (#564).
- Allow the `X-Correlation-ID` request header in CORS preflight responses and expose the returned header to cross-origin browser clients (#593).

## [v2.1.0-preview.1] - 2026-11-11

### Added
- Add configurable, bounded process-wide query and active-stream capacity with defaults aligned to the measured four-way, two-tenant profile (#451).
- Add explicit pagination or streaming selection to MCP execute_sql_query and candidate-matched page-mutation outcomes to the public REST/MCP reference acceptance (#455).
- Add tag-gated GHCR Preview image publishing with digest-pinned Compose startup, SQLGlot notices, SBOM and provenance (#442).
- Add idempotent self-hosted MCP initialization, a bounded management-token helper, and a local profile doctor (#445).
- Add age-encrypted current-profile backup verification and fresh-checkout restore preparation, bound to an OCI source-revision label (#452).
- Publish a provider-neutral Data Fabric Agent Skill for schema-aware, read-only queries and bounded result retrieval, with an official format-validation check in CI (#182).

- Bundle unmodified Go module license and notice materials for the shipped server and replica-ingress binaries, with a deterministic SHA-256 manifest (#442).
- Add a guided first authorized query, copyable remote MCP setup, and second-application reuse path to the embedded source-management UI (#446).

### Changed
- Preserve the HTTP X-Correlation-ID response header in management UI errors when the standardized response body omits a correlation ID (#446).

### Fixed
- Validate values standardized as UUID and reject malformed strings and byte slices instead of passing them through unchanged (#144).

## [v2.0.0] - 2026-10-21

### Added
- Generate a shared connector support catalog for the database type APIs and documentation, separating registration from verification and reporting server versions when a driver can detect them (#18).
- Map a restricted, read-only SQL subset to native MongoDB find/count operations, with ping, streaming, pagination, cancellation, and explicit support limits (#17).
- Verify the S3 CSV query path through bounded gateway batch execution (#16).
- Complete the small-workload baseline in #44 with a reproducible PostgreSQL gateway benchmark, result-equivalence checks, latency samples, per-request CPU and Go allocation measurements, peak RSS, and raw CSV results.
- Keep common read-only SQL validation on the in-process parser and use SQLGlot as a dialect-aware fallback for syntax it cannot parse.
- Persist identity-aware REST and MCP access events, provide admin-filtered audit review, and prune records according to configurable retention (#220).
- Validate remote MCP access tokens through a configured OIDC issuer and JWKS, including issuer, audience, time, and scope checks, with verified identity propagated into authorization (#217).
- Package the optional SQL dialect translation runtime in the container with timeout, cancellation, concurrency, and input/output bounds (#212).
- Bind native SQL parameters consistently through query and fetch batches for REST and MCP requests (#21).

### Changed
- Inject the driver registry into connection pools so DSN generation, connection opening, pagination, and token capability lookups share one dependency (#14).
- Use one consistent wire representation for query rows in regular, paginated, and streaming responses (#123).
- Report exact result counts only when the source query can provide a reliable count (#23).

### Fixed
- Mark incomplete HDFS format adapters explicitly unsupported until their unified query path is complete (#112).
- Emit valid decimal rate-limit headers and an accurate rate-limit response message (#101).
- Honor configured HTTP bind addresses and metadata database DSN/TLS options, and reject unsafe metadata scan targets (#127, #143, #122).
- Honor connection-pool idle timeouts and close server resources during graceful shutdown (#116, #32).

- Stop advertising Apache Ozone source types whose object client operations are placeholders; reject their configuration and document the unsupported operation set (#110).
- Align the container runtime and documentation on Go 1.26.1, port 8080, and a non-root application user; add a reproducible Docker build/run example and CI image smoke test (#30).
- Validate required startup settings, ports, query execution mode, and HTTP server limits before database initialization; reject malformed MCP listener ports and document fail-closed schema migration behavior (#31).
- Add a regression test proving row scan failures close the active stream and remove its continuation session (#27).
- Generate dialect-correct second-page SQL for SQL Server and Oracle; add connection recovery, concurrent close, pagination, and COUNT rewrite regression coverage (#34).

### Security
- Query API errors now use stable public messages and keep submitted SQL, query-history SQL, and backend error details out of responses; detailed failures are recorded in structured server logs (#29).

### Added
- Root-level contribution, conduct, security, and support guides, plus structured issue and pull request templates.
- A maintainer release checklist and CI status badges across the README editions.
- Expose HTTP and query metrics at an admin-protected Prometheus `/metrics` endpoint with bounded labels (#106).
- Select pagination or streaming in auto mode from request shape, result limits, batch size, and driver capabilities; include the actual mode in fetch responses (#26).

### Changed
- Map all service configuration paths to uppercase underscore-separated environment variables, retaining `DATABASE_NAME` and `JWT_SECRET` compatibility aliases.
- Replaced expired calendar phases with a stage-based roadmap and observable completion gates.
- Documented current release automation and the container packaging limitation.

### Fixed
- Close expired streaming SQL rows before evicting their sessions; bind cleanup and shutdown to the HTTP/MCP service lifecycle and log close failures.
- Preserve application error codes and HTTP statuses when errors are wrapped with additional context.
- Honour the HTTP status set with `ErrorBuilder.WithStatus`: `GetErrorStatus` now returns it instead of always deriving the status from the error code.

### Security

- Data sources are now access-controlled per caller (#9): records carry `ownerId`/`tenantId` stamped from the JWT, queries and management operations enforce owner/tenant/admin permissions, and the JWT gains an optional `tenantId` claim.
  - **Behavior change**: non-admin callers receive a uniform `403 DATASOURCE_ACCESS_DENIED` for missing *and* foreign data sources on every management endpoint and `/fetch` (admins keep `404`), so data source existence can no longer be probed.
  - **Behavior change**: pagination/streaming continuation is bound to the session's creator; another user's token gets `404 QUERY_SESSION_UNAVAILABLE`.
  - **Behavior change**: Bearer scheme matching is case-insensitive; JWT identity uses the standard `sub` claim (userId-only tokens remain supported), and only HS256 tokens are accepted.
  - **Behavior change**: data source names are unique per tenant instead of globally; the old global unique index is dropped at startup. Legacy rows without ownership metadata are accessible only to administrators; regular users cannot claim them.
  - `/api/v1/database/health` and `/api/v1/database/connections/stats` require the `admin` role when authentication is enabled.
  - Fixed `RequireRole`/`RequireAnyRole`: the composed role check previously ran *after* the route handler (the inner `RequireAuth` advanced the chain), so any valid token reached the handler and the 403 body was appended to the handler's response. Role checks now run before the handler.
  - MCP retains administrator-equivalent access for trusted local stdio clients. Issue #185 adds remote Streamable HTTP with per-request Bearer JWT verification, owner/tenant authorization, and HTTPS deployment requirements; deployments issue short-lived JWTs from a trusted identity source. Anyone holding the signing secret can assert user, tenant, and role claims.
- Data-source sessions are now opened read-only where the engine supports it (#20), adding database-side defense-in-depth on top of application-layer SELECT validation.
  - MySQL-protocol engines (mysql, mariadb, tidb, oceanbase_mysql, tdsql, gbase_8s/8t) run `SET SESSION TRANSACTION READ ONLY` on every pooled connection; PostgreSQL-protocol engines (postgresql, gaussdb_*, kingbasees, opengauss, oscar) receive `default_transaction_read_only=on`.
  - **Behavior change**: engines that reject the init statement or parameter fail connection creation instead of silently continuing (fail-closed). If an engine version rejects it, opt out per data source with `additionalProps: {enforce_read_only: false}`.
  - `security.enforce_read_only` (default `true`) cannot be disabled in `release` mode. Doris, StarRocks, Hologres, and Redshift are excluded pending live verification; they keep SQL validation only — see `docs/readonly-access.md` for the matrix and a least-privilege account cookbook.
  - `POST /api/v1/database/test-connection` now reports `readOnlyEnforced` and warns when the account holds write or administrative privileges; `validate-config` warns for types without database-side enforcement.
  - The SQL validator now also rejects filesystem/administrative functions reachable from a SELECT (`pg_read_file`, `lo_import`, `dblink`, `pg_sleep`, ...).
- `configs/config.yaml` is no longer tracked by git: it contained real credentials in the repository history. Copy `configs/config.yaml.example` (placeholders only) for local setup, and keep real secrets out of the file.
  - Back up your local `configs/config.yaml` before pulling this change (`cp configs/config.yaml ~/config.yaml.bak`); git will otherwise delete or conflict with it.
  - `DATABASE_USERNAME`, `DATABASE_PASSWORD`, and `JWT_SECRET` now actually override the config file, matching the documentation.
  - The published image no longer contains a config file: the container now defaults to port 8080 with authentication enabled. Inject `DATABASE_*` and `JWT_SECRET` explicitly when deploying.
- The server now fails closed on insecure authentication settings: `release` mode refuses to start with authentication disabled, and enabled authentication requires a `jwt_secret` that is set, not a known placeholder, and at least 32 bytes long. The built-in default JWT secret is removed.
  - **Breaking**: any deployment relying on the removed default secret — in any mode — must set `JWT_SECRET` (or `jwt_secret` in the config) before upgrading; startup then fails with instructions instead of accepting a forgeable secret.
- `/api/v1/fetch` (POST and the subsequent-batch GET) now always requires a valid Bearer token, regardless of `security.enable_auth`. The endpoints were previously mounted outside the auth middleware group and accepted anonymous requests even with authentication enabled.
  - **Breaking**: fetch clients that send no Bearer token now receive 401. `security.enable_auth` now only controls the data-source management API.
  - **Breaking**: `security.jwt_secret` is now validated whenever the HTTP server runs — previously only with `security.enable_auth: true` — because the fetch API always authenticates. Deployments without a valid secret, including `enable_auth: false`, refuse to start instead of authenticating with a forgeable one.
  - Route-level regression tests cover fetch exposure under both auth configurations; `test_fetch_api.sh` reads its Bearer token from `FETCH_TOKEN`.

### Streaming Query Updates

#### Changed
- `ExecuteQuery` now prefers establishing a backend streaming cursor when supported. Returns the first batch of rows and a `nextUri` to continue the stream.
- Added `/fetch` POST and `/fetch/{query_id}/{slug}/{token}` GET endpoints for explicit batch/streaming retrieval.
- `QueryResponse` and `FetchQueryResponse` now include `nextUri` to indicate continuation URIs for streaming sessions.
- Added server-side `QuerySession` management to hold streaming cursors (`Rows`) and cancellation handles.
- OpenAPI spec updated: `specs/001-phase1-enhanced-single-source/contracts/openapi.yaml` now documents `/fetch` endpoints and `FetchQueryRequest`/`FetchQueryResponse` schemas.
- README updated with streaming usage examples and new `query.prefer_streaming` configuration documentation.
- `FETCH_API_USAGE.md` updated: example requests now use `batch_size` (snake_case) to match API model.
- `test_fetch_api.sh` updated to use `batch_size` in JSON payloads.

#### Added
- `CHANGELOG.md` (this file).

#### Notes
- The streaming behavior is configurable via `query.prefer_streaming` (default `true`). When `prefer_streaming` is `true` and the backend does not support streaming, queries will fail; set it to `false` to allow automatic fallback to LIMIT/OFFSET continuation.
- Sessions have a default TTL and are subject to server-side cleanup; clients should exhaust or explicitly complete streams when possible.

## [v1.0.0] - 2025-12-23 - Initial Release

### Added
- **Core Framework**: Initial multi-database proxy gateway implementation
- **Basic Database Support**: MySQL, MariaDB, PostgreSQL, Oracle support
- **Query Routing**: UUID-based data source identification and routing
- **Security Features**: SQL injection prevention, JWT authentication, rate limiting
- **API Endpoints**: Basic query and data source management APIs
- **Documentation**: Initial README and project structure

## [v1.1.0] - 2025-12-24 - Phase 1: Enhanced Single-Source Capabilities

### Added
- **Data Lake & Warehouse Support**: Added Apache Iceberg, Delta Lake, Apache Hudi table formats
- **Cloud Data Warehouses**: Added Snowflake, Databricks, Redshift, BigQuery connectors
- **OLAP Engines**: Added ClickHouse, Doris, StarRocks, Druid drivers
- **Object Storage Integration**: Added S3, MinIO, OSS, COS, Azure Blob clients
- **Distributed Storage**: Added HDFS support and initial Apache Ozone driver scaffolding (not an end-to-end supported connector)
- **File Formats**: Added Parquet, ORC, Avro, CSV, JSON file readers
- **Domestic Database Support**: Added OceanBase, TiDB, TDSQL, GaussDB drivers
- **Chinese Databases**: Added DaMeng, KingbaseES, GBase, Oscar, OpenGauss support
- **Streaming Query Capability**: Added streaming query functionality with configurable fallback

## [2026-01-05 to 2026-01-12] - Core Framework Enhancements

### Added
- **Additional Data Sources**: Added support for Hive, SQL Server, Hologres, MongoDB, MaxCompute
- **OLAP Framework Support**: Enhanced OLAP engine integration
- **Query Strategies**: Implemented streaming query and pagination query strategies with configuration options

### Fixed
- **Code Framework**: Resolved multiple framework issues and compilation failures
- **Oracle Pagination**: Adjusted Oracle pagination SQL
- **URL Handling**: Improved connectUrl acquisition and connection string handling
- **Streaming Query**: Fixed streaming query exceptions and token refresh issues

## [2026-01-16] - Documentation Structure Optimization

### Changed
- Updated license information in README to reflect actual Apache 2.0 license instead of incorrect MIT license
- Modified license badge in README to show correct Apache 2.0 license

### Added
- Created comprehensive documentation structure with dedicated files:
  - `docs/api_usage.md` - API usage examples and guidelines
  - `docs/architecture.md` - System architecture overview
  - `docs/configuration.md` - Configuration options and parameters
  - `docs/contributing.md` - Contribution guidelines
  - `docs/development.md` - Development practices and driver framework details
  - `docs/roadmap.md` - Project roadmap and phase information
  - `docs/refactoring_guide.md` - Refactoring recommendations and implementation steps

### Removed
- Deleted redundant documentation files:
  - `CLAUDE.md` - Autogenerated template with no substantial content
  - `DRIVER_FRAMEWORK.md` - Content migrated to `docs/development.md`
  - `FETCH_API_USAGE.md` - Content migrated to `docs/api_usage.md`
  - `PROJECT_STRUCTURE_ANALYSIS.md` - Content migrated to `docs/refactoring_guide.md`
