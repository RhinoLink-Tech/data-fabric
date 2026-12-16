# 实验性本机 SQLite 配置

[English](sqlite-first-use.md) · [SQLite 原型](sqlite-metadata-prototype-zh.md) · [#444](https://github.com/RhinoLink-Tech/data-fabric/issues/444)

这是使用尚未发布的 SQLite/Core 镜像进行的**本机隔离开发评估**。REST 和 TLS MCP 仅绑定宿主机回环地址，使用短期本机 JWT；它不提供 WorkBuddy 公共平台的 OAuth 自动授权。SQLite 仅用于 debug 模式，不是受支持的生产或高可用方案。Core 包含 MySQL、MariaDB、PostgreSQL 和 Trino，不包含完整连接器目录。

需要 Linux、Docker Compose、Python 3 和 OpenSSL。本机构建会下载基础镜像及依赖；也可以通过远端 CI 验证镜像。请使用隔离机器与数据源。已有 Linux CI 结果不能代表 Docker Desktop 等其他环境。

在仓库根目录执行：

```sh
cd deploy/sqlite
python3 ../../scripts/sqlite/init.py
docker compose --project-name data-fabric-sqlite up --build --detach --wait
curl --fail http://127.0.0.1:8080/health
```

初始化会生成仅属主可访问的 `.env` 和 `tls/` 中的本机证书，并保留已有的有效配置。如果元数据卷已存在但 `.env` 丢失，它会停止，避免默默生成不兼容的密钥。请单独保护并备份原有 `.env` 和凭证密钥环：丢失密钥会导致已存的数据源凭证无法读取。TLS 证书为自签名证书，客户端必须显式信任 `tls/tls.crt`，不要关闭证书验证。两个端口默认只绑定本机，可在受保护的 `.env` 中修改。

为 REST 和 MCP 使用的同一身份生成本机测试令牌：

```sh
DF_TOKEN="$(python3 ../../scripts/mcp/onboard.py token --directory . --user local-operator --tenant local)"
curl --fail -H "Authorization: Bearer $DF_TOKEN" http://127.0.0.1:8080/api/v1/datasources
```

令牌默认有效 15 分钟，不会自动刷新；过期后重新执行生成命令。不要将令牌发到聊天、提交仓库或写入共享日志。MCP 地址为 `https://localhost:8443/mcp`，使用相同令牌。具体客户端能否信任此证书并配置令牌，需要在客户端内验证。这个配置不实现 WorkBuddy 公共平台的自动 OAuth 授权。[Codex 观察记录](sqlite-codex-acceptance-zh.md)说明了一个客户端版本的测试结果及其限制。

通过 REST 注册已授权的只读数据源，再通过 REST 或 MCP 查询；参见 [API 使用说明](../api_usage.md)和 [MCP 工具说明](../mcp-tools.md)。访问 Docker 宿主机上的数据库时可使用 `host.docker.internal`；数据库必须能被容器访问，账号应只拥有目标表的读取权限。

使用当前初始化工具生成的证书进行本机 Codex 试用时，从 `deploy/sqlite` 目录显式设置信任和短时令牌：

```sh
export CODEX_CA_CERTIFICATE="$PWD/tls/tls.crt"
export MCP_ACCESS_TOKEN="$DF_TOKEN"
codex mcp add data-fabric-sqlite --url https://localhost:8443/mcp --bearer-token-env-var MCP_ACCESS_TOKEN
```

在该环境中启动新的 Codex 会话，然后查询有权限访问的数据源。令牌过期后重新生成，并用更新后的环境启动新会话；注册配置保存的是环境变量名，不是令牌。若修改了 `MCP_HTTPS_PORT`，请使用相应端口。初始化会保留已有证书；旧本机证书可能需要规划轮换并重新设置信任。不要关闭 TLS 验证，也不要为了更换证书而替换元数据密钥环。

停止服务但保留元数据：

```sh
docker compose --project-name data-fabric-sqlite down
```

除非明确要丢弃元数据，否则不要加 `--volumes`。备份恢复参见[原型说明](sqlite-metadata-prototype-zh.md#实验性备份与恢复)，并将快照和密钥备份与运行卷分开保存。远端 CI 验证合成 PostgreSQL、TLS MCP、跨租户拒绝、快照恢复和重启；它不代表所有数据库、客户端、平台或灾难恢复场景均已验证。

## Codex 连接排查

以下命令从 `deploy/sqlite` 执行；如果修改过项目名或端口，请使用实际配置。

- **令牌过期或缺失：**为同一用户和租户重新生成令牌，设置 `MCP_ACCESS_TOKEN`，再启动新的 Codex 会话。本机令牌最长有效 15 分钟，不会自动刷新。

  ```sh
  export MCP_ACCESS_TOKEN="$(python3 ../../scripts/mcp/onboard.py token --directory . --user local-operator --tenant local)"
  ```

- **TLS 信任失败：**确认 `CODEX_CA_CERTIFICATE` 指向正确的 `tls/tls.crt`，并确认 URL 主机名与证书一致。可用 `openssl x509 -in tls/tls.crt -noout -ext basicConstraints` 检查；观察到的 Codex 客户端会拒绝旧的 `CA:TRUE` 本机证书。已有证书会保留，必要时规划证书轮换并更新客户端信任；不要替换元数据密钥环或关闭 TLS 验证。
- **服务不可用：**检查 `docker compose --project-name data-fabric-sqlite ps` 和本机网络路由。下面的命令验证证书并访问认证边界；未携带令牌时返回 `401` 属于预期。若出现 TLS 或连接错误，应先排查，再测试权限。

  ```sh
  curl -sS --cacert "$PWD/tls/tls.crt" https://localhost:8443/mcp -o /dev/null -w '%{http_code}\n'
  ```

- **限流（HTTP 429）：**短时间内的握手和工具调用（包括多个本机客户端）可能耗尽默认的对端地址限流桶（每分钟 60 次请求、突发额度 10 次）。网关返回 HTTP `429`，响应头 `Retry-After` 给出建议等待秒数；请至少等待该时间后再重试。部分 Codex 0.177.4 握手在初始化收到 `429` 时会显示为泛化的传输关闭错误，因此应先在客户端或网关输出中确认 `429`，不要把泛化传输错误直接当作限流。可按[安全配置](../configuration.md#security-configuration)设置 `security.rate_limit_per_minute` 和 `security.rate_limit_burst`；不要通过关闭认证、TLS 验证或限流来绕过突发限制。单独的 `503` 与 `error: service_busy` 是并发上限，不是速率限制。

[客户端观察记录](sqlite-codex-acceptance-zh.md)包含一次上游模型重试导致令牌过期和一次 WSL 回环失败；这些现象不代表所有客户端或网络。

## 合成 OIDC 运行时验收

独立的[源码运行时验收测试](../../cmd/server/sqlite_runtime_oidc_test.go)使用临时 HTTPS 身份签发服务和合成签名令牌，验证调试模式 SQLite 与 TLS MCP：覆盖授权查询、缺失或无效令牌、跨租户拒绝，以及重启后查询。该测试不会改变本地 Compose 配置，也不能证明 WorkBuddy 或 Codex 登录流程可用，更不代表 SQLite 已成为受支持的生产部署。

## 仅用于 CI 的资源证据

后续的[等任务元数据对照](equivalent-metadata-comparison-zh.md)让两个后端使用相同镜像、debug 模式、合成数据源和 OIDC 检查。

[SQLite 候选工作流](../../.github/workflows/sqlite-metadata-prototype.yml)从同一源码版本构建 SQLite/Core、Core/MySQL 和完整网关镜像。隔离的首次使用测试会记录镜像已缓存时 Compose 启动到就绪的耗时，并分别在服务就绪后、完成合成 REST/MCP 查询和跨租户拒绝后，记录两个 SQLite 网关容器的 Docker 统计；就绪耗时不包括下载、构建、初始化或人工配置。同一台运行器还会启动独立的 Core/MySQL 参考配置，记录各组件的 Docker 统计和公开接口冒烟结果。工作流制品保留镜像身份、体积和原始日志。

这些是顺序执行的单次观察，不是资源上限或应用性能基准；Docker 内存统计不等于进程 RSS 或峰值内存。MySQL 参考配置还包含合成数据源和测试身份服务，不能将其总量直接与两个 SQLite 网关容器相比。评估新增部署成本时，应把网关和 MySQL 元数据库与已有业务数据源、身份服务分开看。SQLite 使用 debug 模式和本机 JWT，参考配置使用 release 模式和 OIDC；这些结果不能证明安全能力等价、独立用户采用、生产容量或 SQLite 已满足发布条件。

### 首次合成测试观察（2026-12-12）

[隔离工作流](https://github.com/RhinoLink-Tech/data-fabric/actions/runs/48918235833)测试了合并候选 `5a454fe99beff1c19899585b9a6b516773fd28d2`；[制品](https://github.com/RhinoLink-Tech/data-fabric/actions/runs/48918235833/artifacts/16593052403)记录了镜像身份、首次使用/恢复结果和各组件快照。SQLite 在镜像已缓存时，Compose 启动到就绪耗时 11.712 秒；合成首次查询后，API 和 MCP 容器分别为 29.28、27.97 MiB。单独的 Core/MySQL 参考快照中，网关容器分别为 28.28、27.43 MiB，MySQL 元数据库为 442.50 MiB；包含数据源和测试身份服务的整套合成环境为 976.26 MiB。Docker 报告的 SQLite/Core 与 Core/MySQL 镜像分别为 54,309,431 和 56,202,462 字节；这不是仓库下载流量。

SQLite 首次使用、租户拒绝、快照恢复和重启，以及 Core/MySQL 公开接口冒烟均通过。两个配置的身份认证、运行模式和数据源拓扑不同，这些内存值是不同阶段的单次 Docker 快照。结果说明单机场景值得继续验证，不代表安全能力等价或普遍的生产资源节省。

## 备份与恢复 Compose 元数据卷

在 `deploy/sqlite` 目录中创建仅自己可访问的宿主机目录，将运行中数据库的一致性快照保存到新文件。镜像必须已存在于本机，命令不会拉取镜像。快照包含敏感元数据，请妥善保护；原 `.env` 和凭证密钥环需要另行备份，快照不包含解密数据源凭证所需的密钥。

```sh
mkdir -m 700 -p "$HOME/data-fabric-backups"
python3 ../../scripts/sqlite/volume_snapshot.py backup "$HOME/data-fabric-backups/metadata.sqlite"
```

输出文件已存在时命令会拒绝覆盖。脚本读取当前 Compose 配置的元数据路径，并核对运行中的 API/MCP 实例路径和卷；如果配置在服务启动后发生变化，请先核对并统一。服务停止时以当前 Compose 配置选择文件。备份期间不要同时修改配置或重启服务。非默认项目可在 `backup` 前添加 `--project-name NAME`；可选的 `--database NAME.sqlite` 用来确认预期文件名，不能选择其他文件。脚本仅支持元数据卷根目录下的文件。如果快照操作在卷内创建文件后失败，请先检查卷再重试。有服务处于 `paused` 或 `restarting` 时命令会拒绝备份：这类容器仍然存活，其路径和卷无法可靠核对，请先停止或删除它们。

恢复前停止两个服务和其他所有可能访问该卷的进程。使用原 `.env` 和密钥环，将快照恢复为新文件名；脚本不会替换原数据库。使用前请在隔离环境验证恢复结果。以下示例恢复到原卷，因此宿主机快照仍需单独保留：

Docker 检查命令的超时时间为 30 秒；每次快照辅助操作默认为 600 秒。大快照可在 `backup` 或 `restore` 之前指定 `--timeout-seconds N`（1–86400 秒）。超时只会停止本地 Docker 命令行，不代表容器一定停止；重试前请检查项目和卷，保留原数据及密钥。

```sh
docker compose --project-name data-fabric-sqlite down
python3 ../../scripts/sqlite/volume_snapshot.py restore "$HOME/data-fabric-backups/metadata.sqlite" --output-name restored.sqlite
# 后续隔离启动时设置 DATA_FABRIC_SQLITE_PATH=/var/lib/data-fabric/restored.sqlite。
```

脚本会检查所选 Compose 项目的全部容器，只要有容器仍可访问该卷就拒绝恢复。只有 `exited`、`created`、`dead` 视为已停止；`running`、`paused`（`docker compose unpause` 后会恢复）和 `restarting`（会自行重启）都不算停止。脚本无法发现其他项目或进程对该卷的访问。完成恢复不代表密钥环、数据源连接或灾难恢复已经验证；隔离验证之前请保留原元数据和密钥。

## 快照操作故障排查

脚本会给出简短的操作提示，不输出可能包含凭据或配置的 Docker Compose 原始错误。请在私有环境检查，不要将 `.env`、令牌、密钥、SQL 或 Docker 原始输出粘贴到 Issue。

- **找不到 Docker 或 Compose：**安装 Docker 与 Compose 插件，并确保执行用户的 `PATH` 中能找到 Docker。
- **Docker 守护进程不可用：**启动 Docker，并检查当前用户是否有访问权限；命令行工具存在不代表守护进程可以连接。
- **缺少本地镜像：**构建或加载配置所引用的实验性 SQLite 镜像。快照命令使用 `--pull never`，不会自动下载镜像。
- **无法读取配置：**在私有环境检查所选 `.env`、必填项和 Compose 配置，不要公开渲染后的配置。
- **快照辅助命令或传输失败：**检查配置的元数据文件名、镜像和卷权限。重试前先检查所选项目与卷，保留原快照和密钥环。无法安全辨认的错误会显示通用提示，避免泄露原始诊断信息。
- **超时：**本地 Docker 命令停止并不代表容器也已停止。重试前检查项目和卷；确需更长传输时间时再使用 `--timeout-seconds`。
