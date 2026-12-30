# Data Fabric · Control what AI agents can read

<details>
<summary><strong>简体中文</strong> · 快速接入、部署与权限演示（点击展开）</summary>

<!-- Keep this section in sync with README_zh.md, starting at the website link. -->

[官网](https://datafabric.semovix.com/) · [快速使用](#快速开始) · [快速部署](#快速部署) · [权限演示](https://datafabric.semovix.com/#permissions) · [产品介绍](#产品能力讲解视频)

Data Fabric 是可自托管的只读数据网关。多个 Agent 可通过 **MCP 或 REST** 查询同一数据源，各自只能读取获准的数据，无需持有数据库密码。

**只允许客服助手看已发货的订单号，它还能查金额吗？** 在这个[权限预览版](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.2.0-preview.1)示例中，网关会拒绝包含金额的查询。撤权后，助手也无法用原来的游标读取下一页。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/data-fabric-policy-zh-dark.gif">
  <img src="assets/data-fabric-policy-zh.gif" width="960" alt="合成订单示例。仅返回已发货订单的订单号。加查金额时整条请求被拒。撤权后旧游标不能继续翻页。">
</picture>

## 快速开始

**在 WorkBuddy 中使用**　在专家市场搜索「数据连接与多源分析」，打开[专家](integrations/workbuddy/QUICKSTART-zh.md)并按提示授权连接器，然后问「列出我能访问的数据源」。

**连接其他 AI 助手**　将 [Codex](docs/agent-skill-zh.md#codex)、[Claude Code](docs/mcp-deployment.md#claude-code) 或[其他 MCP 客户端](MCP_SERVER.md)连接到你的 Data Fabric 服务。授权后，先让助手列出可用的数据源，再查看一张表的字段。

**接入自研应用**　可以直接[通过 REST 查询](docs/api_usage.md#execute-a-query)，也可以参考 [DeepSeek 函数调用示例](examples/deepseek-agent/README.md)，由应用将模型请求转为 MCP 工具调用。

**在本地验证租户隔离**　准备好[Linux 运行环境](deploy/sqlite/DEMO-zh.md)，从仓库根目录执行以下命令。

```sh
python3 scripts/sqlite/demo.py
```

同一条查询，Alice 能读到 3 笔示例订单，另一租户的 Bob 会被拒绝。[本地实验](deploy/sqlite/DEMO-zh.md)会构建网关并自动清理临时数据。无需模型密钥。动图中的行列权限需[单独配置](docs/security/table-level-authorization.md)。

## 快速部署

**本机开发**　准备 Linux、Docker Engine、Compose 2.24.4+、Python 3.10+、OpenSSL 和 `curl`。从仓库根目录启动实验性 SQLite/Core 网关，服务只监听本机，关闭终端后仍会运行。默认端口为 8080 和 8443。

```sh
cd deploy/sqlite
python3 ../../scripts/sqlite/init.py
docker compose -p data-fabric-sqlite up --build -d --wait
curl -fsS http://127.0.0.1:8080/health
```

看到 `"status":"healthy"` 后，[登记只读数据源](docs/data-source-management-ui-zh.md)，连接本机 MCP，再问助手「列出订单表的前 5 条记录，只显示订单号」。

<details>
<summary>首次使用 · 生成本机令牌、接入数据源和停止服务</summary>

在 `deploy/sqlite` 目录生成有效期为 15 分钟的本机测试令牌，检查当前账号可用的数据源。首次使用时列表可能为空。

```sh
DF_TOKEN="$(python3 ../../scripts/mcp/onboard.py token --directory . --user local-operator --tenant local)"
curl -fsS -H "Authorization: Bearer $DF_TOKEN" http://127.0.0.1:8080/api/v1/datasources
```

1. 在 `http://127.0.0.1:8080/ui/` 使用该令牌，通过只读数据库账号登记测试数据源。令牌和数据库密码不要发到聊天中。
2. 按[本地客户端指南](docs/performance/sqlite-first-use-zh.md)配置 `https://localhost:8443/mcp`，信任 `tls/tls.crt` 并使用同一令牌。也可直接[调用查询 API](docs/api_usage.md#execute-a-query)。请将上面的订单示例换成已授权的表和字段。
3. 在当前目录运行 `docker compose -p data-fabric-sqlite down` 停止服务并保留元数据。请妥善保存 `.env` 和密钥。端口被占用时，在启动前修改 `.env` 中的 `API_PORT` 和 `MCP_HTTPS_PORT`，同步替换示例地址。

</details>

**部署稳定版**　按 [v2.1.0 安装指南](docs/releases/v2.1.0-install-zh.md)使用固定镜像和 MySQL 元数据。发布模式下远程 MCP 需要 HTTPS 和 OIDC。[从源码运行](docs/gateway-guide-zh.md#从源码运行) · [查看连接器与验证范围](docs/data-source-support.md)

## 一次查询如何执行

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/query-path-zh-dark.svg">
  <img src="assets/query-path-zh.svg" width="960" alt="Agent 或应用经 MCP 或 REST 发起查询。Data Fabric 校验身份和权限，向数据源提交获准的只读 SQL，再把允许读取的结果返回给调用者。">
</picture>

网关先核对调用者身份和数据源授权，再检查只读 SQL 与已启用的访问策略。单源查询通过内置驱动执行，需要跨源关联时可接入 [Trino 等联邦引擎](docs/gateway-guide-zh.md#sql-与跨源查询)。

- **限定可见范围**　自托管预览版可以限制[表、行和列](docs/security/table-level-authorization.md)。行过滤与[限时审批](docs/security/temporary-access.md)需要显式开启，已在 PostgreSQL 和 MySQL 上验证。
- **追溯一次访问**　通过[审计事件](docs/security/audit-events.md)查看谁查询了哪个数据源，以及请求获准或被拒的原因。

## 产品能力讲解视频

[中文产品介绍](https://scrimba.com/explain/guide078dm0nba?fullscreen=1) · [English video](https://scrimba.com/explain/guide0f5v746fn?fullscreen=1) · [WorkBuddy 行列权限演示](https://datafabric.semovix.com/#permissions) · [在线试查跨源订单](https://datafabric.semovix.com/#query-demo)

## 文档与贡献

[网关指南](docs/gateway-guide-zh.md) · [MCP 工具](docs/mcp-tools.md) · [SQL 方言转换](SQL_TRANSLATION_FEATURES.md) · [路线图](docs/roadmap.md) · [参与贡献](CONTRIBUTING.md) · [报告安全问题](SECURITY.md) · [Apache 2.0](LICENSE)

</details>

[Website](https://datafabric.semovix.com/en/) · [Quick start](#quick-start) · [Quick deploy](#quick-deploy) · [Permissions demo](https://datafabric.semovix.com/en/#permissions) · [Product video](#product-overview-video)

Data Fabric is a self-hosted, read-only data gateway. Agents can query the same source over **MCP or REST** with different permissions. Database passwords stay with the gateway.

**A support agent only needs shipped order IDs. What if it asks for amounts too?** In this [permissions preview](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.2.0-preview.1) example, the gateway rejects the entire query. Revoke access and the original cursor can no longer fetch the next page.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/data-fabric-policy-en-dark.gif">
  <img src="assets/data-fabric-policy-en.gif" width="960" alt="Sample orders. The agent can read shipped order IDs. A query including the amount is denied. After revocation the original cursor cannot fetch the next page.">
</picture>

## Quick start

**Use WorkBuddy.** Search the Expert marketplace for “数据连接与多源分析” (Data Connections & Multi-Source Analysis). Open the Expert, authorize the connector and ask “Which data sources can I access?”

**Connect another agent.** Point [Codex](docs/agent-skill.md#codex), [Claude Code](docs/mcp-deployment.md#claude-code) or [another MCP client](MCP_SERVER.md) at your Data Fabric service. Once authorized, ask it to list available sources and describe a table.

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
