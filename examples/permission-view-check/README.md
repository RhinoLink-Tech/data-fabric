# Real-source permission view · 真实数据源受限查询联测

Run from the repository root on Linux or WSL with local Docker Engine, Python
3.10+, Go per [go.mod](../../go.mod), CGO, and cached Go dependencies. Use
the local directory containing the [pinned SQLGlot package](../../requirements-sql-translation.txt).
The three images must already be cached and the host-built Linux binary must
run in the Python image. The script never pulls images or downloads modules.

在 Linux 或 WSL 仓库根目录执行。请先备好本机 Docker、Python 3.10+、
仓库指定的 Go 和 SQLGlot、CGO、Go 依赖及下列镜像。将示例路径替换为包含
`sqlglot/` 的本地目录。测试程序在宿主机编译，须兼容 Python 镜像。

~~~bash
docker --host unix:///var/run/docker.sock image inspect \
  postgres:17-alpine mysql:8.4.13 python:3.12-slim --format '{{.Id}}'
DF_SQLGLOT_TEST_DIR=/absolute/path/to/python-packages \
  python3 examples/permission-view-check/verify.py
~~~

[verify.py](verify.py) builds [TestPermissionViewLive](../../internal/mcp/permission_view_live_test.go)
and [TestMemberGrantLive](../../internal/mcp/member_grant_live_test.go)
with `permissionview_live,datafabric_core`. It creates a fresh database for
each engine with no external network or published ports. The test container
shares its private loopback. Only the binary, analyzer and SQLGlot are mounted
read-only. A temporary account gets SELECT on [one synthetic table](fixture.sql).
Credentials arrive over stdin. The runner removes its containers and temporary
binary on exit. Expect two `PASS` lines per engine. A skipped test fails the run.

Both identities use that same database account. The test sends in-process
Streamable HTTP requests to the actual `permission_view` relay with the demo
service disabled. It uses gateway policies, live metadata, SQLGlot, the query
service and real database drivers. The identity validator and source catalogue
are fixtures. External sign-in, the WorkBuddy client and public routing are
outside this test.

脚本分别创建独立数据库，使用私有回环网络，不发布宿主机端口。两名用户
共用一个临时只读账号，仅可查询合成订单表。脚本通过标准输入传递临时口令，
结束后清理容器和测试程序。每个数据库应输出两行 `PASS`，跳过也算失败。
测试使用进程内 HTTP、实际网关策略和数据库驱动，替代了身份校验服务及
数据源目录。未覆盖外部登录、WorkBuddy 客户端及线上路由。

| Check / 检查 | Expected / 预期 |
| --- | --- |
| Discovery / 工具发现 | `permission_view` present, `permission_demo` absent / 无需模拟库 |
| Preview and cancel / 预览与取消 | No `execute_sql_query` before confirmation or after cancellation / 不查询业务行 |
| A and B / 行范围 | A sees 5 of 7 ready orders, B sees both of its 2 / 各自只看符合筛选的订单 |
| Projection / 列范围 | Only `order_id` and `order_status` / 隐藏电话，拒绝仅元数据可见和未授权列 |
| Consent / 一次性确认 | Reject modified, cross-user and replayed decisions / 拒绝篡改、跨用户及重复确认 |
| Revocation / 撤权 | A's pending and new requests fail before query, B still succeeds / A 被拒，B 仍可查询 |

The five-row cap applies to the returned view. It does not bound physical
database work. The view neither grants access nor modifies existing permissions.

五行上限只约束展示结果。数据库实际扫描量可能更大。受限视图不授予或改变权限。

## Publish and recheck member access · 成员授权与取数

The second test starts with a fresh policy store and a synthetic business
directory. The manager calls `preview_member_access` and `publish_member_access`
separately. A queries the table directly through `execute_sql_query` without
supplying a WHERE clause. Both readers share a database login. The policy store
uses temporary SQLite. The order table remains read-only.

| Policy state / 策略状态 | Member A / 成员 A | Peer B / 成员 B |
| --- | --- | --- |
| Initial and preview / 首次预览 | Denied / 无权读取 | 3 orders / 3 笔订单 |
| Published / 首次发布 | 8 orders with IDs and amounts / 可读 8 笔编号和金额 | Unchanged / 不变 |
| Narrowing preview / 收窄预览 | Same 8 orders / 仍可读 8 笔 | Unchanged / 不变 |
| Narrowed / 再次发布 | 7 ready orders, IDs only / 仅可读 7 笔已备货订单编号 | Unchanged / 不变 |

The last step also rejects a stale manager draft, a pending personal view
and a direct query requesting the hidden amount. Both activations must be
audited. This test uses neither live accounts nor a hosted identity service.

管理员通过合成名录分两步预览、确认发布。成员在网关执行不含行筛选的查询，
网关自行应用策略。收窄后检查旧授权草案、旧个人视图及直接查询金额均被拒，
并核对两次发布的审计记录。授权只写入临时 SQLite，业务库保持只读。
