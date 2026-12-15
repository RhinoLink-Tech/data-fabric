# 下一次补丁版本准备

[English](next-patch-preparation.md) · [发布流程](../releasing.md) · [当前正式版](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.1.0)

本文是**准备记录，不代表已经发布新版本，也不承诺版本号或日期**。完成下列检查后，可以考虑 `v2.1.1` 等补丁版本；当前已发布的正式版仍是 v2.1.0。

以下范围依据 2026-12-15 的主线 `afd8a7062942b78d44f955019f32902cc84e70a6`，与 v2.1.0 源码 `4021936f37a635491a223e0a823dcb234e0bb0aa` 对照。冻结版本前应重新查看[最新差异](https://github.com/RhinoLink-Tech/data-fabric/compare/v2.1.0...master)、开放议题和候选 SHA；此快照不自动包含之后的工作。

## 候选变更及边界

| v2.1.0 后的变更 | 当前状态与发布表述 |
| --- | --- |
| Oracle 分页 | [#918](https://github.com/RhinoLink-Tech/data-fabric/pull/918)在批量分页前去掉一个末尾语句结束符，并拒绝有歧义的多语句。该修复已在本次主线快照中，不在 v2.1.0 镜像中。Oracle 的准确操作与版本范围以[连接器目录](../data-source-support.md)为准。 |
| WorkBuddy Expert | [#917](https://github.com/RhinoLink-Tech/data-fabric/pull/917)准备了默认使用线上连接器的 Expert v1.0.4，并保留显式自托管构建选项。合入时该包尚未提交 WorkBuddy，也未由独立用户完成测试。发布前应单独核实平台现状；仓库合入不等于市场包已发布。 |
| v2.1.0 压缩包恢复与说明 | [#920](https://github.com/RhinoLink-Tech/data-fabric/pull/920)将 v2.1.0 压缩包身份加入当前**外部**恢复工具，并修正安装及状态说明。v2.1.0 原始压缩包、随附工具和镜像均未修改。已用合成数据演练发布包与镜像恢复；用户仍需验证自己的备份与密钥。 |
| 本地 MCP TLS 兼容 | [#939](https://github.com/RhinoLink-Tech/data-fabric/pull/939)为新初始化的本地配置生成服务端证书。已有证书和密钥保持不变；旧本地证书可能需要有计划地轮换并重新设置信任。修复在主线中，尚不在 v2.1.0 压缩包或镜像中。 |
| 实验性 SQLite 快照安全 | [#933](https://github.com/RhinoLink-Tech/data-fabric/pull/933)在相关服务暂停或重启时拒绝操作；[#934](https://github.com/RhinoLink-Tech/data-fabric/pull/934)限制 Docker 操作等待时间；[#938](https://github.com/RhinoLink-Tech/data-fabric/pull/938)在清理失败时保留原始错误。Docker 命令超时不代表容器已停止；安全清理自有临时文件仍由 [#927](https://github.com/RhinoLink-Tech/data-fabric/issues/927)跟踪。这些改动适用于实验配置。 |
| 轻量化与客户端证据 | [#921](https://github.com/RhinoLink-Tech/data-fabric/pull/921)和 [#935](https://github.com/RhinoLink-Tech/data-fabric/pull/935)增加完整构建/Core 及等任务元数据合成对照。Core 与 SQLite 仍属实验性、尚未发布。已有范围受限的 Codex 运行记录，但标准镜像的客户端验收仍由 [#926](https://github.com/RhinoLink-Tech/data-fabric/issues/926)跟踪。另见 [#448](https://github.com/RhinoLink-Tech/data-fabric/issues/448)和 [#444](https://github.com/RhinoLink-Tech/data-fabric/issues/444)。 |

当前已发布配置为单机 `linux/amd64`、MySQL 元数据以及独立的 REST/MCP 进程，不承诺 HA、故障切换、生产容量、SLA、所有连接器兼容或市场验收。下一版应按其实际制品和测试结果说明范围。

## 发布前必须完成

1. 选择版本并冻结主线上准确的候选 SHA；核对[未发布变更记录](../../CHANGELOG.md)、版本化安装/升级指南、支持目录、许可材料与已知问题。解决发布阻塞项并记录接受的风险。
2. 完成准确候选版本的 CI，包括适用的数据源契约、REST/MCP、安全、构建和恢复检查；按[发布流程](../releasing.md)核对制品、许可与来源证明。
3. 批准的标签工作流生成固定摘要镜像后，使用该镜像执行干净安装和公开接口验收。独立核对下载的源码包及校验和；不要套用 v2.1.0 或旧预览版的验收结果。
4. 完成[源码包恢复检查](../releasing.md#gate-archive-based-recovery-for-each-new-release)：将新源码包最终摘要、源码版本和镜像摘要加入当前外部恢复工具，并对该源码包与镜像执行隔离恢复验收。新版工具放在不可变解压目录之外，发布说明需明确这一点。
5. 核对中英文指南链接、发布说明、附件校验和及支持限制。WorkBuddy 市场提交和客户端验收需要单独确认；没有对应证据时不要宣称广泛采用、模型准确率、付费需求或 SLA。

## 发布说明草稿

以最终范围和验收为准：“此候选版本修复 SQL 末尾带结束符时的 Oracle 批量分页、完善源码包恢复说明，并为新建本地 MCP 配置生成兼容的服务端证书。实验性 SQLite 快照工具也得到安全改进。仓库准备了 WorkBuddy Expert 包；市场可用性需要单独完成平台步骤。”不符合最终标签制品或平台现状的句子，应在发布前修改或删除。
