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
with `permissionview_live,datafabric_core`. It creates a fresh database for
each engine with no external network or published ports. The test container
shares its private loopback. Only the binary, analyzer and SQLGlot are mounted
read-only. A temporary account gets SELECT on [one synthetic table](fixture.sql).
Credentials arrive over stdin. The runner removes its containers and temporary
binary on exit. Expect one `PASS` per engine. A skipped test fails the run.

Both identities use that same database account. The test sends in-process
Streamable HTTP requests to the actual `permission_view` relay with the demo
service disabled. It uses gateway policies, live metadata, SQLGlot, the query
service and real database drivers. The identity validator and source catalogue
are fixtures. External sign-in, the WorkBuddy client and public routing are
outside this test.

脚本分别创建独立数据库，使用私有回环网络，不发布宿主机端口。两名用户
共用一个临时只读账号，仅可查询合成订单表。脚本通过标准输入传递临时口令，
结束后清理容器和测试程序。两个数据库应分别输出 `PASS`，跳过也算失败。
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
