# Data Fabric 网关指南

[返回项目首页](../README_zh.md) · [English](gateway-guide.md)

## 选择运行方式

- **先试一次查询。** [本地实验](../deploy/sqlite/DEMO-zh.md)用 SQLite 保存网关元数据，用 PostgreSQL 存放示例订单，通过 REST 和 MCP 验证租户隔离。无需外部身份服务。
- **部署正式版。** 选择[已发布版本](https://github.com/RhinoLink-Tech/data-fabric/releases)，按配套指南固定镜像摘要。[v2.1.0 安装指南](releases/v2.1.0-install-zh.md)在一台 `linux/amd64` 主机上分别启动 REST 与 MCP 进程，共享 MySQL 元数据。规划部署前请核对[运行限制](roadmap.md#current-operating-limits)。
- **本地开发。** 修改网关或驱动时，可以[从源码运行](#从源码运行)。

使用 v2.1.0 镜像需要 Docker Engine 24+、Compose 2.24+、Python 3、OpenSSL、`curl`、`tar` 和 `sha256sum`。宿主机无需安装 Go 或 Python 第三方包。[远程 MCP](mcp-deployment-zh.md) 还需要可信的 HTTPS 端点和 OIDC 身份服务。令牌的受众应与配置一致，权限范围应包含 `data-fabric.query`。REST 管理 JWT 与 MCP 访问令牌分别使用。

## 从源码运行

准备 Go 1.26.1+、Python 3 和可连接的 MySQL 元数据库。网关还需要能访问计划接入的数据源。在仓库根目录运行以下命令，安装只读校验和 SQL 转换所需的指定版本 SQLGlot，并在缺少配置文件时创建一份。

```bash
python3 -m venv .venv
. .venv/bin/activate
python -m pip install -r requirements-sql-translation.txt
go mod download
test -e configs/config.yaml || cp configs/config.yaml.example configs/config.yaml
```

在 `configs/config.yaml` 中填写 MySQL 元数据库配置。首次部署时，可分别用 `openssl rand -hex 32` 和 `openssl rand -base64 32` 生成 JWT 密钥与凭证加密密钥。用密钥管理器保存并注入，启动前替换下方占位符。重启时请沿用原密钥环，以便解密已保存的数据源凭证。

```bash
export SECURITY_JWT_SECRET="<稳定且至少 32 字节的密钥>"
export DATA_FABRIC_CREDENTIAL_ACTIVE_KEY_ID=dev-v1
export DATA_FABRIC_CREDENTIAL_KEYS='{"dev-v1":"<base64 编码的 32 字节密钥>"}'
go run ./cmd/server
```

在已配置的 REST 地址请求 `GET /health`，确认服务启动。其余参数见[配置指南](configuration.md)，获取 API 令牌的步骤见[密钥管理](configuration.md#secret-management)。

## 接入数据源并查询

1. 查看[连接器目录](data-source-support.md)、[版本策略](connector-version-policy-zh.md)和 [Ozone 支持状态](ozone-support.md)。驱动登记后仍可能处于实验阶段。请核对实际测试版本、端到端验证结果，以及证据来自真实服务还是协议模拟。版本范围为空表示兼容范围尚未确定。
2. 通过 `/ui/` 的[数据源管理页面](data-source-management-ui-zh.md)或 `POST /api/v1/datasources` 登记只读数据库账号。可在管理页面保存前测试连接。[API 指南](api_usage.md)列出了 PostgreSQL、openGauss、MySQL、MariaDB 和 TiDB 的 TLS 选项。
3. 将返回的数据源 ID 传给 [`POST /api/v1/fetch`](api_usage.md#execute-a-query)。发起查询和后续翻页都需要 Bearer JWT，只有原调用者能继续取数。分页和流式读取的差异见[查询结果说明](query-result-semantics-zh.md)。
4. 按照 [MCP 指南](../MCP_SERVER.md)、[Codex 与 WorkBuddy 技能说明](agent-skill-zh.md)或 [DeepSeek 示例](../examples/deepseek-agent/README.md)接入助手。

## 控制访问范围

网关先检查[数据源归属和租户权限](configuration.md#data-source-authorization)。如需进一步限制可读范围，参阅[权限预览版](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.2.0-preview.1)和[表、列、行权限指南](security/table-level-authorization.md)。这些策略需要显式配置。请先核对目标连接器的[行过滤条件](security/table-level-authorization.md#gateway-row-rules-for-postgresql-and-mysql)。

需要限时授权时，按[申请、审批与撤权说明](security/temporary-access.md)完成配置。分别发起一次应当允许和一次应当拒绝的请求。撤权后用原游标重试翻页，再核对[脱敏审计事件](security/audit-events.md)。

## SQL 与跨源查询

标准可执行文件内置单源驱动。可直接提交目标数据库的原生只读 SQL，或传入 `sourceDialect`，按 [SQL v1 兼容矩阵](../SQL_TRANSLATION_FEATURES.md)转换。通用范围覆盖常见的 `SELECT` 查询、连接、聚合和分页。引擎专有函数、CTE 和窗口函数需单独核对。

一条查询需要跨目录取数时，可以将 Trino、Presto 或 OpenLooKeng 等联邦引擎登记为数据源，由该引擎规划和执行。[Trino 484 集成验证](validation/trino-integration.md)仅覆盖指定环境下列出的 REST 与 MCP 查询、超时、恢复和错误处理。数据流向见[架构说明](architecture.md)。

## 观测与排查

Prometheus 采集 `/metrics` 时需要管理员 Bearer JWT。限流、延迟、连接池状态和审计写入失败的排查方法见[可观测性指南](observability.md)。[PostgreSQL 基准](performance/postgres-gateway-benchmark.md)用合成数据测量网关开销，[部署资源报告](performance/deployment-footprint.md)记录本地资源占用。实际容量需要结合自身工作负载验证。

- **使用演示**　[产品讲解稿](media/product-overview/narration.zh.txt) · [WorkBuddy 接入步骤](../integrations/workbuddy/QUICKSTART-zh.md)
- **验证范围**　[首批部署场景](product/first-adopter-profile.md) · [外部团队验收](https://github.com/RhinoLink-Tech/data-fabric/issues/458) · [路线图](roadmap.md) · [早期交付计划](plans/gateway-delivery.md#productization-program)
- **项目协作**　[开发指南](development.md) · [贡献指南](../CONTRIBUTING.md) · [安全政策](../SECURITY.md) · [获取帮助](../SUPPORT.md) · [许可证](../LICENSE)
