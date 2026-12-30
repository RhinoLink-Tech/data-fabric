import contextlib
import hashlib
import importlib.util
import io
import json
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest import mock
from zipfile import ZipFile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
PLACEHOLDER_LABELS = re.compile("\\b(?:candidate|demo|probe)\\b")
MARKET_METADATA = json.loads((HERE / "skill-marketplace-metadata.json").read_text(encoding="utf-8"))


class PackageTest(unittest.TestCase):
    def assert_no_placeholder_labels(self, text):
        self.assertNotRegex(text.lower(), PLACEHOLDER_LABELS)

    def test_placeholder_guard_rejects_each_label(self):
        for label in ("candidate", "demo", "probe"):
            with self.subTest(label=label), self.assertRaises(AssertionError):
                self.assert_no_placeholder_labels("Example " + label.upper() + " text")
        self.assert_no_placeholder_labels("probing and demonstration are ordinary words")

    def test_marketplace_skill_version_is_current_release(self):
        self.assertEqual(MARKET_METADATA["version"], "1.3.0")
        self.assertLessEqual(len(MARKET_METADATA["display_name_en"]), 60)

    def test_marketplace_rejects_an_overlong_english_display_name(self):
        spec = importlib.util.spec_from_file_location("build_packages_name_limit", HERE / "build_packages.py")
        builder = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(builder)
        invalid = dict(MARKET_METADATA)
        invalid["display_name_en"] = "x" * 61
        with tempfile.TemporaryDirectory() as tmp:
            metadata_path = Path(tmp) / "skill-marketplace-metadata.json"
            metadata_path.write_text(json.dumps(invalid), encoding="utf-8")
            with mock.patch.object(builder, "MARKET_METADATA", metadata_path), \
                    self.assertRaisesRegex(ValueError, "at most 60 characters"):
                builder.marketplace_fields()

    def test_build_is_reproducible(self):
        with tempfile.TemporaryDirectory() as one, tempfile.TemporaryDirectory() as two:
            for target in (one, two):
                subprocess.run([sys.executable, str(HERE / "build_packages.py"), target, "--connector-source", "data-fabric-access"], check=True)
            for name in ("data-fabric-workbuddy-connector.zip", "data-fabric-workbuddy-skill.zip"):
                self.assertEqual(hashlib.sha256((Path(one) / name).read_bytes()).digest(), hashlib.sha256((Path(two) / name).read_bytes()).digest())

    def test_build_is_independent_of_build_time(self):
        spec = importlib.util.spec_from_file_location("build_packages", HERE / "build_packages.py")
        builder = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(builder)
        names = ("data-fabric-workbuddy-connector.zip", "data-fabric-workbuddy-skill.zip")
        builds = []
        for now in (1_700_000_000, 1_800_000_000):
            with tempfile.TemporaryDirectory() as tmp,                  mock.patch("time.time", return_value=now),                  mock.patch.object(sys, "argv", ["build_packages.py", tmp]),                  contextlib.redirect_stdout(io.StringIO()):
                builder.main()
                built = {}
                for name in names:
                    data = (Path(tmp) / name).read_bytes()
                    with ZipFile(io.BytesIO(data)) as archive:
                        members = archive.infolist()
                        self.assertTrue(members)
                        for member in members:
                            self.assertEqual(member.date_time, (1980, 1, 1, 0, 0, 0), member.filename)
                    built[name] = hashlib.sha256(data).hexdigest()
                builds.append(built)
        self.assertEqual(builds[0], builds[1])

    def test_expert_package_declares_connector_dependency_and_bundles_skill(self):
        with tempfile.TemporaryDirectory() as tmp:
            subprocess.run([
                sys.executable, str(HERE / "build_expert_package.py"), tmp,
                "--publisher-email", "maintainer@example.com",
            ], check=True)
            with ZipFile(Path(tmp) / "data-fabric-workbuddy-expert.zip") as archive:
                self.assertIsNone(archive.testzip())
                plugin = json.loads(archive.read(".codebuddy-plugin/plugin.json"))
                self.assertEqual(plugin["dependencies"], {"connectors": ["data-connection-analysis"]})
                self.assertEqual(plugin["version"], "1.0.9")
                self.assertEqual(plugin["skills"], ["./skills/data-fabric-expert"])
                self.assertEqual(plugin["agentName"], "data-fabric-source-analyst")
                self.assertEqual(plugin["plugin"], plugin["name"])
                self.assertEqual(plugin["homepage"], "https://datafabric.semovix.com/")
                self.assertEqual(len(plugin["tags"]), 3)
                self.assertEqual(len(plugin["quickPrompts"]), 3)
                self.assertEqual(plugin["defaultInitPrompt"]["zh"], plugin["quickPrompts"][0]["zh"])
                self.assertEqual(plugin["defaultInitPrompt"]["en"], plugin["quickPrompts"][0]["en"])
                self.assertGreaterEqual(len(plugin["displayDescription"]["zh"]), 40)
                self.assertLessEqual(len(plugin["displayDescription"]["zh"]), 50)
                self.assertIn("skills/data-fabric-expert/SKILL.md", archive.namelist())
                self.assertIn("skills/data-fabric-expert/references/data-source-support.md", archive.namelist())
                self.assertIn("connector dependency", archive.read("README.md").decode())
                agent = archive.read("agents/data-fabric-source-analyst.md").decode()
                self.assertIn("authorization before live data is accessible", " ".join(agent.split()))
                self.assertIn("first answer useful questions", agent)
                frontmatter = agent.split("\n---\n", 1)[0]
                self.assertIn("skills:\n  - data-fabric-expert\n", frontmatter)
                self.assertIn("row and column permissions", frontmatter)
                expert_skill = archive.read("skills/data-fabric-expert/SKILL.md").decode()
                self.assertIn("two evidence lanes", expert_skill)
                self.assertIn("产品能力目录（包内静态）", expert_skill)
                self.assertIn("离线 SQL 转换草案", expert_skill)
                self.assertIn("数据连接与多源分析 · SQL 方言转换", expert_skill)
                self.assertIn("RhinoLink-operated online service", expert_skill)
                self.assertIn("Before the first live operation", expert_skill)
                self.assertIn("their own Data Fabric account", expert_skill)
                self.assertNotIn("Data Fabric Self-hosted", expert_skill)
                self.assertNotIn("Data Fabric was not called", expert_skill)
                self.assertNotIn("access token", archive.read(".codebuddy-plugin/plugin.json").decode().lower())
                self.assertEqual(plugin["quickPrompts"][:2], [
                    {"zh": "帮我连接数据源，看看有哪些表。", "en": "Connect a data source and show me its tables."},
                    {"zh": "对比两个库上月的订单总额。", "en": "Compare last month's order totals across two databases."},
                ])
                self.assertTrue(all(len(p["zh"]) <= 18 for p in plugin["quickPrompts"]))
                self.assertEqual(plugin["quickPrompts"][2], {
                    "zh": "用我的数据试试行列权限。",
                    "en": "Try row and column permissions on my data.",
                })
                workflow = expert_skill.split("## 从专家对话使用数据权限", 1)[1].split(
                    "## Live discovery and read-only analysis", 1)[0].strip()
                self.assertIn(workflow, agent)
                self.assertIn("一次只问一个缺失信息", agent)
                self.assertIn("未经明确授权不得替换", expert_skill)
                for term in ("preview_member_access", "publish_member_access", "原样 preview_id",
                             "不能把姓名、邮箱或登录名直接当作授权主体 ID", "不得退回全局策略"):
                    self.assertIn(term, agent)
                self.assertIn("尚未发布", expert_skill)
                example = json.loads(expert_skill.split("~~~json", 1)[1].split("~~~", 1)[0])
                row = example["row_rules"][0]
                self.assertEqual(row["read"], row["metadata"])
                self.assertEqual(row["read"][0]["columns"], ["id"])
                self.assertEqual(row["filters"], [{"column":"status", "from":"fixed", "value":"shipped"}])
                for term in ("readable_columns", "row_filter_enforced", "list_access_requests",
                             "get_access_request", "request_data_access", "review_access_request",
                             "activate_access_grant", "withdraw_access_request", "revoke_data_access",
                             "approved_pending_publication", "尚未提交", "禁止把批准与生效合并",
                             "expected_version", "expected_generation", "validate_table_policy"):
                    self.assertIn(term, expert_skill)
                self.assertIn("连接", plugin["quickPrompts"][0]["zh"])
                self.assertIn("表", plugin["quickPrompts"][0]["zh"])
                self.assertIn("两个库", plugin["quickPrompts"][1]["zh"])
                self.assertIn("订单总额", plugin["quickPrompts"][1]["zh"])
                self.assertEqual([t["zh"] for t in plugin["tags"]], ["数据连接", "跨源分析", "行列权限"])
                self.assertTrue(plugin["displayDescription"]["zh"].startswith("用自然语言设置表、行、列权限"))
                for token in ("SQL", "跨库分析", "申请", "审批"):
                    self.assertIn(token, plugin["displayDescription"]["zh"])
                for lang in ("zh", "en"):
                    self.assertEqual(len({p[lang] for p in plugin["quickPrompts"]}), 3)
                self.assertIn("SQL conversion", expert_skill)

    def test_offline_expert_verification_checks_artifact_and_does_not_echo_contact(self):
        def load_module(name):
            spec = importlib.util.spec_from_file_location(name, HERE / (name + ".py"))
            module = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(module)
            return module

        builder = load_module("build_expert_package")
        with mock.patch.dict(sys.modules, {"build_expert_package": builder}):
            verifier = load_module("verify_expert_compatibility")
        contact = "maintainer@example.com"
        files = builder.package_files(builder.ONLINE_CONNECTOR_SOURCE, contact)
        package = io.BytesIO()
        builder.write_zip(package, files)
        reference = package.getvalue()
        with self.assertRaises(ValueError):
            verifier.compare(reference)
        with mock.patch.object(verifier, "MARKET_SHA256", hashlib.sha256(reference).hexdigest()):
            report = verifier.compare(reference)
            self.assertTrue(report["byte_identical"])
            self.assertEqual(report["scope"], "offline_archive_only")
            self.assertNotIn(contact, json.dumps(report))
            # Two earlier artifacts can share the same version but expose
            # different workflows. Select by content, never version alone.
            for has_demo in (True, False):
                previous = io.BytesIO()
                with ZipFile(previous, "w") as archive:
                    archive.writestr(verifier.PLUGIN, json.dumps({
                        "version": "1.0.7", "quickPrompts": ["a", "b", "c"],
                    }))
                    for name in (verifier.AGENT, verifier.SKILL):
                        archive.writestr(name, "permission_demo" if has_demo else "list_tables")
                comparison = verifier.compare(reference, previous.getvalue())
                for target in ("agent", "skill"):
                    self.assertTrue(comparison["market"]["real_view_in_" + target])
                    self.assertFalse(comparison["legacy"]["real_view_in_" + target])
                    self.assertEqual(comparison["legacy"]["demo_in_" + target], has_demo)
                self.assertNotIn(contact, json.dumps(comparison))
            with mock.patch.object(builder, "expert_agent", return_value="changed instructions"):
                self.assertFalse(verifier.compare(reference)["byte_identical"])
            with self.assertRaises(ValueError):
                verifier.compare(reference + b"changed")

    def test_permission_view_prefers_authorized_sources_and_never_falls_back_to_samples(self):
        for workflow in self.expert_access_workflows():
            view, demo = workflow.split("### 用我的数据试试行列权限。", 1)[1].split(
                "### 明确要求模拟时才用示例数据", 1)
            for term in ("默认用本人已获授权的共享或个人数据源", "调用 permission_view",
                         "缺少工具、无可用来源、范围不符或服务拒绝时，说明原因和一个下一步就停下",
                         "不自动改用模拟数据或普通查询", "不能复用体验确认",
                         "list_data_sources、list_tables、describe_table", "推荐一张", "readable_columns",
                         "禁止抽样、查明细或另行执行 SQL"):
                self.assertIn(term, view)
            self.assertIn("只有用户明确要求模拟数据或虚构示例时才进入本节", demo)
            self.assertIn("缺少工具时说明", demo)
            self.assertIn("不要编造结果或改走其他工具", demo)
            self.assertIn("缺少工具或服务拒绝时明确回复", workflow)
            self.assertIn("当前连接无法修改权限，尚未发布", workflow)
            self.assertIn("不要切换到其他服务、终端或文件", workflow)
            self.assertLess(view.index("describe_table"), view.index("action=preview"))
            for forbidden in ("permission_demo", "action=query", "execute_sql_query", "validate_sql_query",
                              "publish_table_policy", "preview_member_access", "request_data_access"):
                self.assertNotIn(forbidden, view)

    def test_permission_view_preview_names_the_projection_and_requires_restrictions(self):
        for workflow in self.expert_access_workflows():
            view = workflow.split("### 用我的数据试试行列权限。", 1)[1].split("### 明确要求模拟", 1)[0]
            for term in ("action=preview、datasource_id、可选 schema、table_name、columns",
                         "1 至 24 个不重复字段名", "含待隐藏列和筛选列", "不用星号",
                         "hide_columns", "可为空，至少保留一列", "同时传 filter_column 和 filter_value",
                         "等值条件，值用字符串", "否则两者都省略", "不猜筛选值",
                         "隐藏列和筛选行至少选一项", "预览只核对结构，不读明细"):
                self.assertIn(term, view)

    def test_permission_view_confirms_one_real_read_or_cancels(self):
        for workflow in self.expert_access_workflows():
            view = workflow.split("### 用我的数据试试行列权限。", 1)[1].split("### 明确要求模拟", 1)[0]
            for term in ("限制前后的字段和行条件", "查询一次真实数据，最多 5 行，原有授权不变",
                         "不展示 preview_id", "只传 action=confirm 和本人最新的原样 preview_id",
                         "仅在 state=completed", "不得翻页、另查或从历史消息补齐隐藏数据",
                         "取消待确认的预览时只传 action=end 和原样 preview_id，收到 state=ended 再说明已取消",
                         "预览十分钟内有效，确认或取消后即失效", "重新预览并确认",
                         "超时、过期或失败时不自动重试，不得声称查询成功"):
                self.assertIn(term, view)
            self.assertLess(view.index("action=preview"), view.index("确认按这个范围查吗"))
            self.assertLess(view.index("确认按这个范围查吗"), view.index("本人在下一轮明确确认"))
            self.assertLess(view.index("本人在下一轮明确确认"), view.index("action=confirm"))

    def test_permission_demo_starts_with_preview_and_requires_fresh_confirmation(self):
        for workflow in self.expert_access_workflows():
            demo = workflow.split("### 明确要求模拟时才用示例数据", 1)[1].split("### 我能看到", 1)[0]
            for term in ("普通用户登录", "无需管理角色", "只调用 permission_demo",
                         "不会修改共享或私人数据源", "不会授权真实成员", "暂不支持权限体验，尚未生效",
                         '默认只传 `{"action":"preview"}`', "只看华东订单的编号、地区和金额",
                         "实际返回的三行模拟订单", "只问一次", "尚未生效", "下一轮明确确认原草案",
                         "action=confirm", "原样 preview_id", "实际受限订单", "越权验证结果",
                         "不得复述基线里的姓名", "不自动重试确认"):
                self.assertIn(term, demo)
            self.assertLess(demo.index('{"action":"preview"}'), demo.index("下一轮明确确认原草案"))
            self.assertLess(demo.index("下一轮明确确认原草案"), demo.index("action=confirm"))
            self.assertEqual(demo.count("？"), 1)

    def test_permission_demo_queries_fresh_data_and_resets_safely(self):
        for workflow in self.expert_access_workflows():
            demo = workflow.split("### 明确要求模拟时才用示例数据", 1)[1].split("### 我能看到", 1)[0]
            for term in ("每次追问示例数据都必须重新调用 permission_demo", "action=query",
                         "可省略 columns", '{"action":"query","columns":["customer"]}', "不得从历史消息、基线或缓存还原受限数据",
                         "修改范围时重新调用 action=preview", "等待下一轮确认", "华东", "华南",
                         "非空英文字段数组且必须含 id", "id、region、amount、customer",
                         "重置时调用 action=end", "十分钟自动到期", "不复用体验确认"):
                self.assertIn(term, demo)
            for forbidden in ("publish_table_policy", "preview_member_access", "request_data_access"):
                self.assertNotIn(forbidden, demo)

    def test_permission_demo_custom_dataset_uses_business_fields(self):
        for workflow in self.expert_access_workflows():
            demo = workflow.split("### 明确要求模拟时才用示例数据", 1)[1].split("### 我能看到", 1)[0]
            examples = [json.loads(fragment) for fragment in re.findall(r"`([{].*?[}])`", demo)]
            self.assertEqual(examples[0], {"action": "preview"})
            self.assertEqual(examples[1], {
                "action": "preview", "dataset": "员工", "fields": ["工号", "部门", "姓名", "薪资"],
                "filter_field": "部门", "region": "A组", "columns": ["工号", "部门"],
            })
            self.assertIn({"action": "query", "columns": ["薪资"]}, examples)
            for term in ("不追问业务类型", "员工、库存", "2 至 24 个不重复的中英文列名",
                         "必须属于 fields", "非空子集，无需 id", "“A组”或“B组”", "省略默认为“A组”",
                         "自定义表使用对应字段原名", "换业务类型先调用 action=end",
                         "确认旧体验已结束后再预览新主题"):
                self.assertIn(term, demo)

    def test_permission_demo_limits_real_sources_to_explicit_schema_discovery(self):
        for workflow in self.expert_access_workflows():
            demo = workflow.split("### 明确要求模拟时才用示例数据", 1)[1].split("### 我能看到", 1)[0]
            for term in ("任何主题、任何来源都只用模拟数据", "仅当用户明确要求参照已授权的共享或个人表结构时",
                         "list_data_sources、list_tables、describe_table", "只取当前身份可见的字段名",
                         "绝不查询真实数据或执行 SQL", "只把必要的表和列标识符用于模拟",
                         "严禁传入真实行值、凭据", "不得读取、提交或声称发布真实权限"):
                self.assertIn(term, demo)
            for forbidden in ("execute_sql_query", "validate_sql_query", "get_table_policy", "publish_table_policy"):
                self.assertNotIn(forbidden, demo)

    def test_expert_limits_chinese_queries_to_the_requested_source(self):
        for workflow in self.expert_access_workflows():
            query = workflow.split("### 帮我申请", 1)[0]
            for term in ("所有过程消息和最终结果都用自然、简短的中文", "调用工具前后的进度",
                         "只检查指定目标", "立即停止", "不调用 list_access_requests",
                         "只说本次核实的可见范围和一个下一步", "业务订单里能看到金额吗",
                         "不得转查限时订单", "不要试查隐藏列"):
                self.assertIn(term, query)

    def test_expert_proposes_minimal_discovery_for_assisted_queries(self):
        for workflow in self.expert_access_workflows():
            request = workflow.split("### 帮我申请", 1)[1].split("### 哪些申请", 1)[0]
            for term in ("用 list_data_sources 将 source_id 与实际名称核对", "核对不成功就停止",
                         "同一绑定的 read 和 metadata 上限", "尚不可发现或可见性未知",
                         "先识别字段才能查询", "已确认能发现的列不重复申请", "确认一起申请吗",
                         'read=["id"]、metadata=["id"]', "明确只申请读取、不申请发现",
                         "metadata=[]", "授权后也可能无法查询", "不扩大范围或擅自降级提交",
                         "修改任何范围后必须重新确认", "用户明确确认该草案后才调用 request_data_access"):
                self.assertIn(term, request)
            self.assertNotIn("未请求发现时用空数组", request)

    def expert_access_workflows(self):
        spec = importlib.util.spec_from_file_location("workbuddy_expert", HERE / "build_expert_package.py")
        builder = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(builder)
        for source in (builder.ONLINE_CONNECTOR_SOURCE, builder.SELF_HOSTED_CONNECTOR_SOURCE):
            files = builder.package_files(source, "maintainer@example.com")
            for path in ("agents/data-fabric-source-analyst.md", "skills/data-fabric-expert/SKILL.md"):
                yield files[path].decode().split("## 从专家对话使用数据权限", 1)[1]

    def test_expert_covers_onboarding_recovery_and_federated_queries(self):
        with tempfile.TemporaryDirectory() as tmp:
            subprocess.run([
                sys.executable, str(HERE / "build_expert_package.py"), tmp,
                "--publisher-email", "maintainer@example.com",
            ], check=True)
            with ZipFile(Path(tmp) / "data-fabric-workbuddy-expert.zip") as archive:
                skill = archive.read("skills/data-fabric-expert/SKILL.md").decode()
                agent = archive.read("agents/data-fabric-source-analyst.md").decode()
                for token in (
                    "begin_data_source_onboarding",
                    "get_data_source_onboarding_status",
                    "same MCP identity",
                    "pending status is not a completed creation",
                    "authenticated browser",
                    "instance and onboarding type policies",
                    "network path",
                    "Re-discover tools after authorization changes",
                    "HTTP 401",
                    "HTTP 403",
                    "HTTP 5xx",
                    "automatically retry source creation",
                    "federation engine",
                    "catalogs",
                    "fetch_next_batch",
                    "label the result partial",
                    "explicit confirmation",
                ):
                    self.assertIn(token, skill)
                self.assertIn("SQL\nconversion alone does not require table discovery", agent)
                self.assertNotIn("data-fabric-selfhost", skill)
                flattened = " ".join(skill.split())
                self.assertIn("service-generated conversion", flattened)
                self.assertIn("does not execute the SQL or prove its syntax", flattened)
                self.assertIn("Do not automatically execute SQL merely", flattened)
                self.assertNotIn("service-verified conversion", flattened)

    def test_self_hosted_expert_override_has_matching_guidance(self):
        with tempfile.TemporaryDirectory() as tmp:
            subprocess.run([
                sys.executable, str(HERE / "build_expert_package.py"), tmp,
                "--publisher-email", "maintainer@example.com",
                "--connector-source", "data-fabric-selfhost",
            ], check=True)
            with ZipFile(Path(tmp) / "data-fabric-workbuddy-expert.zip") as archive:
                plugin = json.loads(archive.read(".codebuddy-plugin/plugin.json"))
                self.assertEqual(plugin["dependencies"], {"connectors": ["data-fabric-selfhost"]})
                expert_skill = archive.read("skills/data-fabric-expert/SKILL.md").decode()
                self.assertIn("Data Fabric Self-hosted", expert_skill)
                self.assertIn("own service endpoint", expert_skill)
                self.assertNotIn("RhinoLink-operated online service", expert_skill)

    def test_expert_builder_rejects_missing_publisher_contact(self):
        with tempfile.TemporaryDirectory() as tmp:
            result = subprocess.run([
                sys.executable, str(HERE / "build_expert_package.py"), tmp,
                "--publisher-email", "not-an-email",
            ], text=True, capture_output=True)
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("monitored publisher contact", result.stderr)

    def test_optional_base_url_mode_uses_complete_https_origin(self):
        with tempfile.TemporaryDirectory() as tmp:
            subprocess.run([sys.executable, str(HERE / "build_packages.py"), tmp, "--url-mode", "base-url"], check=True)
            with ZipFile(Path(tmp) / "data-fabric-workbuddy-connector.zip") as archive, \
                 ZipFile(Path(tmp) / "data-fabric-workbuddy-skill.zip") as standalone:
                meta = json.loads(archive.read("connector-meta.json"))
                config = json.loads(archive.read("mcp.json"))
                fields = {f["key"]: f for f in json.loads(archive.read("token-schema.json"))["fields"]}
                server = config["mcpServers"][meta["source"]]
                self.assertEqual(server["url"], "${DATA_FABRIC_BASE_URL}/mcp")
                self.assertEqual(server["url"].replace("${DATA_FABRIC_BASE_URL}", "https://example.test:8443"), "https://example.test:8443/mcp")
                self.assertEqual(fields["DATA_FABRIC_BASE_URL"]["type"], "text")
                self.assertTrue(fields["DATA_FABRIC_BASE_URL"]["required"])
                self.assertNotIn("DATA_FABRIC_MCP_ENDPOINT", fields)
                guide = standalone.read("references/workbuddy-setup-zh.md").decode()
                self.assertIn("完整 HTTPS 服务根地址", guide)
                self.assertIn("不含 /mcp 和末尾斜杠", guide)

    def test_enterprise_source_matches_mcp_server(self):
        with tempfile.TemporaryDirectory() as tmp:
            subprocess.run([sys.executable, str(HERE / "build_packages.py"), tmp, "--connector-source", "data-fabric-access"], check=True)
            with ZipFile(Path(tmp) / "data-fabric-workbuddy-connector.zip") as archive:
                meta = json.loads(archive.read("connector-meta.json"))
                config = json.loads(archive.read("mcp.json"))
                self.assertEqual(meta["source"], "data-fabric-access")
                self.assertEqual(list(config["mcpServers"]), ["data-fabric-access"])
                self.assertEqual(config["mcpServers"]["data-fabric-access"]["url"], "https://${DATA_FABRIC_MCP_ENDPOINT}")

    def test_archives_preserve_skill_and_reference_credential_form(self):
        with tempfile.TemporaryDirectory() as tmp:
            subprocess.run([sys.executable, str(HERE / "build_packages.py"), tmp], check=True)
            with ZipFile(Path(tmp) / "data-fabric-workbuddy-connector.zip") as connector, \
                 ZipFile(Path(tmp) / "data-fabric-workbuddy-skill.zip") as standalone:
                self.assertIsNone(connector.testzip())
                self.assertIsNone(standalone.testzip())
                meta = json.loads(connector.read("connector-meta.json"))
                config = json.loads(connector.read("mcp.json"))
                form = json.loads(connector.read("token-schema.json"))
                for key in ("name", "name_en", "description", "description_zh", "description_en", "source", "examples_zh", "examples_en"):
                    self.assertTrue(meta.get(key), key)
                self.assertEqual(meta["auth_mode"], "token")
                self.assertEqual(meta["minWorkbuddyVersion"], "4.24.0")
                self.assertEqual(len(config["mcpServers"]), 1)
                server = config["mcpServers"][meta["source"]]
                self.assertEqual(server["type"], "streamableHttp")
                # WorkBuddy rejects URL templates without an explicit protocol.
                self.assertEqual(server["url"], "https://${DATA_FABRIC_MCP_ENDPOINT}")
                self.assertEqual(server["url"].replace("${DATA_FABRIC_MCP_ENDPOINT}", "example.test:8443/mcp"), "https://example.test:8443/mcp")
                refs = set(re.findall(r"\$\{([A-Z_]+)\}", json.dumps(server)))
                fields = {field["key"]: field for field in form["fields"]}
                self.assertEqual(refs, set(fields))
                self.assertEqual(fields["DATA_FABRIC_ACCESS_TOKEN"]["type"], "password")
                self.assertTrue(all(field["required"] for field in fields.values()))
                for path in (ROOT / "skills/data-fabric-query").rglob("*"):
                    if not path.is_file():
                        continue
                    rel = path.relative_to(ROOT / "skills/data-fabric-query").as_posix()
                    a = connector.read("skills/data-fabric-access/" + rel)
                    b = standalone.read(rel)
                    if rel.endswith(".md"):
                        self.assert_no_placeholder_labels(a.decode())
                    if rel != "SKILL.md":
                        self.assertEqual(a, b)
                        self.assertEqual(a, path.read_bytes())
                    else:
                        original_body = path.read_text().split("\n---\n", 1)[1]
                        self.assertEqual(a.decode().split("\n---\n", 1)[1], original_body)
                        self.assertEqual(b.decode().split("\n---\n", 1)[1], original_body)
                        self.assertIn("name: data-fabric-access", a.decode().split("\n---\n", 1)[0])
                        self.assertIn("name: data-fabric-connections", b.decode().split("\n---\n", 1)[0])
                        for key in ("display_name:", "display_name_en:", "description_zh:",
                                    "description_en:", "version:", "author:"):
                            self.assertIn(key, a.decode().split("\n---\n", 1)[0])
                            self.assertIn(key, b.decode().split("\n---\n", 1)[0])
                guide_path = "references/workbuddy-setup-zh.md"
                entry = standalone.read("SKILL.md").decode()
                self.assertIn(guide_path, entry)
                guide = standalone.read(guide_path).decode()
                self.assertIn("list_source_types", guide)
                self.assertIn("begin_data_source_update", guide)
                self.assertIn("begin_data_source_onboarding", entry)
                self.assertIn("get_data_source_onboarding_status", entry)
                self.assertIn("begin_data_source_update", entry)
                self.assertIn("get_data_source_update_status", entry)
                self.assert_no_placeholder_labels(entry)
                frontmatter = entry.split("\n---\n", 1)[0]
                for key in ("display_name", "display_name_en", "description_zh", "description_en", "version", "author"):
                    self.assertIn(f"{key}: {json.dumps(MARKET_METADATA[key], ensure_ascii=False)}", frontmatter)
                for key in ("examples_zh", "examples_en"):
                    self.assertIn(f"{key}:\n", frontmatter)
                    for example in MARKET_METADATA[key]:
                        self.assertIn(f"  - {json.dumps(example, ensure_ascii=False)}", frontmatter)
                self.assertIn("allowed_by_instance_type_policy", entry)
                self.assertIn("allowed_by_onboarding_type_policy", entry)
                self.assertIn("TLS with verified server identity", entry)
                self.assertIn("These tools must be enabled", entry)
                self.assertIn("Say explicitly that Data Fabric was not called", entry)
                self.assertIn("Installing this standalone Skill does **not** install", entry)
                self.assertIn("Data Fabric Self-hosted", entry)
                self.assertIn("not a verified `translate_sql` result", entry)
                tool_reference = standalone.read("references/tools.md").decode()
                self.assertRegex(tool_reference, r"no Data Fabric tool result is\s+available")
                self.assertIn("do not use a manually inferred SQL rewrite", tool_reference)
                self.assertIn("自己部署", meta["description_zh"])
                self.assertEqual(meta["version"], "1.2.1")
                self.assertEqual(meta["source"], "data-fabric-selfhost")
                self.assertIn("name: data-fabric-connections", entry.split("\n---\n", 1)[0])
                self.assertIn("manage an existing source", entry.lower())
                self.assertNotIn("data-fabric-access/SKILL.md", standalone.namelist())
                connector_icon = connector.read("icon.png")
                self.assertTrue(connector_icon.startswith(b"\x89PNG\r\n\x1a\n"))
                self.assertEqual(standalone.read("icon.png"), connector_icon)


if __name__ == "__main__":
    unittest.main()
