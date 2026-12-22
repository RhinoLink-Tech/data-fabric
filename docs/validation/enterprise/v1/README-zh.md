# 企业数据权限验收基线

这是 [#958](https://github.com/RhinoLink-Tech/data-fabric/issues/958) 的首阶段评审材料，使用合成订单，当前处于待评审状态。

四条订单中，A 租户东区有 E01、E02，南区有 S01。B 租户东区有 B01。验收时，A 东区成员只应看到 E01、E02 的订单号和状态。B 东区成员只应看到 B01。金额只对获得明确授权的复核员开放。

[机器可读矩阵](matrix.json)列出 10 个身份、39 个场景，以及对应的读取、拒绝、审计和清理预期。[权限边界说明](architecture-decision.md)说明各入口的现有能力和需要决定的问题。[基线报告](baseline-report.md)记录了每项测试的实际结果和环境。

本次在 PostgreSQL 17.11 中核对了四条数据的预期结果，并运行现有授权组件测试。独立的网关参考环境还验证了 REST 与远程 MCP 的一部分现有能力。**行级权限、完整审批流程以及真实 WorkBuddy 客户端尚未完成验收。**

在仓库根目录运行以下命令可以复查本地矩阵与 PostgreSQL 样本。需要 Go 1.26.1、Linux 和 Docker。

```sh
go test -count=1 -run '^TestEnterpriseMatrix' ./internal/security ./scripts/validation/enterprise
bash scripts/validation/enterprise/run-postgres.sh
```

第二条命令只创建一个无网络端口的临时数据库容器，完成核对后删除。具体镜像、替代拉取方式和限制见[运行说明](README.md)。
