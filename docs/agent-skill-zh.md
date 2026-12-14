# 在 Codex 和 WorkBuddy 中使用 Data Fabric Skill

[English](agent-skill.md)

两个客户端共用 [`data-fabric-query`](../skills/data-fabric-query/SKILL.md)。MCP 提供数据源、表结构和查询工具，Skill 指导客户端转换 SQL 方言、选择数据源、检查字段、校验只读 SQL，并按需取回结果。

## 准备连接

准备客户端可访问的 HTTPS `/mcp` 地址和被部署接受的 OIDC 身份。执行数据查询时还需准备已有读取权限的数据源；只做 SQL 转换不需要数据源。网关会校验 issuer、audience 和 scope，默认需要 `data-fabric.query`。客户端需要信任网关证书。优先使用浏览器 OAuth，让令牌由客户端保存；也可以只从本地环境提供身份提供方签发的 JWT。管理 token 只用于 REST API，不能替代 MCP 身份。部署配置见 [MCP 部署指南](mcp-deployment.md#client-configuration)。

下载 Data Fabric 仓库或发布源码包，保留完整的 `skills/data-fabric-query/` 目录，包括 `SKILL.md`、`references/` 和 `LICENSE.txt`。

## 只转换 SQL 方言

连接启用了 SQL 转换工具的 Data Fabric MCP 服务后，可以请求“将这条 MySQL SQL 转为 PostgreSQL，只转换不执行”。Skill 会发现可用方言并调用转换工具，不需要先注册数据源。输出仍需要在目标数据库验证，转换本身不执行 SQL，也不保证语义完全一致。具体输入与输出见 [SQL 转换示例](../skills/data-fabric-query/references/sql-and-examples.md#convert-sql-text-only)。

## Codex

使用当前初始化工具生成的本机试用证书时，在启动 Codex 的进程环境中将 `CODEX_CA_CERTIFICATE` 设置为 `tls/tls.crt` 的绝对路径。Windows PowerShell 示例：`$env:CODEX_CA_CERTIFICATE = 'C:\path\to\tls\tls.crt'`。保持 TLS 验证开启。已有证书不会被自动替换；若客户端拒绝旧的本机证书，请参照 [TLS 证书说明](mcp-deployment-zh.md)安排轮换并更新信任。

1. 将整个 `data-fabric-query/` 目录复制到要使用该技能的项目的 `.agents/skills/` 下。项目内的路径应为 `.agents/skills/data-fabric-query/SKILL.md`。
2. 优先方案：如果部署提供了专用的原生 OAuth 客户端，使用公开 Client ID 注册，并在浏览器完成授权。Skill 和项目配置中不会保存 bearer token。

   ```sh
   codex mcp add data-fabric \
     --url https://data-fabric.example.com/mcp \
     --oauth-client-id data-fabric-codex
   codex mcp login data-fabric \
     --scopes 'profile,data-fabric.query,email,offline_access'
   ```

   身份提供方前置条件、最小权限 scope 与刷新排障见[原生 OAuth 指南](mcp-oauth-discovery.md#native-codex-client-with-browser-oauth)。不要将 client secret、访问 token 或授权回调地址写进仓库。

   兼容方案：只在启动 Codex 的环境中设置 `MCP_ACCESS_TOKEN`。将实际 HTTPS 地址替换到 [Codex bearer-token 配置示例](../examples/mcp-clients/codex.config.toml)，再把该配置段加入 Codex 的 `config.toml`。也可以在 Codex CLI 中执行以下命令添加同一个连接。

   ```sh
   codex mcp add data-fabric --url https://data-fabric.example.com/mcp --bearer-token-env-var MCP_ACCESS_TOKEN
   ```

3. 在项目中开启新会话，输入 `$data-fabric-query`，再写下查询任务。使用 `/mcp` 检查工具是否可用。如有工具审批提示，核对本次只读调用后再批准。

[Codex Skill 文档](https://learn.chatgpt.com/docs/build-skills) · [Codex MCP 文档](https://learn.chatgpt.com/docs/extend/mcp)

## WorkBuddy

1. 从 Data Fabric 仓库根目录打包 Skill。ZIP 顶层目录为 `data-fabric-query/`。

   ```sh
   python3 -m zipfile -c data-fabric-query.zip skills/data-fabric-query
   ```

2. 从左侧打开 **专家·技能·连接器 → 技能**，再选择 **添加技能 → 上传技能 → 选择 ZIP 文件**。安全检测结果显示「安全」后，如有提示，点击 **继续安装**。确认 `data-fabric-query` 出现在已安装技能列表中。
3. 打开 **连接器 → 自定义连接器**，按 [WorkBuddy 配置示例](../examples/mcp-clients/workbuddy.mcp.json) 设置 `streamableHttp` 和实际的 `/mcp` 地址。仅在本机连接器配置中填入 `Authorization` 的 `Bearer <OIDC_ACCESS_TOKEN>` 值。验证连接并启用。
4. 在新会话中选择 `data-fabric-query`，或明确要求使用它，并写下查询任务。

[WorkBuddy 技能上传](https://intl.cloud.tencent.com/zh/document/product/1316/84503) · [WorkBuddy 自定义连接器](https://intl.cloud.tencent.com/zh/document/product/1316/84494) · [MCP 配置格式](https://open.workbuddy.cn/docs/connector)

## WorkBuddy 市场发布材料

项目提供了 [WorkBuddy 连接器和独立 Skill 的候选发布包生成方法](../integrations/workbuddy/README.md)以及[中文快速上手指南](../integrations/workbuddy/QUICKSTART-zh.md)。包使用用户自填的 MCP 地址和访问令牌；发布前仍需完成平台审核及 WorkBuddy 客户端端到端验收。

## 用合成订单验收

按 [MCP 部署指南](mcp-deployment.md#quickstart) 启动独立的 MySQL 示例并注册 `sample-mysql`。给测试身份授权读取 `sample.orders`。在每个客户端中运行同一个任务。

> 使用 data-fabric-query，从已连接的 Data Fabric MCP 查找 MySQL 示例数据源，检查 orders 表和 id 字段。先校验只读 SQL，再按 id 升序查询全部订单 ID，首批和续页的 batch_size 都设为 2。报告订单 ID 和结果是否完整。

验收时查看客户端工具调用，确认发现数据源、列出表、描述字段、校验成功、执行查询和续页都已完成。首批应返回 `[1, 2]` 并带有 `nextUri`，续页返回 `[3]` 且 `nextUri` 为空或缺失，最终答案为 `[1, 2, 3]`，结果完整。记录客户端版本、网关镜像版本和每批行数。

若缺少工具，先检查连接器是否启用、地址是否以 `/mcp` 结尾，以及证书是否受信任。若连接返回 401，检查 token 是否过期及 issuer、audience、scope；连接正常但看不到样例时，检查该身份的数据源读取权限。错误排查见 [MCP 工具参考](mcp-tools.md)。
