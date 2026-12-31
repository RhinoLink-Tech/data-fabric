# Data Fabric · 面向 AI Agent 的开源数据访问层

数据库、数仓或文件只需接入一次。每个助手或应用通过 **MCP 或 REST** 按自己的权限只读查询，数据库凭据由自托管网关保管。

[快速开始](#快速开始) · [部署](#快速部署) · [连接器](docs/data-source-support.md) · [权限预览](#权限预览) · [官网](https://datafabric.semovix.com/) · [English](README.md)

<a name="产品能力讲解视频"></a>

[![观看完整产品介绍。数据库、数仓与文件通过 Data Fabric 接入 AI 助手与应用。](assets/gateway-tour-zh.svg)](https://scrimba.com/explain/guide078dm0nba?fullscreen=1)

## 快速开始

在 Linux 上从仓库根目录运行[租户隔离演示](deploy/sqlite/DEMO-zh.md)。需要 Docker Engine、Compose 2.24.4+、Python 3.10+ 和 OpenSSL。

```sh
python3 scripts/sqlite/demo.py
```

同一条查询，Alice 能读到 3 笔示例订单，另一租户的 Bob 会被拒绝。程序结束后自动清理，无需模型密钥。

- **WorkBuddy** · 在专家市场搜索「数据连接与多源分析」，授权后问「列出我能访问的数据源」。[看 1 分钟订单分析](https://datafabric.semovix.com/media/workbuddy-zh-qhd.mp4)
- **MCP** · [Codex](docs/agent-skill-zh.md#codex) · [Claude Code](docs/mcp-deployment.md#claude-code) · [其他客户端](MCP_SERVER.md)
- **自研应用** · [REST 查询](docs/api_usage.md#execute-a-query) · [DeepSeek 函数调用](examples/deepseek-agent/README.md)

## 快速部署

**本机开发** · 要让网关持续运行，请另装 `curl`，从仓库根目录启动实验性 SQLite/Core 配置。

```sh
cd deploy/sqlite
python3 ../../scripts/sqlite/init.py
docker compose -p data-fabric-sqlite up --build -d --wait
curl -fsS http://127.0.0.1:8080/health
```

看到 `healthy` 后，[登记只读数据源](docs/data-source-management-ui-zh.md)，[连接本地 MCP 客户端](docs/performance/sqlite-first-use-zh.md)，再问「只显示前五笔订单的订单号」。默认端口 8080、8443 只供本机使用。

<details>
<summary>首次使用 · 生成本机令牌、接入数据源和停止服务</summary>

在 `deploy/sqlite` 目录生成有效期为 15 分钟的本机测试令牌，检查当前账号可用的数据源。首次使用时列表可能为空。

```sh
DF_TOKEN="$(python3 ../../scripts/mcp/onboard.py token --directory . --user local-operator --tenant local)"
curl -fsS -H "Authorization: Bearer $DF_TOKEN" http://127.0.0.1:8080/api/v1/datasources
```

1. 在 `http://127.0.0.1:8080/ui/` 使用该令牌，通过只读数据库账号登记测试数据源。令牌和数据库密码不要发到聊天中。
2. 按[本地客户端指南](docs/performance/sqlite-first-use-zh.md)配置 `https://localhost:8443/mcp`，信任 `tls/tls.crt` 并使用同一令牌。也可直接[调用查询 API](docs/api_usage.md#execute-a-query)。请将订单示例换成已授权的表和字段。
3. 在当前目录运行 `docker compose -p data-fabric-sqlite down` 停止服务并保留元数据。请妥善保存 `.env` 和密钥。端口被占用时，在启动前修改 `.env` 中的 `API_PORT` 和 `MCP_HTTPS_PORT`，同步替换示例地址。

</details>

**稳定版** · [安装 v2.1.0](docs/releases/v2.1.0-install-zh.md) · [从源码运行](docs/gateway-guide-zh.md#从源码运行) · [远程 MCP 所需的 HTTPS 和 OIDC](docs/mcp-deployment-zh.md)

## 权限预览

**[v2.2.0-preview.1](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.2.0-preview.1)** · 下面是自托管预览版的策略示意。客服助手只能查看已发货订单的订单号。如果同时查询金额，网关会拒绝整条请求。撤权后，旧游标也无法继续翻页。上方的快速开始示例单独验证租户隔离。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/data-fabric-policy-zh-dark.gif">
  <img src="assets/data-fabric-policy-zh.gif" width="960" alt="合成订单示例。仅返回已发货订单的订单号。加查金额时整条请求被拒。撤权后旧游标不能继续翻页。">
</picture>

[配置表、行、列权限](docs/security/table-level-authorization.md) · [申请、审批与撤权](docs/security/temporary-access.md) · [验证两个助手如何复用同一数据源](docs/validation/agent-access-check-zh.md)

**在 WorkBuddy 中体验** · 试着问「只看已发货订单，只显示订单号」。确认数据源、表和范围后，专家会在已有权限内查询，最多显示 5 行。限制仅对本次查询生效，原授权保持不变。[观看操作演示](https://datafabric.semovix.com/media/permissions-2.2-preview-1-zh.mp4)

## 一次查询如何执行

网关核对身份、数据源授权和只读 SQL，执行已配置的策略，再将允许的结果返回给调用者。

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="assets/query-path-zh-dark.svg">
  <img src="assets/query-path-zh.svg" width="960" alt="Agent 或应用经 MCP 或 REST 发起查询。Data Fabric 校验身份和权限，向数据源提交获准的只读 SQL，再把允许读取的结果返回给调用者。">
</picture>

- 内置驱动可直接访问 [MySQL、PostgreSQL 等数据源](docs/data-source-support.md)。跨源关联可选用 [Trino 等联邦引擎](docs/gateway-guide-zh.md#sql-与跨源查询)。
- 通过[审计事件](docs/security/audit-events.md)追溯放行与拒绝。行过滤和限时审批需显式开启，已在 PostgreSQL 和 MySQL 上验证。

## 文档与贡献

[网关指南](docs/gateway-guide-zh.md) · [MCP 工具](docs/mcp-tools.md) · [SQL 方言转换](SQL_TRANSLATION_FEATURES.md) · [路线图](docs/roadmap.md) · [贡献](CONTRIBUTING.md) · [安全](SECURITY.md) · [Apache 2.0](LICENSE)
