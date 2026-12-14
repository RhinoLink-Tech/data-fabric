import importlib.util
import itertools
import json
from pathlib import Path
import tempfile
import unittest

MODULE = Path(__file__).with_name("check_results.py")
spec = importlib.util.spec_from_file_location("comparison_results", MODULE)
checker = importlib.util.module_from_spec(spec)
spec.loader.exec_module(checker)


def write_json(path, value):
    path.write_text(json.dumps(value), encoding="utf-8")


def write_lines(path, records):
    path.write_text("".join(json.dumps(record) + "\n" for record in records), encoding="utf-8")


class EvidenceValidationTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.directory = Path(self.temp.name)
        for index, backend in enumerate(checker.BACKENDS, 1):
            prefix = self.directory / f"run-{index}-{backend}"
            components = {"api": 10, "mcp": 20, "source_mysql": 30, "source_postgresql": 40, "issuer": 50}
            if backend == "mysql":
                components["metadata_mysql"] = 60
            summary = {
                "metadata_backend": backend, "server_mode": "debug", "working_tree_dirty": False,
                "source_revision": "same-sha", "gateway_image_id": "same-image",
                "mysql_fixture_image": "mysql-pinned", "postgresql_fixture_image": "pg-pinned",
                "api_and_sources_ready_ns": 1, "mcp_ready_since_start_ns": 2,
                "first_authorized_rest_request_ns": 3, "first_authorized_rest_since_start_ns": 4,
                "periodic_sample_count": 1, "resource_sample_count": 3,
                "post_setup_quiescent_sample": {"component_bytes": components, "gateway_and_metadata_bytes": 90},
                "gateway_and_metadata_sampled_peak_bytes": 95,
            }
            write_json(Path(str(prefix) + "-summary.json"), summary)
            write_lines(Path(str(prefix) + "-resources.jsonl"), [{"phase": p} for p in ("post-setup-quiescent", "workload", "after-workload")])
            acceptance = []
            for case, transport in itertools.product(checker.CASES, checker.SURFACES):
                result = "unsupported" if case in checker.MCP_ONLY and transport == "rest" else "pass"
                acceptance.append({"case": case, "transport": transport, "result": result,
                                   "candidate_sha": "same-sha", "gateway_image_id": "same-image",
                                   "profile": {"metadata_backend": backend, "server_mode": "debug"}})
            write_lines(Path(str(prefix) + "-acceptance.jsonl"), acceptance)
            tasks = [{"type": "run", "gateway_image_id": "same-image", "server_mode": "debug", "metadata_store": backend}]
            for transport, source, scenario in checker.EXPECTED_TASKS:
                tasks.extend({"type": "sample", "result": "pass", "transport": transport, "source": source, "scenario": scenario} for _ in range(20))
                tasks.append({"type": "summary", "transport": transport, "source": source, "scenario": scenario,
                              "successful_sample_count": 20, "failed_sample_count": 0})
            write_lines(Path(str(prefix) + "-tasks.jsonl"), tasks)

    def test_accepts_matching_complete_runs(self):
        result = checker.validate(self.directory)
        self.assertEqual([r["backend"] for r in result["runs"]], list(checker.BACKENDS))
        self.assertTrue((self.directory / "comparison-summary.json").exists())

    def test_rejects_different_gateway_image(self):
        path = self.directory / "run-4-mysql-summary.json"
        data = json.loads(path.read_text(encoding="utf-8"))
        data["gateway_image_id"] = "different"
        write_json(path, data)
        with self.assertRaisesRegex(ValueError, "identity mismatch"):
            checker.validate(self.directory)

    def test_rejects_missing_authorization_case(self):
        path = self.directory / "run-2-sqlite-acceptance.jsonl"
        records = checker.lines(path)
        write_lines(path, [r for r in records if not (r["case"] == "A19" and r["transport"] == "mcp-http")])
        with self.assertRaisesRegex(ValueError, "incomplete acceptance matrix"):
            checker.validate(self.directory)

    def test_rejects_missing_workload_resource_samples(self):
        path = self.directory / "run-3-sqlite-summary.json"
        data = json.loads(path.read_text(encoding="utf-8"))
        data["periodic_sample_count"] = 0
        write_json(path, data)
        with self.assertRaisesRegex(ValueError, "no workload resource samples"):
            checker.validate(self.directory)


if __name__ == "__main__":
    unittest.main()
