# Data Fabric · Open-source Data Access Layer for AI Agents

Register each database, warehouse or file source once. Give each agent or app its own read-only access over **MCP or REST**. Database credentials stay with the self-hosted gateway.

[Quick start / 快速开始](#quick-start) · [Deploy](#quick-deploy) · [Connectors](docs/data-source-support.md) · [Permissions preview](#permissions-preview) · [Website](https://datafabric.semovix.com/en/)

<a name="product-overview-video"></a>

[![Watch the product overview. Data Fabric connects databases, warehouses and files to agents and apps.](assets/gateway-tour-en.svg)](https://scrimba.com/explain/guide0f5v746fn?fullscreen=1)

## Quick start

<details>
<summary><strong>简体中文 · 接入与部署</strong></summary>

- 在 WorkBuddy 专家市场搜索「数据连接与多源分析」，授权后问「列出我能访问的数据源」。[看 1 分钟实操](https://datafabric.semovix.com/media/workbuddy-zh-qhd.mp4)
- 其他助手可通过 [MCP](MCP_SERVER.md) 接入，自研应用可调用 [REST](docs/api_usage.md#execute-a-query)。
- 下方命令会启动临时网关，验证两个租户的访问差异。要保留服务，请看[快速部署](#quick-deploy)。

[中文产品视频](https://scrimba.com/explain/guide078dm0nba?fullscreen=1) · [中文权限演示](https://datafabric.semovix.com/media/permissions-2.2-preview-1-zh.mp4) · [中文安装指南](docs/releases/v2.1.0-install-zh.md) · [完整中文说明](README_zh.md)

</details>

Run the [tenant isolation demo](deploy/sqlite/DEMO.md) from the repository root on Linux with Docker Engine, Compose 2.24.4+, Python 3.10+ and OpenSSL.

```sh
python3 scripts/sqlite/demo.py
```

Alice reads three sample orders. Bob runs the same query from another tenant and gets denied. The demo cleans up when it finishes. No model key needed.

- **WorkBuddy** · Find “数据连接与多源分析” in the Expert marketplace, authorize the connector and ask “Which data sources can I access?” [Watch the 1-minute walkthrough](https://datafabric.semovix.com/media/workbuddy-en-qhd.mp4)
- **MCP** · [Codex](docs/agent-skill.md#codex) · [Claude Code](docs/mcp-deployment.md#claude-code) · [Other clients](MCP_SERVER.md)
- **Custom apps** · [REST query](docs/api_usage.md#execute-a-query) · [DeepSeek function calling](examples/deepseek-agent/README.md)

## Quick deploy

**Local development** · To keep the gateway running, use the same prerequisites plus `curl`. Start the experimental SQLite/Core profile from the repository root.

```sh
cd deploy/sqlite
python3 ../../scripts/sqlite/init.py
docker compose -p data-fabric-sqlite up --build -d --wait
curl -fsS http://127.0.0.1:8080/health
```

Once healthy, [register a read-only source](docs/data-source-management-ui.md) and [connect a local MCP client](docs/performance/sqlite-first-use.md). Try “Show the first five order IDs.” The default ports 8080 and 8443 only accept local connections.

<details>
<summary>First use · Local token, connection and shutdown</summary>

In `deploy/sqlite`, create a 15-minute local test token and check the sources available to this identity. An empty list is normal on first use.

```sh
DF_TOKEN="$(python3 ../../scripts/mcp/onboard.py token --directory . --user local-operator --tenant local)"
curl -fsS -H "Authorization: Bearer $DF_TOKEN" http://127.0.0.1:8080/api/v1/datasources
```

1. Use the token at `http://127.0.0.1:8080/ui/` and register a test source with a read-only database account. Keep tokens and database passwords out of chat.
2. Follow the [local client guide](docs/performance/sqlite-first-use.md) to connect to `https://localhost:8443/mcp`, trust `tls/tls.crt` and use the same token. You can also [query over REST](docs/api_usage.md#execute-a-query). Replace the example orders with a table and fields you can access.
3. From the same directory, run `docker compose -p data-fabric-sqlite down` to stop the services and keep the metadata. Protect `.env` and your keys. If ports conflict, change `API_PORT` and `MCP_HTTPS_PORT` in `.env` before startup and adjust the URLs above.

</details>

**Stable release** · [Install v2.1.0](docs/releases/v2.1.0-install.md) · [Build from source](docs/gateway-guide.md#run-from-source) · [HTTPS and OIDC for remote MCP](docs/mcp-deployment.md)

## Permissions preview

**[v2.2.0-preview.1](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.2.0-preview.1)** · In this self-hosted example, a support agent can read IDs for shipped orders. If the agent also requests order amounts, the gateway denies the entire query. Revoking access blocks the next page. The quick start above tests tenant isolation separately.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/data-fabric-policy-en-dark.gif">
  <img src="assets/data-fabric-policy-en.gif" width="960" alt="Sample orders. The agent can read shipped order IDs. A query including the amount is denied. After revocation the original cursor cannot fetch the next page.">
</picture>

[Configure table, row and column access](docs/security/table-level-authorization.md) · [Request and revoke temporary access](docs/security/temporary-access.md) · [Test two agents on one source](docs/validation/agent-access-check.md)

**Try it in WorkBuddy** · Ask “Show only the order IDs for shipped orders.” Confirm the source, table and scope. This one-time query returns up to five rows within your existing permissions and leaves your access unchanged. [Watch the walkthrough](https://datafabric.semovix.com/media/permissions-2.2-preview-1-en.mp4)

## Capabilities

The gateway checks identity, source access and read-only SQL, then enforces configured policies before returning results.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/query-path-en-dark.svg">
  <img src="assets/query-path-en.svg" width="960" alt="Agents and apps send queries over MCP or REST. Data Fabric checks identity and permissions, sends authorized read-only SQL to a source and returns the allowed results.">
</picture>

- Built-in drivers connect to [MySQL, PostgreSQL and other sources](docs/data-source-support.md). For cross-source joins, add a [federation engine such as Trino](docs/gateway-guide.md#sql-and-cross-source-queries).
- Use [audit events](docs/security/audit-events.md) to trace allowed and denied requests. Row filters and temporary approvals are opt-in and have been tested on PostgreSQL and MySQL.

## Resources

[Gateway guide](docs/gateway-guide.md) · [MCP tools](docs/mcp-tools.md) · [SQL translation](SQL_TRANSLATION_FEATURES.md) · [Roadmap](docs/roadmap.md) · [Contribute](CONTRIBUTING.md) · [Security](SECURITY.md) · [Apache 2.0](LICENSE)
