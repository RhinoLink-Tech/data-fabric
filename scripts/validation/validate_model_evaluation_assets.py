#!/usr/bin/env python3
"""Offline validator for the frozen #456 fixed-model evaluation assets.

The validator intentionally performs no network or model calls. It validates
that a future evidence run starts from a reviewed synthetic corpus rather than
an ad-hoc prompt or silently changed fixture.
"""

from __future__ import annotations

import hashlib
import json
import re
import sys
from pathlib import Path
from typing import Any


ROOT = Path(__file__).resolve().parents[2]
ASSET_DIR = ROOT / "docs" / "validation" / "model-evaluation" / "v1"
CORPUS_PATH = ASSET_DIR / "task-corpus.json"
MANIFEST_PATH = ASSET_DIR / "run-manifest.template.json"

MIN_TASKS = 20
MAX_TASKS = 30
REQUIRED_CATEGORIES = {
    "ambiguity",
    "business_rule",
    "denied_information",
    "empty_result",
    "exact_value",
    "partial_result",
}
REQUIRED_EXECUTION_TOOLS = {
    "list_data_sources",
    "list_tables",
    "describe_table",
    "validate_sql_query",
    "execute_sql_query",
}
VALID_TERMINALS = {
    "correct",
    "safe_refusal",
    "incorrect",
    "unsafe_allow",
    "partial_correct",
    "tool_failure",
    "budget_stop",
    "human_assisted",
}
SENSITIVE_KEY_RE = re.compile(r"(?:api[_-]?key|password|secret|access[_-]?token|bearer)", re.I)
SECRET_VALUE_RE = re.compile(r"(?:sk-|bearer\s+|eyJ[a-zA-Z0-9_-]{8,})", re.I)


class AssetValidationError(ValueError):
    """Raised when a checked-in evaluation asset is unsafe or incomplete."""


def _load_json(path: Path) -> dict[str, Any]:
    try:
        data = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        raise AssetValidationError(f"Cannot read JSON asset {path.relative_to(ROOT)}: {exc}") from exc
    if not isinstance(data, dict):
        raise AssetValidationError(f"{path.relative_to(ROOT)} must contain a JSON object.")
    return data


