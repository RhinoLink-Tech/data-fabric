# Data Fabric · Control what AI agents can read

[简体中文](README_zh.md) · [Website](https://datafabric.semovix.com/en/) · [Quick start](#quick-start) · [Permissions demo](https://datafabric.semovix.com/en/#permissions) · [Product video](#product-overview-video)

Data Fabric is a self-hosted, read-only data gateway. Agents can query the same source over **MCP or REST** with different permissions. Database passwords stay with the gateway.

**A support agent only needs shipped order IDs. What if it asks for amounts too?** In this [permissions preview](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.2.0-preview.1) example, the gateway rejects the entire query. Revoke access and the original cursor can no longer fetch the next page.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/data-fabric-policy-en-dark.gif">
  <img src="assets/data-fabric-policy-en.gif" width="960" alt="Sample orders. The agent can read shipped order IDs. A query including the amount is denied. After revocation the original cursor cannot fetch the next page.">
</picture>

## Quick start

**Connect your agent.** Follow the guide for [WorkBuddy (中文)](integrations/workbuddy/QUICKSTART-zh.md), [Codex](docs/agent-skill.md#codex), [Claude Code](docs/mcp-deployment.md#claude-code) or [another MCP client](MCP_SERVER.md). Once connected and authorized, ask “Which data sources can I access?”

**Build your own app.** [Query over REST](docs/api_usage.md#execute-a-query) or see how the [DeepSeek example](examples/deepseek-agent/README.md) turns model requests into MCP tool calls.

**Test tenant isolation locally.** On Linux with Docker Engine, Compose 2.24.4+, Python 3.10+ and OpenSSL, run this command from the repository root.

```sh
python3 scripts/sqlite/demo.py
```

Alice sees three sample orders. Bob runs the same query from another tenant and gets denied. The [local demo](deploy/sqlite/DEMO.md) builds the gateway and cleans up temporary data. No model key is needed. The animation above uses a separate [row and column policy](docs/security/table-level-authorization.md).

**Self-host.** [Install stable v2.1.0](docs/releases/v2.1.0-install.md) · [Run from source](docs/gateway-guide.md#run-from-source) · [Manage data sources](docs/data-source-management-ui.md) · [Check connector support](docs/data-source-support.md)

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
