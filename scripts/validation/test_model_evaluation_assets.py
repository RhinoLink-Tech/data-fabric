import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))

from validate_model_evaluation_assets import AssetValidationError, ROOT, validate_assets


class ModelEvaluationAssetsTests(unittest.TestCase):
    def test_checked_in_assets_validate_offline(self):
        messages = validate_assets()
        self.assertIn("validated 24 tasks", messages)
        self.assertIn("offline only: no model, gateway, database, or provider call was made", messages)

    def test_changed_fixture_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            corpus_dir = root / "docs" / "validation" / "model-evaluation" / "v1"
            corpus_dir.mkdir(parents=True)
            corpus = json.loads((ROOT / "docs" / "validation" / "model-evaluation" / "v1" / "task-corpus.json").read_text(encoding="utf-8"))
            manifest = json.loads((ROOT / "docs" / "validation" / "model-evaluation" / "v1" / "run-manifest.template.json").read_text())
            fixture_path = root / "deploy" / "mcp" / "sample-source-init.sql"
            fixture_path.parent.mkdir(parents=True)
            fixture_path.write_text("changed fixture", encoding="utf-8")
            corpus["fixture_files"] = {"deploy/mcp/sample-source-init.sql": corpus["fixture_files"]["deploy/mcp/sample-source-init.sql"]}
            (corpus_dir / "task-corpus.json").write_text(json.dumps(corpus), encoding="utf-8")
            (corpus_dir / "run-manifest.template.json").write_text(json.dumps(manifest), encoding="utf-8")
            with self.assertRaisesRegex(AssetValidationError, "frozen fixture changed"):
                validate_assets(root)

    def test_credential_shaped_template_value_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            target = root / "docs" / "validation" / "model-evaluation" / "v1"
            target.mkdir(parents=True)
            for source in ("task-corpus.json", "run-manifest.template.json"):
                (target / source).write_text((ROOT / "docs" / "validation" / "model-evaluation" / "v1" / source).read_text(encoding="utf-8"), encoding="utf-8")
            corpus = json.loads((target / "task-corpus.json").read_text())
            corpus["fixture_files"] = {}
            corpus["fixture_files"] = {"docs/validation/model-evaluation/v1/task-corpus.json": "0" * 64}
            (target / "task-corpus.json").write_text(json.dumps(corpus), encoding="utf-8")
            manifest = json.loads((target / "run-manifest.template.json").read_text())
            manifest["model"]["provider"] = "sk-test-value"
            (target / "run-manifest.template.json").write_text(json.dumps(manifest), encoding="utf-8")
            with self.assertRaisesRegex(AssetValidationError, "credential-shaped"):
                validate_assets(root)


if __name__ == "__main__":
    unittest.main()
