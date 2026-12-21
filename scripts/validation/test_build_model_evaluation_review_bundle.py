import hashlib
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from build_model_evaluation_review_bundle import (
    BUNDLE_FILES,
    DEFAULT_CORPUS,
    DEFAULT_WORKSHEET,
    ReviewBundleError,
    build_review_bundle,
    verify_review_bundle,
)


class ModelEvaluationReviewBundleTests(unittest.TestCase):
    def _write_json(self, path: Path, value: dict) -> None:
        path.write_text(json.dumps(value), encoding="utf-8")

    def _candidate_record(self) -> dict:
        return {
            "arm": "native-mcp",
            "corpus_id": "fixed-model-v1",
            "corpus_version": "v1",
            "model": "approved-model",
            "provider_mode": "bounded",
            "skill_sha256": "a" * 64,
            "max_provider_tokens": 100,
            "max_tool_calls": 12,
            "max_turns": 12,
            "results": [
                {
                    "id": "M01",
                    "final_answer": "sk-sensitive-terminal-answer",
                    "fixture_profile": "postgres://private-host.example/synthetic",
                    "tool_calls": [{"authorization": "Bearer hidden"}],
                    "gateway_tool_calls": [{"sql": "SELECT secret"}],
                    "prompt_tokens": 4,
                    "completion_tokens": 2,
                    "elapsed_millis": 5,
                    "unrelated_secret": "do not copy",
                }
            ],
        }

    def _baseline_record(self) -> dict:
        return {
            "arm": "unchanged-client",
            "client_path": "/private/host/path/client.py",
            "tasks": ["M01"],
            "results": [{"id": "M01", "output": "password=do-not-copy"}],
        }

    def _complete_record(self, arm: str, model: str = "approved-model", fixture_prefix: str = "shared") -> dict:
        corpus = json.loads(DEFAULT_CORPUS.read_text(encoding="utf-8"))
        return {
            "arm": arm,
            "corpus_id": corpus["corpus_id"],
            "corpus_version": corpus["corpus_version"],
            "model": model,
            "provider_mode": "bounded",
            "skill_sha256": "b" * 64,
            "max_provider_tokens": 50000,
            "max_tool_calls": 12,
            "max_turns": 12,
            "results": [
                {
                    "id": task["id"],
                    "final_answer": f"private-{task['id']}",
                    "fixture_profile": f"{fixture_prefix}-{task['id']}",
                    "tool_calls": [],
                    "gateway_tool_calls": [],
                    "prompt_tokens": 1,
                    "completion_tokens": 1,
                    "elapsed_millis": 1,
                }
                for task in corpus["tasks"]
            ],
        }

    def test_bundle_is_redacted_and_reports_incomplete_comparison(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            candidate = root / "candidate.json"
            baseline = root / "baseline.json"
            output = root / "bundle"
            self._write_json(candidate, self._candidate_record())
            self._write_json(baseline, self._baseline_record())

            bundle = build_review_bundle(
                candidate_record=candidate,
                baseline_record=baseline,
                output_dir=output,
                corpus_path=DEFAULT_CORPUS,
                worksheet_path=DEFAULT_WORKSHEET,
            )
            verified = verify_review_bundle(output)

            self.assertFalse(bundle["comparison"]["ready_for_full_independent_comparison"])
            self.assertFalse(bundle["comparison"]["candidate_covers_frozen_corpus"])
            self.assertFalse(bundle["comparison"]["baseline_covers_frozen_corpus"])
            self.assertIn("model", bundle["arms"][1]["missing_comparability_fields"])
            self.assertIn("model", bundle["comparison"]["missing_identity_fields"])
            self.assertEqual(verified["schema_version"], 1)
            rendered = "\n".join(path.read_text(encoding="utf-8") for path in output.iterdir() if path.is_file())
            for forbidden in (
                "sk-sensitive-terminal-answer",
                "private-host.example",
                "Bearer hidden",
                "SELECT secret",
                "password=do-not-copy",
                "/private/host/path/client.py",
                "do not copy",
            ):
                self.assertNotIn(forbidden, rendered)
            self.assertIn("raw_result_sha256", rendered)
            if os.name == "posix":
                # Windows cannot represent Unix permission bits in st_mode.
                self.assertEqual((output / "review-bundle.json").stat().st_mode & 0o777, 0o600)

    def test_complete_matching_records_are_mechanically_comparable(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            candidate = root / "candidate.json"
            baseline = root / "baseline.json"
            self._write_json(candidate, self._complete_record("native-mcp"))
            self._write_json(baseline, self._complete_record("existing-python-client"))
            bundle = build_review_bundle(
                candidate_record=candidate,
                baseline_record=baseline,
                output_dir=root / "bundle",
                corpus_path=DEFAULT_CORPUS,
                worksheet_path=DEFAULT_WORKSHEET,
            )
            self.assertTrue(bundle["comparison"]["ready_for_full_independent_comparison"])
            self.assertIn("model", bundle["comparison"]["matching_identity_fields"])
            self.assertIn("fixture_profile_sha256:M01", bundle["comparison"]["matching_identity_fields"])
            self.assertTrue(verify_review_bundle(root / "bundle")["comparison"]["ready_for_full_independent_comparison"])

    def test_complete_record_identity_mismatch_is_not_comparable(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            candidate = root / "candidate.json"
            baseline = root / "baseline.json"
            self._write_json(candidate, self._complete_record("native-mcp"))
            self._write_json(baseline, self._complete_record("existing-python-client", model="other-model", fixture_prefix="other"))
            bundle = build_review_bundle(
                candidate_record=candidate,
                baseline_record=baseline,
                output_dir=root / "bundle",
                corpus_path=DEFAULT_CORPUS,
                worksheet_path=DEFAULT_WORKSHEET,
            )
            self.assertFalse(bundle["comparison"]["ready_for_full_independent_comparison"])
            self.assertIn("model", bundle["comparison"]["mismatched_identity_fields"])
            self.assertIn("fixture_profile_sha256:M01", bundle["comparison"]["mismatched_identity_fields"])

    def test_verifier_rejects_forged_comparison_even_with_recomputed_checksums(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            candidate = root / "candidate.json"
            baseline = root / "baseline.json"
            output = root / "bundle"
            self._write_json(candidate, self._complete_record("native-mcp"))
            self._write_json(baseline, self._complete_record("existing-python-client", model="other-model"))
            build_review_bundle(
                candidate_record=candidate,
                baseline_record=baseline,
                output_dir=output,
                corpus_path=DEFAULT_CORPUS,
                worksheet_path=DEFAULT_WORKSHEET,
            )
            bundle_path = output / "review-bundle.json"
            bundle = json.loads(bundle_path.read_text(encoding="utf-8"))
            bundle["comparison"]["ready_for_full_independent_comparison"] = True
            bundle_path.write_text(json.dumps(bundle, sort_keys=True), encoding="utf-8")
            (output / "SHA256SUMS").write_text(
                "".join(
                    f"{hashlib.sha256((output / name).read_bytes()).hexdigest()}  {name}\n"
                    for name in BUNDLE_FILES
                ),
                encoding="utf-8",
            )
            with self.assertRaisesRegex(ReviewBundleError, "does not match recorded evidence"):
                verify_review_bundle(output)

    def test_verifier_rejects_tampered_bundle(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            candidate = root / "candidate.json"
            baseline = root / "baseline.json"
            output = root / "bundle"
            self._write_json(candidate, self._candidate_record())
            self._write_json(baseline, self._baseline_record())
            build_review_bundle(
                candidate_record=candidate,
                baseline_record=baseline,
                output_dir=output,
                corpus_path=DEFAULT_CORPUS,
                worksheet_path=DEFAULT_WORKSHEET,
            )
            (output / "review-bundle.json").write_text("{}", encoding="utf-8")
            with self.assertRaisesRegex(ReviewBundleError, "checksum"):
                verify_review_bundle(output)

    def test_verifier_rejects_unexpected_directory(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            candidate = root / "candidate.json"
            baseline = root / "baseline.json"
            output = root / "bundle"
            self._write_json(candidate, self._candidate_record())
            self._write_json(baseline, self._baseline_record())
            build_review_bundle(
                candidate_record=candidate,
                baseline_record=baseline,
                output_dir=output,
                corpus_path=DEFAULT_CORPUS,
                worksheet_path=DEFAULT_WORKSHEET,
            )
            (output / "unexpected").mkdir()
            with self.assertRaisesRegex(ReviewBundleError, "unexpected directory"):
                verify_review_bundle(output)

    def test_bundle_metadata_and_checksums_are_deterministic(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            candidate = root / "candidate.json"
            baseline = root / "baseline.json"
            self._write_json(candidate, self._candidate_record())
            self._write_json(baseline, self._baseline_record())
            first = root / "first"
            second = root / "second"
            for output in (first, second):
                build_review_bundle(
                    candidate_record=candidate,
                    baseline_record=baseline,
                    output_dir=output,
                    corpus_path=DEFAULT_CORPUS,
                    worksheet_path=DEFAULT_WORKSHEET,
                )
            for name in ("task-corpus.json", "independent-review-worksheet.md", "review-bundle.json", "SHA256SUMS"):
                self.assertEqual((first / name).read_bytes(), (second / name).read_bytes())

    def test_builder_rejects_unknown_task(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            candidate = root / "candidate.json"
            baseline = root / "baseline.json"
            self._write_json(candidate, self._candidate_record())
            invalid_baseline = self._baseline_record()
            invalid_baseline["results"][0]["id"] = "M99"
            self._write_json(baseline, invalid_baseline)
            with self.assertRaisesRegex(ReviewBundleError, "unknown task ID"):
                build_review_bundle(
                    candidate_record=candidate,
                    baseline_record=baseline,
                    output_dir=root / "bundle",
                    corpus_path=DEFAULT_CORPUS,
                    worksheet_path=DEFAULT_WORKSHEET,
                )


if __name__ == "__main__":
    unittest.main()
