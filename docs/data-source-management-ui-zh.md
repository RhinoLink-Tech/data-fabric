# 数据源管理界面

Data Fabric 在服务端提供自托管管理页面，地址为 /ui/。页面随服务二进制嵌入发布，并通过同源管理 API 支持数据源管理和表列权限策略管理。

English guide: [Data-source Management UI](data-source-management-ui.md)。

## 访问与认证

打开部署的 HTTPS 地址并在末尾添加 /ui/；本地开发环境也可使用对应的 HTTP 地址。启用了管理认证时，在页面中粘贴已有 Bearer JWT。数据源的所有者、租户和管理员权限仍由后端 API 检查；页面不签发令牌，也不绕过认证。令牌只保留在当前页面中，关闭或刷新页面时会清除。

生产环境应保持 security.enable_auth 为 true，通过 HTTPS 提供页面，并沿用部署已有的网络访问控制。HTML、JavaScript 和 CSS 来自同一服务源，响应包含限制性内容安全策略和 Cache-Control: no-store。

## 配置数据源

1. 选择“添加数据源”，并从服务端支持目录中选择已注册且受支持的连接器。
2. 填写常用连接字段。连接器专属字段可以放在“额外参数”JSON 对象中。
3. 保存前使用“测试连接”。该操作只测试当前表单配置，不会保存数据源。
4. 编辑已有数据源时，服务器不会返回已保存的密码或敏感额外参数。密码留空会保留原值；填写新值会替换原值。所有者或管理员可直接测试未保存的修改，并由服务端保留原密码；输入新密码则只测试新密码，不会自动保存。为避免已保存凭证发往其他目标，此测试要求主机、端口、用户名、TLS、时区和非敏感额外参数保持不变。测试时变更数据库名或 schema 目前仅支持 MySQL 和 PostgreSQL。要测试变更后的连接或传输设置，请使用“添加数据源”并填写完整凭据。
5. 在列表行中编辑、启用或停用、删除数据源。删除前会弹出确认。

表单采用通用连接字段。部分连接器需要通过“额外参数”提供专属配置；此页面不包含 Schema 浏览和查询编辑功能。

## 配置表、列与行权限

在管理页面选择“权限管理”，填写管理员 Bearer JWT 并读取当前策略。也可以从数据源列表点击“权限”，直接筛选该数据源的规则。策略管理接口始终要求管理员身份。若接口不可用，请确认该部署已启用表列权限和版本化策略管理，详见[表列授权说明](security/table-level-authorization.md)。此页面不负责首次启用策略。

