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
                self.assertEqual(plugin["version"], "1.0.7")
                self.assertEqual(plugin["skills"], ["./skills/data-fabric-expert"])
                self.assertEqual(plugin["agentName"], "data-fabric-source-analyst")
                self.assertEqual(plugin["plugin"], plugin["name"])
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
                self.assertIn("数据源", plugin["quickPrompts"][0]["zh"])
                self.assertIn("可读", plugin["quickPrompts"][0]["zh"])
                for term in ("readable_columns", "row_filter_enforced", "list_access_requests",
                             "get_access_request", "request_data_access", "review_access_request",
                             "activate_access_grant", "withdraw_access_request", "revoke_data_access",
                             "approved_pending_publication", "尚未提交", "禁止把批准与生效合并",
                             "expected_version", "expected_generation", "validate_table_policy"):
                    self.assertIn(term, expert_skill)
                self.assertIn("安全向导", plugin["quickPrompts"][1]["zh"])
                self.assertIn("SQL", plugin["quickPrompts"][2]["zh"])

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