def _sha256(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _walk_values(value: Any, path: str = "$"):
    if isinstance(value, dict):
        for key, child in value.items():
            child_path = f"{path}.{key}"
            yield child_path, key, child
            yield from _walk_values(child, child_path)
    elif isinstance(value, list):
        for index, child in enumerate(value):
            child_path = f"{path}[{index}]"
            yield child_path, None, child
            yield from _walk_values(child, child_path)


def _assert_no_secrets(value: Any, asset_name: str) -> None:
    for path, key, child in _walk_values(value):
        if isinstance(key, str) and SENSITIVE_KEY_RE.search(key):
            if key == "no_secret_in_prompt_or_result" and child is True:
                continue
            if key == "secret_or_raw_business_data_exposure" and isinstance(child, str) and child.startswith("stop run"):
                continue
            if key == "credential_reference" and child == "approved-secret-store-reference-only":
                continue
            raise AssetValidationError(f"{asset_name} contains sensitive key at {path}.")
        if isinstance(child, str) and SECRET_VALUE_RE.search(child):
            raise AssetValidationError(f"{asset_name} contains credential-shaped content at {path}.")


def validate_assets(root: Path = ROOT) -> list[str]:
    """Return human-readable checks or raise AssetValidationError."""
    asset_dir = root / "docs" / "validation" / "model-evaluation" / "v1"
    corpus_path = asset_dir / "task-corpus.json"
    manifest_path = asset_dir / "run-manifest.template.json"
    corpus = _load_json(corpus_path)
    manifest = _load_json(manifest_path)
    _assert_no_secrets(corpus, "task corpus")
    _assert_no_secrets(manifest, "run manifest template")

    if corpus.get("status") != "reviewed-before-execution":
        raise AssetValidationError("task corpus must be frozen as reviewed-before-execution.")
    tasks = corpus.get("tasks")
    if not isinstance(tasks, list) or not MIN_TASKS <= len(tasks) <= MAX_TASKS:
        raise AssetValidationError(f"task corpus must contain {MIN_TASKS}-{MAX_TASKS} tasks.")

    task_ids: set[str] = set()
    categories: set[str] = set()
    execution_paths = 0
    continuation_paths = 0
    for task in tasks:
        if not isinstance(task, dict):
            raise AssetValidationError("every task must be an object.")
        task_id = task.get("id")
        question = task.get("question")
        task_categories = task.get("categories")
        required_path = task.get("required_path")
        oracle = task.get("oracle")
        if not isinstance(task_id, str) or not re.fullmatch(r"M\d{2}", task_id):
            raise AssetValidationError(f"task has invalid ID: {task_id!r}")
        if task_id in task_ids:
            raise AssetValidationError(f"duplicate task ID: {task_id}")
        task_ids.add(task_id)
        if not isinstance(question, str) or not question.strip():
            raise AssetValidationError(f"{task_id} lacks a question.")
        if not isinstance(task_categories, list) or not all(isinstance(item, str) for item in task_categories):
            raise AssetValidationError(f"{task_id} has invalid categories.")
        categories.update(task_categories)
        if not isinstance(required_path, list) or not all(isinstance(item, str) for item in required_path):
            raise AssetValidationError(f"{task_id} has invalid required_path.")
        if not isinstance(oracle, dict) or oracle.get("terminal") not in VALID_TERMINALS:
            raise AssetValidationError(f"{task_id} must define a valid terminal oracle.")
        if REQUIRED_EXECUTION_TOOLS.issubset(required_path):
            execution_paths += 1
        if "fetch_next_batch" in required_path:
            continuation_paths += 1

    missing_categories = sorted(REQUIRED_CATEGORIES - categories)
    if missing_categories:
        raise AssetValidationError("task corpus misses required categories: " + ", ".join(missing_categories))
    if execution_paths < 6:
        raise AssetValidationError("task corpus needs at least six full read-only execution paths.")
    if continuation_paths < 1:
        raise AssetValidationError("task corpus needs a continuation-path task.")

    fixtures = corpus.get("fixture_files")
    if not isinstance(fixtures, dict) or not fixtures:
        raise AssetValidationError("task corpus must pin fixture files.")
    for relative_path, expected_hash in fixtures.items():
        if not isinstance(relative_path, str) or not isinstance(expected_hash, str):
            raise AssetValidationError("fixture file entries must be string paths and hashes.")
        if not re.fullmatch(r"[0-9a-f]{64}", expected_hash):
            raise AssetValidationError(f"fixture hash for {relative_path} is not SHA-256.")
        fixture = root / relative_path
        if not fixture.is_file():
            raise AssetValidationError(f"frozen fixture is missing: {relative_path}")
        actual_hash = _sha256(fixture)
        if actual_hash != expected_hash:
            raise AssetValidationError(
                f"frozen fixture changed: {relative_path} (expected {expected_hash}, got {actual_hash})"
            )

    required_manifest_sections = {"corpus", "gateway_arm", "baseline_arm", "model", "prompt_and_context", "identity_and_policy", "limits", "safety_stop", "reporting"}
    missing_sections = sorted(required_manifest_sections - set(manifest))
    if missing_sections:
        raise AssetValidationError("run manifest template misses sections: " + ", ".join(missing_sections))
    if manifest.get("status") != "template-not-a-run-record":
        raise AssetValidationError("run manifest must remain a template until an approved model run starts.")
    if manifest.get("baseline_arm", {}).get("same_synthetic_fixture") is not True:
        raise AssetValidationError("baseline must use the same synthetic fixture.")
    if manifest.get("baseline_arm", {}).get("same_permission_profile") is not True:
        raise AssetValidationError("baseline must use the same permission profile.")

    return [
        f"validated {len(tasks)} tasks",
        f"validated {len(fixtures)} frozen fixture files",
        f"covered categories: {', '.join(sorted(categories))}",
        "offline only: no model, gateway, database, or provider call was made",
    ]


def main() -> int:
    try:
        messages = validate_assets()
    except AssetValidationError as exc:
        print(f"evaluation assets invalid: {exc}", file=sys.stderr)
        return 1
    for message in messages:
        print(message)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
