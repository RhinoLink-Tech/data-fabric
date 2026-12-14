# 等任务的元数据后端合成对照

[English](equivalent-metadata-comparison.md) · [实验性 SQLite 首次使用](sqlite-first-use-zh.md) · [跟踪 Issue #930](https://github.com/RhinoLink-Tech/data-fabric/issues/930)

这是判断单机 SQLite 元数据方案是否值得继续投入的隔离工程实验，不是已发布的 SQLite 版本、生产性能基准、容量保证或发布模式安全评估。MySQL 仍是受支持的元数据方案。

## 保持一致的条件

[对照工作流](../../.github/workflows/metadata-comparison.yml)从同一源码构建**一个**实验性 SQLite/Core 网关镜像，两个后端使用相同镜像 ID。两边都运行独立的 API 和 TLS MCP 容器，使用 `debug` 模式、相同只读保护、合成 REST 身份、OIDC 签发服务、MCP scope、表列策略、固定版本的 MySQL 与 PostgreSQL 数据源，以及相同的顺序 REST/MCP 查询。MySQL 元数据需要单独的数据库容器；SQLite 在同一宿主机上使用一个共享命名卷。实验不会访问已有部署或业务数据。

两边执行相同的发现、参数、结果、缺失/无效/过期凭据、OIDC issuer/audience/scope、租户隔离和列拒绝检查。MySQL 元数据库服务中断场景明确不纳入：SQLite 没有可单独停止的数据库服务。随后对 8 组传输方式、数据源和首页/完整结果组合分别预热 5 次、计时 20 次。安全、结果或样本检查失败会使实验失败。

## 测量与证据

工作流先拉取固定的数据源镜像和声明的构建基础镜像，分别记录拉取与网关构建耗时，然后按 **MySQL → SQLite → SQLite → MySQL** 顺序启动全新的隔离项目。它记录镜像 ID、Docker 报告的镜像大小、`docker save` 压缩大小、启动阶段、首次获得授权 REST 结果的时间以及每次查询样本。原始日志说明启动计时包括的配置、身份和数据源注册环节；计时不包含镜像下载/构建和人工操作，也不代表完整安装时间。

初始化并短暂静置后，工作流记录各容器的 Docker 统计；在验收和查询过程中每两秒采样，分别计算各组件的采样最大值，以及**同一次采样**中的网关加元数据总量最大值。数据源、身份服务、元数据和网关的完整快照保存在 JSONL 中。这是**Docker 工作集的采样观察值**，不是进程 RSS 或保证捕获的真实峰值，短时峰值可能落在采样间隔中。数据源和身份服务单独报告，不应把已有业务服务算作新增网关成本。各次实验使用各自的临时项目、身份和卷。

工作流保留原始验收、查询、资源、运行日志、镜像和耗时文件以及校验后的汇总。如果源码或镜像 ID 不一致、组件样本缺失、验收失败或任务样本不完整，实验会失败。最新运行链接和结果记录在 [#930](https://github.com/RhinoLink-Tech/data-fabric/issues/930)。

## 如何解读

计时运行前镜像已缓存，并通过 ABBA 顺序降低固定次序的影响；宿主机页面缓存、运行器负载、构建缓存、Docker 采样本身带来的干扰、统计口径和元数据初始化差异仍会影响结果。每种后端的两次运行只能辅助判断可重复性，不能得出统计意义上的性能结论。Docker 报告的镜像大小与 `docker save` 压缩大小都不是镜像仓库的下载流量。不能把这次 debug 模式实验与受支持的 release 模式配置当成安全等价。

真实 Codex/WorkBuddy 客户端使用和令牌续期仍由 [#926](https://github.com/RhinoLink-Tech/data-fabric/issues/926)跟进；版本升级与隔离回滚仍由 [#929](https://github.com/RhinoLink-Tech/data-fabric/issues/929)跟进。[#444](https://github.com/RhinoLink-Tech/data-fabric/issues/444) 中的 SQLite 仍是未发布的实验方案；是否打包或设为默认值仍需单独的安全、运维和采用证据。
