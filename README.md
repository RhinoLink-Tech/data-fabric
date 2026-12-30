# Data Fabric · Control what AI agents can read

Data Fabric lets agents query the same database with different permissions over **MCP or REST**. The self-hosted gateway keeps database passwords out of prompts and runs read-only SQL.

[Quick start / 快速开始](#quick-start) · [Deploy](#quick-deploy) · [Video](#resources) · [Website](https://datafabric.semovix.com/en/)

[Permissions preview](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.2.0-preview.1) · A support agent can read shipped order IDs. The gateway blocks amounts and stops pagination after revocation.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/data-fabric-policy-en-dark.gif">
  <img src="assets/data-fabric-policy-en.gif" width="960" alt="Sample orders. The agent can read shipped order IDs. A query including the amount is denied. After revocation the original cursor cannot fetch the next page.">
</picture>

## Quick start

<details>
<summary><strong>简体中文 · 接入与部署</strong></summary>

- **WorkBuddy**　在专家市场搜索「数据连接与多源分析」，授权后问「列出我能访问的数据源」。
- **其他助手和应用**　连接 [Codex](docs/agent-skill-zh.md#codex)、[Claude Code](docs/mcp-deployment.md#claude-code) 或[其他 MCP 客户端](MCP_SERVER.md)。自研应用可用 [REST](docs/api_usage.md#execute-a-query)。
- **本地体验**　在 Linux 上从仓库根目录运行下方命令，可验证跨租户访问限制。试完自动清理。要保留服务，按[快速部署](#quick-deploy)启动。

[中文权限演示](https://datafabric.semovix.com/#permissions) · [中文安装指南](docs/releases/v2.1.0-install-zh.md) · [完整中文文档](README_zh.md)

</details>

Run the [tenant isolation demo](deploy/sqlite/DEMO.md) from the repository root on Linux with Docker Engine, Compose 2.24.4+, Python 3.10+ and OpenSSL.

```sh
python3 scripts/sqlite/demo.py
```

Alice sees three sample orders. Bob, in another tenant, gets denied. The demo cleans up after itself. The [row and column rules](docs/security/table-level-authorization.md) shown above are a separate example.

- **WorkBuddy** — Find the “数据连接与多源分析” Expert, authorize it and ask “Which data sources can I access?”
- **MCP** — Connect [Codex](docs/agent-skill.md#codex), [Claude Code](docs/mcp-deployment.md#claude-code) or [another client](MCP_SERVER.md).
- **Custom apps** — [Query over REST](docs/api_usage.md#execute-a-query) or use the [DeepSeek function-calling example](examples/deepseek-agent/README.md).

## Quick deploy

To keep a local gateway running, use the same prerequisites plus `curl`. Start the experimental SQLite/Core profile from the repository root.

```sh
cd deploy/sqlite
python3 ../../scripts/sqlite/init.py
docker compose -p data-fabric-sqlite up --build -d --wait
curl -fsS http://127.0.0.1:8080/health
```

Once `healthy`, [add a read-only source](docs/data-source-management-ui.md) and [connect a client](docs/performance/sqlite-first-use.md). Ports 8080 and 8443 are local only.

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

[Install stable v2.1.0](docs/releases/v2.1.0-install.md) · [Build from source](docs/gateway-guide.md#run-from-source) · [Remote MCP with HTTPS and OIDC](docs/mcp-deployment.md)

## Capabilities

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/query-path-en-dark.svg">
  <img src="assets/query-path-en.svg" width="960" alt="Agents and apps send queries over MCP or REST. Data Fabric checks identity and permissions, sends authorized read-only SQL to a source and returns the allowed results.">
</picture>

- **Query your data.** Connect [MySQL, PostgreSQL and other sources](docs/data-source-support.md) directly. For cross-source joins, add a [federation engine such as Trino](docs/gateway-guide.md#sql-and-cross-source-queries).
- **Limit access.** Configure [table, row and column permissions](docs/security/table-level-authorization.md) in the self-hosted preview. Row filters and [time-limited approvals](docs/security/temporary-access.md) are opt-in and have been tested on PostgreSQL and MySQL.
- **Trace requests.** Check [audit events](docs/security/audit-events.md) to see who accessed a source and why a request was allowed or denied.

## Resources

<a name="product-overview-video"></a>

**Videos** · [English overview](https://scrimba.com/explain/guide0f5v746fn?fullscreen=1) · [中文介绍](https://scrimba.com/explain/guide078dm0nba?fullscreen=1) · [WorkBuddy permissions walkthrough](https://datafabric.semovix.com/en/#permissions)

**Docs** · [Interactive demo](https://datafabric.semovix.com/en/#query-demo) · [Gateway](docs/gateway-guide.md) · [MCP tools](docs/mcp-tools.md) · [SQL translation](SQL_TRANSLATION_FEATURES.md)

**Project** · [Roadmap](docs/roadmap.md) · [Contribute](CONTRIBUTING.md) · [Security](SECURITY.md) · [Apache 2.0](LICENSE)
