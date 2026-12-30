# WorkBuddy 权限演示库

此目录独立启动一套 PostgreSQL 17 Alpine，仅供合成数据演示。不要挂载已有数据库卷。初始化会将系统库的默认连接权限收回。服务没有宿主机端口，只在 Compose 内部网络上提供访问。

## 启动演示库

在本目录执行以下命令。首次启动前在仓库外创建专用目录，每个密码文件保存一个独立的 64 位小写十六进制随机值。Compose 以只读方式挂载这两个文件。宿主机目录权限为 0700，文件权限为 0600。容器启动时将密码复制到私有内存文件系统，供 postgres 用户读取。

```sh
set -eu
umask 077
demo_dir="$(mktemp -d "$HOME/.df-permission-demo.XXXXXXXX")"
export DF_DEMO_ADMIN_PASSWORD_FILE="$demo_dir/admin"
export DF_DEMO_READER_PASSWORD_FILE="$demo_dir/reader"
openssl rand -hex 32 > "$DF_DEMO_ADMIN_PASSWORD_FILE"
openssl rand -hex 32 > "$DF_DEMO_READER_PASSWORD_FILE"
printf 'postgresql://df_demo_reader:%s@df-permission-demo:5432/df_permission_demo?sslmode=disable\n' \
  "$(cat "$DF_DEMO_READER_PASSWORD_FILE")" > "$demo_dir/gateway.dsn"
printf 'Keep this directory for restarts: %s\n' "$demo_dir"
docker compose up -d --wait
```

初始化脚本只在空数据卷上执行。重启时复用原目录和两个路径变量，不要重新生成密码。可通过 Compose 的 `--env-file` 提供两个文件路径。默认项目名为 `df-permission-demo`。

## 接入演示网关

只向用户提供模拟数据演示时，须在 WorkBuddy 入口显式配置 `DATA_FABRIC_WORKBUDDY_PERMISSION_VIEW=false`。为兼容已有部署，设置演示库文件但未指定此选项时，入口也会检查上游是否支持真实受限读取。仅使用真实数据时可以不部署演示库，详见[入口配置与回退](../../../docs/workbuddy-permission-release.md)。

将演示网关额外接入 `df-permission-demo_default` 网络。仅将 `gateway.dsn` 以只读方式挂载给网关，并确保网关进程用户可读。将 `DATA_FABRIC_WORKBUDDY_DEMO_DSN_FILE` 设为该文件在网关内的绝对路径。示例连接串关闭了 TLS，仅适用于同一宿主机上的隔离演示网络。

`df_demo_reader` 只能读取演示表 `permission_demo.orders`，没有建表、临时表及写入权限。行列权限由网关按登录身份执行。以下命令只验证数据库基线，不经过网关。

```sh
docker compose exec -T df-permission-demo psql -X -U df_demo_reader -d df_permission_demo \
  -c 'SELECT id, region, customer, amount FROM permission_demo.orders ORDER BY id'
```

| id | region | customer | amount |
| --- | --- | --- | --- |
| 1001 | 华东 | 张三 | 8000 |
| 1002 | 华南 | 李四 | 6000 |
| 1003 | 华东 | 王五 | 3000 |

在网关上配置成员仅可读取华东订单的编号后，以成员身份查询应只得到 1001 和 1003。