1. 选择数据源 ID，填写用户 ID、租户 ID 或两者。两个 ID 都填写时，调用身份必须同时匹配。只填写租户时，规则覆盖该租户中匹配的身份。
2. 分别添加“可读取的数据”和“可查看的结构”。每个范围指定目录、Schema、表和字段。目录或 Schema 留空时只匹配未指定的部分，“*”匹配全部。字段可选指定字段、全部字段或不允许任何字段。
3. 将修改保存到草稿，点击“校验并预览”。对照完整的当前策略和待发布策略，确认所有来源及范围后再发布。策略一次发布整个配置，多条匹配规则的字段授权会合并。页面保留现有的管理员覆盖设置，不提供修改该设置的控件。
4. 若策略版本被其他管理员更新，页面保留草稿并暂停发布。请先复制需要保留的内容，再重新读取最新策略并复核。发布后页面显示当前节点的版本。多节点部署还需按[策略同步说明](security/table-level-authorization.md#versioned-policy-updates)确认各节点状态。

### 给同一数据源的两个 Agent 分配不同的行

读取策略后，支持网关行过滤的版本会显示“行权限”。首批适配 PostgreSQL 和 MySQL。可以在隔离的测试数据源上按以下方式验证。

1. 新建规则，同时填写用户与租户。指定一个 Schema 和一张表，例如 `sales.orders`。明确填写允许读取的字段，例如 `id`。如需让 Agent 发现这张表，再给同一张表配置可见字段。
2. 点击“添加条件”，选择 `region` 等于固定值 `east`。也可以将租户字段、负责人字段分别绑定当前租户 ID、当前用户 ID。所有条件同时生效，过滤字段可以保持隐藏。固定值能在策略历史里看到，请勿填写密钥。
3. 为同一租户的另一个用户增加规则，配置 `region` 等于 `south`。每个用户、租户和表的组合只允许一条规则。先校验，再对比版本和条件，最后发布。
4. 用两位用户的凭据分别提交 `SELECT id FROM sales.orders ORDER BY id`，核对返回的 ID、总数和续页。修改行条件后，等待所有节点同步，再确认原续页已失效。

同一数据源的行规则与普通规则、管理员覆盖互斥。已有普通授权应先在草稿中逐条迁移并完整复核，或用独立的数据源试点。网关只支持单表显式字段、`COUNT(字段)`、参数化等值条件和单列排序。用请求的分页参数控制数量。包含 JOIN、子查询、通配符或 SQL LIMIT 的受保护查询会被拒绝。

数据源访问、数据库账号权限仍需单独配置。部门管理、审批与到期回收仍待接入。发布记录只记录策略变更，访问事件使用现有审计接口。令牌变化或页面刷新会清除页面中的策略和未发布草稿。

## 完成首次授权查询

1. 先确定数据源的 owner 和 tenant 身份，使用满足任务需要的最小只读数据库账号。保存后确认数据源已启用。
2. 按[自托管 MCP 部署指南](mcp-deployment-zh.md)连接远程 MCP endpoint。Claude Code 示例：

   ```bash
   export MCP_HOST=localhost
   : "${MCP_ACCESS_TOKEN:?Set an OIDC access token first}"
   claude mcp add --transport http data-fabric "https://$MCP_HOST:8443/mcp" --header "Authorization: Bearer $MCP_ACCESS_TOKEN"
   ```

   将主机名和端口改为实际 MCP endpoint。MCP_ACCESS_TOKEN 必须由配置的 OIDC identity provider 签发，且 audience、scope 和 tenant claim 符合服务端配置。该命令会把 header 写入本机 MCP 客户端配置，请保护该文件。token 过期后从 identity provider 重新签发并更新连接。浏览器上方填写的管理 JWT 与 MCP token 是不同凭据，不能互换。本地自签名证书需按部署指南设置 NODE_EXTRA_CA_CERTS；不要关闭 TLS 校验。
3. 在 MCP 客户端中依次调用 list_data_sources、list_tables、describe_table，确认当前 principal 能看到的表和列。
4. 调用 execute_sql_query 执行有界只读 SQL，并按任务选择文档支持的分页或流式模式。默认本地 synthetic orders 示例为 SELECT customer, amount FROM orders ORDER BY amount DESC；外部评估时应使用经批准的任务和数据范围。
5. 用第二个应用的独立 OIDC principal 重复任务，并按获准策略映射到同一 tenant。第二个应用应复用已登记数据源和策略，不应获得数据库用户名或密码。再用未授权 tenant 验证数据源和行不可见。若配置了表/列策略，也要确认受限对象不可见或会被拒绝。

至少邀请两名不熟悉仓库内部实现的操作者，在同一环境中分别使用基线 artifact 和候选 artifact 完成同一任务。记录每个 artifact 的 tag/digest、客户端版本、主动操作时间与总耗时、失败尝试、预期/实际结果和维护者介入情况。合成演练证据应与模型质量、真实团队采用和客户价值分开标注。使用合成数据或明确获准的数据；记录中不放密钥和原始数据。执行时请遵循[独立首次使用演练协议](validation/independent-first-use-zh.md)，锁定 artifact、控制镜像传输并记录每轮结果。

## 安全排障与 correlation ID

| 失败情况 | 安全的下一步 |
| --- | --- |
| 保存前连接测试失败 | 确认 API 容器能够解析并访问数据源主机，再检查端口、TLS 信任和凭据。连接健康前不要注册该来源。 |
| MCP 返回 401 或会话过期 | 从已配置的 identity provider 重新签发满足 issuer、audience 和 scope 要求的 access token，再连接 MCP client。管理 JWT 不能用作 MCP token。 |
| 数据源不存在或访问被拒绝 | 确认数据源已启用，并核对 OIDC subject、tenant 映射与预期 owner 和策略一致。请管理员按最小范围调整策略；不要换管理员身份绕过检查。 |
| 表或列不可见或被拒绝 | 将其视为策略过滤结果。请策略负责人核对目标表和列的授权，再只用该 principal 可见的对象重试。 |
| 有界查询报告 source error | 检查 connector 健康状态，并用当前可见表和列执行只读查询。由本地服务日志排查数据源故障；报告中不要带凭据或原始行。 |

管理 REST 错误响应在顶层提供 correlationId，HTTP 请求还会返回 X-Correlation-ID 响应头。请将 ID 与 UTC 时间、API 或 MCP 工具名称及脱敏后的错误文本一起保留。部分 MCP client 不显示响应头；若客户端没有显示 ID，记录请求时间并请部署运维人员在本地日志中匹配。自托管 Compose profile 可在部署主机本地检查日志：

    docker compose logs --since=10m data-fabric-api data-fabric-mcp

不要在 issue 中分享授权 header、token、数据源配置或原始查询结果。查询 cursor 属于单个进程，进程重启后会丢失；本 UI 不提供 cursor 管理接口。

管理 UI 使用现有的管理 API 维护数据源和表列策略。schema 发现、查询执行、租户隔离与结果续页仍由已有 MCP 工具和授权契约负责，页面不会新增绕过策略的查询 API。

## 试点状态

该界面是工程参考实现。真实团队的配置时间或操作负担尚未测量。对外描述客户价值前，请按 [M4 试点证据协议](validation/real-team-pilot-evidence.md)验证这些结果。

## 运行 UI 回归测试

贡献者可以使用 Node.js 22 运行内嵌界面的回归测试：

```bash
node --test scripts/ui/*.test.js
```
