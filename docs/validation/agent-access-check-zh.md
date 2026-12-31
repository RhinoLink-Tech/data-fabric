# 一个数据源，两个助手，各自授权

[English](agent-access-check.md) · [跟踪验收进度](https://github.com/RhinoLink-Tech/data-fabric/issues/1020)

**新增助手时，能省去再配一遍数据库密码吗？撤掉其中一个的权限，另一个还能查吗？** 在同一测试租户内，每个数据库只登记一次。让两个独立身份问同一个问题，由网关执行已配置的行列策略。

| 用合成订单复核 | 客服助手 A | 接单助手 B |
| --- | --- | --- |
| 按升序列出订单编号。 | 已发货订单 1、3 | 新订单 2 |
| 把金额也列出来。 | 整条查询被拒绝 | 整条查询被拒绝 |
| 撤销 A 后，再查订单编号。 | 新查询和原有续页均被拒绝 | 新查询仍返回 2 |

表中列出客户端的预期结果。两个助手加查金额都要单独实测。第一行对照[网关过滤样例](../../examples/enterprise-row-security/README.md#gateway-filters-on-a-shared-source)，第三行单独验证[临时授权](../security/temporary-access.md)。[快速开始](../../README_zh.md#快速开始)演示的是两个租户之间的隔离。WorkBuddy 的单次试查只在本人已有权限内收窄本次查询范围，原有授权保持不变。

## 先用合成身份复测

在隔离的 Linux 主机上准备 [Go](../../go.mod)、Docker Engine、Compose 和可直连的 Docker 网桥。在干净的仓库根目录执行以下命令。若数据库镜像已缓存，可跳过前两步。两次 Go 命令分别创建临时环境并生成测试凭据。第二次需等待授权自然到期。

```sh
docker pull mysql:8.4.13
docker pull postgres:17-alpine
docker build -t data-fabric:access-check .
go run ./deploy/mcp/reference/cmd/enterprise-row -image data-fabric:access-check -direct-container-networking
go run ./deploy/mcp/reference/cmd/enterprise-row -image data-fabric:access-check -direct-container-networking -check-approvals
```

1. **改变可读范围**。第一次运行时，查看 MySQL 和 PostgreSQL 的网关过滤结果。两位助手都执行 `SELECT id FROM orders ORDER BY id`。把 A 的范围改为新订单后，A 重新查询只能得到 2。脚本中另有一组 PostgreSQL 原生隔离测试，使用多条独立的数据源登记。
2. **收回访问权**。第二次运行时，申请待审和已批准但未激活的状态都不能读取。激活后，A 每页取一条，第一页得到 1。主动撤销和自然到期应各拦住 8 个旧游标，覆盖双库、REST 与远程 MCP、分页与流式。确认同时出现 `PASS revoked` 和 `PASS expired`，并核对 A 无法再发现该表或读取数据，B 仍可发起新查询。

以上只验证协议行为。记下提交号和镜像 ID。另做客户端验证时，先核对[受支持的查询形式](../security/table-level-authorization.md#gateway-row-rules-for-postgresql-and-mysql)。

## 再用真实客户端复核

在独立测试环境中准备相同的合成订单和授权，分别用两个身份接入[两个 MCP 客户端](../mcp-deployment-zh.md)。记录客户端版本，用 REST 做对照。只有观察到真实调用，才计入该客户端的结果。如果无法指向同一测试环境，或客户端无法停在第一页，对应项目记为待验证。

1. 先问「我能读哪些列？」确认只有 `id` 可读。再问表格里的问题。将每批大小设为 1，另开一次只查编号的请求，让 A 停在第一页。
2. 等待撤权生效，分别尝试 A 的原续页和新查询。两项都应得到 `TABLE_ACCESS_DENIED`。独立核对 B 的新查询。换一份授权复测自然到期。登录失败或断网无法证明撤权生效。
3. 如果 B 也有旧游标，单独记录结果。同源策略变化可能使其他游标失效。已经执行中的请求可能按[启动时的策略](../decisions/adr-004-versioned-table-policy-publication.md)完成。
4. 对照[结果语义](../query-result-semantics-zh.md)核对助手回答。最后一页只代表本次查询读完，查询条数上限仍然有效。中断后只拿到部分结果，`totalCount: null` 表示总量未知。

将首次接入 A、新增 B、变更范围、撤权复核拆开，分别记录动手与等待时间、操作步骤、复制凭据次数和维护者介入。用原有角色、视图或工具在同等约束下复测。无法比较的部分标为未知。[#1005](https://github.com/RhinoLink-Tech/data-fabric/issues/1005) 只收脱敏结果，请勿上传令牌、连接详情、游标或真实数据。
