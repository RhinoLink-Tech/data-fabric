# 本地体验一次允许和一次拒绝

[English](DEMO.md) · [SQLite/Core 配置](../../docs/performance/sqlite-first-use-zh.md) · [独立客户端验收](https://github.com/RhinoLink-Tech/data-fabric/issues/926)

在 Linux 上获取可信的源码后，从仓库根目录运行下方命令。首次运行会构建实验版网关，需要访问镜像与软件包仓库，下载和编译可能需要几分钟。

```sh
python3 scripts/sqlite/demo.py
```

需要 Python 3.10+、OpenSSL、本机 Docker Engine 和 Docker Compose 2.24.4+。当前用户需要有权访问本机 `/var/run/docker.sock`。脚本忽略远程 Docker 上下文和已有部署配置。无需云端账号、模型、外部身份服务或现成数据库。

## 怎么看结果

两名用户访问同一个 PostgreSQL 数据源，共用一个只读数据库账号。客户端依次用两个身份执行相同的查询。

```sql
SELECT id, status FROM public.df_runtime_orders ORDER BY id
```

| 身份 | 预期结果 |
| --- | --- |
| A 团队的 Alice | 登记数据源，通过 REST 和 TLS MCP 各读到 3 行，状态依次为 new、shipped、new。 |
| B 团队的 Bob | 请求相同的数据源和查询，两个入口都明确拒绝。 |
| 未登录用户 | MCP 初始化要求先完成认证。 |

脚本用合成订单和自动化客户端调用真实网关。SQLite 保存网关元数据，服务之间使用隔离的 Docker 网络，不发布宿主机端口。这次实验验证租户隔离。[行列权限与撤销](https://github.com/RhinoLink-Tech/data-fabric/issues/975)单独验收。实际用户在 Agent 客户端里操作的体验仍需独立验证。

## 如何重试和排查

- 加上 `--restart` 会重启网关的两个服务，复用同一份元数据再次核对。重新运行整个命令会创建全新的演示环境。
- 已有可信的本地 [Dockerfile.sqlite](../../Dockerfile.sqlite) 构建镜像时，加上 `--image 你的镜像名:标签` 可跳过构建。普通发布镜像采用不同配置。
- 如果启动失败，检查 `docker info`、`docker compose version`、`openssl version` 和镜像仓库连通性。需要单独排查构建时，在仓库根目录执行 `docker build -f Dockerfile.sqlite -t data-fabric:demo-sqlite .`，之后可指定本地镜像重试。
- 网络错误、返回行不符或没有收到明确拒绝都会判定为失败。只有最后出现 `PASS` 才表示本次要求的检查和清理都成功。
- 正常结束、检查失败或按 Ctrl+C 时，脚本会清理本次容器、网络、卷和临时密钥。镜像与构建缓存保留。如果 Docker 意外停止，恢复后只检查启动时打印的唯一 `df-first-…` 项目。不要对外发送环境文件、密钥、令牌或原始日志。

希望保留服务并使用真实 MCP 客户端时，请按[本地客户端指引](../../docs/performance/sqlite-first-use-zh.md)操作。部署稳定版请看[安装说明](../../docs/releases/v2.1.0-install-zh.md)。
