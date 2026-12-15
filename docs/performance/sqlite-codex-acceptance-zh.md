# 实验性 SQLite：Codex 客户端观察记录

[English](sqlite-codex-acceptance.md) · [首次使用配置](sqlite-first-use-zh.md) · [跟踪问题 #926](https://github.com/RhinoLink-Tech/data-fabric/issues/926)

2026 年 12 月 14 日，维护者使用合成订单和真实 Windows Codex CLI 测试了实验性 SQLite 配置。这不是独立用户安装测试，也没有验收 Agent Skill。SQLite 仍是实验性、未发布方案。

## 环境

网关源码为 `b9d130184e119f560b226d46b1cb72a78ec9ba6b`，使用 Go 1.26.1 和 SQLite/Core 标签构建。本地 Docker 镜像 `sha256:097a23bc0e45e967bef4d1984fe3ae2212381dc50c9d7ea241ade8ee0d7ec477` 组合了该网关、本机已有的 Data Fabric Alpine 运行时和 SQLGlot 30.23.0。它**不是**标准 `Dockerfile.sqlite` 镜像，也不是发布产物；其大小和耗时不能作为部署资源结论。

客户端为 Windows 11 专业版 10.0.26100 上的 Codex CLI 0.177.4。Docker 29.10.1 和 Compose 5.8.1 运行在 WSL 的 Ubuntu 26.04.1 LTS 中。临时 PostgreSQL 数据源包含只读账号和三条合成订单。测试忽略了客户端已有配置，并通过 `CODEX_CA_CERTIFICATE` 显式信任测试证书，始终保持 TLS 验证。由于 WSL 常用的 `127.0.0.1` 路由不可用，测试使用本地回环别名和临时 Windows 回环字节转发；这是本机环境的测试调整，不是推荐的公开部署方式。

## 结果和边界

旧初始化工具生成的自签名证书带有 `CA:TRUE`。即使显式信任该证书，测试中的 Codex 仍拒绝 TLS 握手；改用独立测试 CA 签发的服务端证书后成功。`CA:FALSE` 的自签名服务端证书也成功完成 Codex 初始化和查询。初始化工具现在为新配置生成后一种证书，并保留已有证书和私钥。

完整配置重启前，`team-a` 的 `alice` 通过 Codex 查询到预期的三条合成订单；`team-b` 的 `bob` 查询同一数据源时收到无权访问结果。单独重启 MCP 后，Codex 查询也成功。首次 Codex 调用耗时 149.7 秒，其中包括上游模型 WebSocket 多次超时和回退 HTTP，不能视作网关查询延迟。自定义镜像已经构建后，临时 Compose 启动、数据源配置到首次 REST 查询耗时 14.7 秒，不含镜像构建、客户端配置和人工操作。

使用原元数据卷和凭证密钥环重新创建 API 与 MCP 容器后，直接 MCP 协议检查验证了新证书、主机名、授权三行结果和跨租户拒绝；缺失及无效令牌均返回 HTTP 401。完整重启后的一次 Codex 尝试在上游模型连接上重试约 25 分钟，15 分钟测试令牌因此过期，客户端收到认证错误，未能完成预期的跨租户检查。随后使用新令牌再次通过 Codex 验证，完整重启后返回了三条授权数据，并拒绝了另一租户；分别耗时 145.7 秒和 147.0 秒，均包含上游模型重试。

常规本机配置和 Codex 接入见[首次使用指南](sqlite-first-use-zh.md)。令牌过期时重新生成，并在更新后的环境中启动新的 Codex 会话。TLS 失败时核对地址主机名和客户端信任的证书；旧证书会被保留，可能需要规划轮换。服务不可用时检查所选 Compose 项目的健康状态和本机网络路由。不要关闭 TLS 验证，也不要分享令牌、私钥或原始配置。

上述 2026 年 12 月 14 日的观察仅覆盖一个客户端版本、一个本机组装镜像和一个合成数据源；不代表 WorkBuddy 兼容性、独立用户首次使用体验、所有 Windows/WSL 环境、所有客户端版本或生产发布结论。#926 保持开放，等待其余独立客户端证据。


## 标准镜像的自动化客户端检查

[SQLite 镜像工作流](../../.github/workflows/sqlite-metadata-prototype.yml)还会在干净的 Linux 运行器上构建仓库中的标准实验性 `Dockerfile.sqlite` 镜像，并使用合成 PostgreSQL 数据源运行已记录的 Compose 配置。为保持隔离，Docker 会自动分配回环端口，测试在重启后重新读取端口。该检查安装固定版本的 Codex CLI 0.177.4，通过其 app-server API 作为真实的程序化 MCP 客户端，显式验证本地 TLS，并分别生成短期身份。它校验授权身份返回的三条有序合成订单、另一租户的来源访问拒绝，以及使用原密钥材料从快照恢复后的两项结果。由于前面的 MCP 检查共用默认的来源地址限流额度，工作流在每次 Codex 检查前等待十秒让突发额度恢复；这是测试节奏，不是安装耗时。

工作流成功时，`experimental-sqlite-image` 制品记录候选源码版本、镜像身份、操作系统、Docker、Compose、Node 和客户端版本以及 Compose 验收日志；引用结果前应检查具体运行和状态。该探针不调用模型，也不验证 Skill 或独立人员安装体验；它不能证明 WorkBuddy 兼容性或生产可用性。SQLite 仍属实验方案，[#926](https://github.com/RhinoLink-Tech/data-fabric/issues/926)继续跟踪剩余的常规交互客户端验收。
