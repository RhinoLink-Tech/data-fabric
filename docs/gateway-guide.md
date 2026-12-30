# Data Fabric gateway guide

[Back to the README](../README.md) · [简体中文](gateway-guide-zh.md)

## Choose a setup

- **Try a query locally.** The [disposable demo](../deploy/sqlite/DEMO.md) uses SQLite for gateway metadata and PostgreSQL for sample orders. It checks tenant isolation over REST and MCP. No external identity provider is required.
- **Deploy a release.** Select a [published release](https://github.com/RhinoLink-Tech/data-fabric/releases) and use the image digest in its installation guide. The [v2.1.0 guide](releases/v2.1.0-install.md) runs separate REST and MCP processes on one `linux/amd64` host with shared MySQL metadata. See the [operating limits](roadmap.md#current-operating-limits) before sizing a deployment.
- **Develop locally.** [Run from source](#run-from-source) to change the gateway or a driver.

For the v2.1.0 image, install Docker Engine 24+, Compose 2.24+, Python 3, OpenSSL, `curl`, `tar` and `sha256sum`. The host needs neither Go nor third-party Python packages. For [remote MCP](mcp-deployment.md), provide trusted HTTPS and an OIDC issuer that issues tokens for the configured audience and `data-fabric.query` scope. The REST management JWT and MCP access token are separate credentials.

## Run from source

Use Go 1.26.1+, Python 3 and a reachable MySQL metadata database. The gateway must also be able to reach the sources you register. From the repository root, install the pinned SQLGlot parser used for read-only checks and SQL translation, then create the configuration if needed.

```bash
python3 -m venv .venv
. .venv/bin/activate
python -m pip install -r requirements-sql-translation.txt
go mod download
test -e configs/config.yaml || cp configs/config.yaml.example configs/config.yaml
```

Set the MySQL metadata fields in `configs/config.yaml`. For a new installation, generate the JWT secret with `openssl rand -hex 32` and the credential key with `openssl rand -base64 32`. Store them in a secret manager and inject them as shown below. Replace the placeholders before starting. Keep the same keyring across restarts so the gateway can decrypt saved credentials.

```bash
export SECURITY_JWT_SECRET="<stable secret of at least 32 bytes>"
export DATA_FABRIC_CREDENTIAL_ACTIVE_KEY_ID=dev-v1
export DATA_FABRIC_CREDENTIAL_KEYS='{"dev-v1":"<base64-encoded 32-byte key>"}'
go run ./cmd/server
```

Check `GET /health` on the configured REST address. Follow the [configuration guide](configuration.md) for server settings and [secret management](configuration.md#secret-management) for the API token.

## Connect a source and query it

1. Check the [connector catalog](data-source-support.md), [version policy](connector-version-policy.md) and [Ozone status](ozone-support.md). A driver can be registered before end-to-end verification. Check the tested version and whether the evidence comes from a live system or a fixture. An empty range means compatibility is unknown.
2. Register a read-only database account through the [management UI](data-source-management-ui.md) at `/ui/` or `POST /api/v1/datasources`. Test the connection in the UI before saving. See the [API guide](api_usage.md) for TLS options for PostgreSQL, openGauss, MySQL, MariaDB and TiDB.
3. Use the returned source ID in [`POST /api/v1/fetch`](api_usage.md#execute-a-query). Queries and subsequent pages require a Bearer JWT. Only the original caller can continue the query. See [result semantics](query-result-semantics.md) for pagination and streaming.
4. Connect an assistant using [MCP](../MCP_SERVER.md), the [Codex and WorkBuddy skill](agent-skill.md) or the [DeepSeek example](../examples/deepseek-agent/README.md).

## Control access

The gateway checks [source ownership and tenant access](configuration.md#data-source-authorization) first. To restrict a reader to a subset of the source, follow the [permissions preview](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.2.0-preview.1) and [table, column and row policy guide](security/table-level-authorization.md). Policies require explicit configuration. Check the [row-filter requirements](security/table-level-authorization.md#gateway-row-rules-for-postgresql-and-mysql) for your connector.

For time-limited grants, see [requests, approval and revocation](security/temporary-access.md). Verify access with both an allowed and a denied request. After revocation, retry a previously issued cursor and review the [redacted audit events](security/audit-events.md).

## SQL and cross-source queries

The standard executable includes drivers for single-source queries. Submit native read-only SQL or set `sourceDialect` for translation within the [SQL v1 matrix](../SQL_TRANSLATION_FEATURES.md). The shared profile covers common `SELECT` queries, joins, aggregation and pagination. Check engine-specific functions, CTEs and windows separately.

For a query spanning catalogs, register a federation engine such as Trino, Presto or OpenLooKeng. The engine plans and executes the cross-catalog query. The [Trino 484 integration checks](validation/trino-integration.md) cover the listed REST and MCP queries, timeouts, recovery and errors only for the tested setup. See the [architecture](architecture.md) for the data path.

## Observe and troubleshoot

Prometheus scrapes `/metrics` with an administrator Bearer JWT. See [observability](observability.md) for request limits, latency, pool health and audit write failures. The [PostgreSQL benchmark](performance/postgres-gateway-benchmark.md) measures gateway overhead on synthetic data. The [deployment footprint](performance/deployment-footprint.md) reports local resource use. Size your own workload separately.

- **Walkthroughs** · [Product transcript](media/product-overview/transcript.en.md) · [WorkBuddy setup in Chinese](../integrations/workbuddy/QUICKSTART-zh.md)
- **Evidence and scope** · [First deployment profile](product/first-adopter-profile.md) · [External evaluation](https://github.com/RhinoLink-Tech/data-fabric/issues/458) · [Roadmap](roadmap.md) · [Earlier delivery plan](plans/gateway-delivery.md#productization-program)
- **Project** · [Development](development.md) · [Contributing](../CONTRIBUTING.md) · [Security](../SECURITY.md) · [Support](../SUPPORT.md) · [License](../LICENSE)
