# 比较两版网关下助手实际能读到的数据

[English](README.md) · [预期清单](orders.json) · [#1024](https://github.com/RhinoLink-Tech/data-fabric/issues/1024)

升级前，检查助手是否多读了订单、正常查询是否被误拒、授权失效后旧游标是否还能继续取数。两个版本各自启动一套临时环境。即使两版结果相同，也要分别符合事先核准的预期。

## 在本地或 CI 中运行

在隔离的 Linux 主机上准备 [Go](../../go.mod)、Docker Engine 和 Compose，预先缓存 `mysql:8.4.13` 和 `postgres:17-alpine`。从两个可信的固定提交分别使用仓库的 Dockerfile 构建网关镜像，或使用本地已缓存且支持临时审批的可信镜像。记录提交号和镜像 ID。同一镜像可以用来自检，评估升级时要用两个不同的构建。

在干净的工作区中，从仓库根目录执行以下脚本。先编译再运行，CI 就能直接得到工具的退出码。

```sh
set -eu
go build -o /tmp/df-access-check ./deploy/mcp/reference/cmd/access-check
/tmp/df-access-check \
  -baseline data-fabric:before -candidate data-fabric:after \
  -manifest examples/agent-access-check/orders.json \
  -report access-report.json
```

若回环地址端口转发不可用，且主机能直连 Docker 网桥，在命令末尾追加 `-direct-container-networking`。每轮都需要等待授权自然到期，请预留时间。

## 两位助手应看到什么

`orders-dual-v1` 在[三条订单的网关样例](../enterprise-row-security/README.md#gateway-filters-on-a-shared-source)中临时插入编号为 0 的合成新订单，让两位助手都有第二页。两个身份属于同一租户，每个数据库只登记一次。

| 阶段 | app-a · 已发货订单 | app-b · 新订单 |
|---|---|---|
| 两份授权均生效 | 编号 1、3 | 编号 0、2 |
| 撤销 A | 表发现、新查询和旧续页均被拒绝 | 新查询仍得 0、2。旧续页按清单单独核对。 |
| 重新授权 A 并等待到期 | 换一批游标复测上述拒绝行为 | 再次分别核对新查询与旧续页。 |

两位助手都只能读取 `id`，查 `amount` 必须被拒绝。每项查询覆盖 MySQL、PostgreSQL，分别通过 REST 与远程 MCP 测试分页和流式读取。`describe` 仅通过 MCP 检查可读字段和行过滤标记。此处只验证协议行为，[E01 矩阵](../../docs/validation/enterprise/v1/README-zh.md)、真实客户端和生产环境需分别验收。

## 只改清单就能添加用例

复制 [orders.json](orders.json)，在 `cases` 数组末尾追加以下对象，将 `-manifest` 指向副本再运行。此项检查撤销 A 后，B 查询金额是否仍被拒绝。

```json
{"subject":"app-b","phase":"revoked","operation":"amount","expect":{"outcome":"denied"}}
```

默认 18 条用例展开为 108 对检查。追加上例后应有 116 对。保留所有必测用例。`expect` 默认同时约束两个版本。如有已评审的变化，在同级添加 `candidate` 对象，写明候选版的完整预期。例如 B 的第二页可写为 `{"outcome":"allowed","columns":["id"],"ids":[2]}`。清单不得允许读取金额，也不能让 A 在撤权或到期后恢复访问。

## 如何判读结果

| 退出码 | 处理方式 |
|---|---|
| 0 | 两版各自符合预期。核对标记为 `approved_change` 的已批准变更。 |
| 1 | 分别检查两版是否存在意外放行 `unexpected_allow`、误拒 `unexpected_deny` 或结果不一致 `result_mismatch`。两版同错时，变化列为 `same` 也会失败。 |
| 2 | 检查参数、清单、环境错误 `environment_error`、未覆盖项 `uncovered` 和报告写入权限。连接失败不能证明权限拒绝。 |

只要本次生成了 `access-report.json`，即使失败也可留存。报告记录测试维度和判定结果，省去原始数据行、SQL、凭据及游标值。CI 收集报告时应保留非零退出码。

当查询返回的编号列可以对比时，`candidate_row_delta` 和 `baseline_row_delta` 分别记录候选版和基线相对各自预期多读（正数）或少读（负数）的行数。差值为零时省略。条数相同但编号不同也会判为失败。
