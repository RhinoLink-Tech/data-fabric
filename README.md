# Data Fabric · Control what AI agents can read

[简体中文](README_zh.md) · [Website](https://datafabric.semovix.com/en/) · [Quick start](#quick-start) · [Quick deploy](#quick-deploy) · [Permissions demo](https://datafabric.semovix.com/en/#permissions) · [Product video](#product-overview-video)

Data Fabric is a self-hosted, read-only data gateway. Agents can query the same source over **MCP or REST** with different permissions. Database passwords stay with the gateway.

**A support agent only needs shipped order IDs. What if it asks for amounts too?** In this [permissions preview](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.2.0-preview.1) example, the gateway rejects the entire query. Revoke access and the original cursor can no longer fetch the next page.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/data-fabric-policy-en-dark.gif">
  <img src="assets/data-fabric-policy-en.gif" width="960" alt="Sample orders. The agent can read shipped order IDs. A query including the amount is denied. After revocation the original cursor cannot fetch the next page.">
</picture>

## Quick start

**Connect your agent.** Follow the guide for [WorkBuddy (中文)](integrations/workbuddy/QUICKSTART-zh.md), [Codex](docs/agent-skill.md#codex), [Claude Code](docs/mcp-deployment.md#claude-code) or [another MCP client](MCP_SERVER.md). Once connected and authorized, ask “Which data sources can I access?”

**Build your own app.** [Query over REST](docs/api_usage.md#execute-a-query) or see how the [DeepSeek example](examples/deepseek-agent/README.md) turns model requests into MCP tool calls.

**Test tenant isolation locally.** Check the [Linux prerequisites](deploy/sqlite/DEMO.md), then run this command from the repository root.

```sh
python3 scripts/sqlite/demo.py
```

Alice sees three sample orders. Bob runs the same query from another tenant and gets denied. The [local demo](deploy/sqlite/DEMO.md) builds the gateway and cleans up temporary data. No model key is needed. The animation above uses a separate [row and column policy](docs/security/table-level-authorization.md).

## Quick deploy

**Local development.** Use Linux with Docker Engine, Compose 2.24.4+, Python 3.10+, OpenSSL and `curl`. From the repository root, start the experimental SQLite/Core gateway. It stays running in the background and listens only on local ports 8080 and 8443.

```sh
cd deploy/sqlite
python3 ../../scripts/sqlite/init.py
docker compose -p data-fabric-sqlite up --build -d --wait
curl -fsS http://127.0.0.1:8080/health
```

Once you see `"status":"healthy"`, [register a read-only source](docs/data-source-management-ui.md), connect your agent to the local MCP server and ask “Show me the first five orders, just the order IDs.”

<details>
<summary>First use · Get a local token, connect a source, query it and stop the gateway</summary>

In `deploy/sqlite`, create a 15-minute local test token and check the sources available to this identity. An empty list is normal on first use.

```sh
DF_TOKEN="$(python3 ../../scripts/mcp/onboard.py token --directory . --user local-operator --tenant local)"
curl -fsS -H "Authorization: Bearer $DF_TOKEN" http://127.0.0.1:8080/api/v1/datasources
```

1. Use the token at `http://127.0.0.1:8080/ui/` and register a test source with a read-only database account. Keep tokens and database passwords out of chat.
2. Follow the [local client guide](docs/performance/sqlite-first-use.md) to connect to `https://localhost:8443/mcp`, trust `tls/tls.crt` and use the same token. You can also [query over REST](docs/api_usage.md#execute-a-query). Replace the example orders with a table and fields you can access.
3. From the same directory, run `docker compose -p data-fabric-sqlite down` to stop the services and keep the metadata. Protect `.env` and your keys. If ports conflict, change `API_PORT` and `MCP_HTTPS_PORT` in `.env` before startup and adjust the URLs above.

</details>

**Stable deployment.** [Install v2.1.0](docs/releases/v2.1.0-install.md) using the pinned image and MySQL metadata. Release-mode remote MCP requires HTTPS and OIDC. [Run from source](docs/gateway-guide.md#run-from-source) · [Check connector support](docs/data-source-support.md)

## Capabilities

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/query-path-en-dark.svg">
  <img src="assets/query-path-en.svg" width="960" alt="Agents and apps send queries over MCP or REST. Data Fabric checks identity and permissions, sends authorized read-only SQL to a source and returns the allowed results.">
</picture>

The gateway checks the caller’s identity, source access, read-only SQL and configured policies. Built-in drivers handle single-source queries. For cross-source joins, connect a [federation engine such as Trino](docs/gateway-guide.md#sql-and-cross-source-queries).

- **Limit what an agent sees.** Configure [table, row and column access](docs/security/table-level-authorization.md) in the self-hosted preview. Row filters and [time-limited approvals](docs/security/temporary-access.md) are opt-in and have been tested on PostgreSQL and MySQL.
- **Trace a request.** Check [audit events](docs/security/audit-events.md) to see who queried a source and why the gateway allowed or denied the request.

## Product overview video

[English overview](https://scrimba.com/explain/guide0f5v746fn?fullscreen=1) · [中文介绍](https://scrimba.com/explain/guide078dm0nba?fullscreen=1) · [WorkBuddy permissions walkthrough](https://datafabric.semovix.com/en/#permissions) · [Try a cross-source query](https://datafabric.semovix.com/en/#query-demo)

## Docs and contributing

[Gateway guide](docs/gateway-guide.md) · [MCP tools](docs/mcp-tools.md) · [SQL translation](SQL_TRANSLATION_FEATURES.md) · [Roadmap](docs/roadmap.md) · [Contribute](CONTRIBUTING.md) · [Security](SECURITY.md) · [Apache 2.0](LICENSE)
