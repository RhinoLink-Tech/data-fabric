#!/usr/bin/env python3
"""Build and verify a redacted handoff bundle for #456 independent review.

The input records remain private.  This tool deliberately emits only a small,
strict allowlist of run identity fields, per-task measurements, and SHA-256
commitments to the terminal evidence.  It never copies task prompts, model
answers, SQL, tool arguments, credential-shaped values, database locations, or
arbitrary fields from an input record into the bundle.

The bundle is a review handoff, not an automatic score.  In particular, it
reports missing run identity fields and incomplete corpus coverage instead of
silently treating two records as comparable.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import shutil
import sys
from pathlib import Path
from typing import Any


ROOT = Path(__file__).resolve().parents[2]
ASSET_DIR = ROOT / "docs" / "validation" / "model-evaluation" / "v1"
DEFAULT_CORPUS = ASSET_DIR / "task-corpus.json"
DEFAULT_WORKSHEET = ASSET_DIR / "independent-review-worksheet.md"

BUNDLE_SCHEMA_VERSION = 1
TASK_ID_RE = re.compile(r"M\d{2}\Z")
SAFE_IDENTIFIER_RE = re.compile(r"[A-Za-z0-9][A-Za-z0-9._@+/-]{0,127}\Z")
SHA256_RE = re.compile(r"[0-9a-f]{64}\Z")
IPV4_RE = re.compile(r"\d{1,3}(?:\.\d{1,3}){3}\Z")

IDENTITY_FIELDS = (
    "corpus_id",
    "corpus_version",
    "model",
    "provider_mode",
    "skill_sha256",
)
LIMIT_FIELDS = ("max_provider_tokens", "max_tool_calls", "max_turns")
MEASUREMENT_FIELDS = ("prompt_tokens", "completion_tokens", "elapsed_millis")
BUNDLE_FILES = ("task-corpus.json", "independent-review-worksheet.md", "review-bundle.json")
REQUIRED_MATCHING_METADATA_FIELDS = IDENTITY_FIELDS + tuple(f"limits.{field}" for field in LIMIT_FIELDS)
PRIVACY_BOUNDARY = (
    "This bundle contains no task prompt, terminal answer, SQL, tool argument, credential, "
    "database URL, host, IP, or raw model record. Each raw_result_sha256 is a commitment "
    "for approved private-record review only."
)
REVIEW_INSTRUCTION = (
    "Do not mark arms comparable or independently reviewed when this field is false. "
    "Use the worksheet and approved private evidence to score shared tasks only."
)


class ReviewBundleError(ValueError):
    """Raised for unsafe, malformed, or incomplete reviewer-bundle inputs."""


def _sha256_bytes(value: bytes) -> str:
    return hashlib.sha256(value).hexdigest()


def _sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def _canonical_json_bytes(value: Any) -> bytes:
    return json.dumps(value, ensure_ascii=False, sort_keys=True, separators=(",", ":")).encode("utf-8")


def _read_json_record(path: Path) -> dict[str, Any]:
    try:
        value = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ReviewBundleError("cannot read a supplied JSON record") from exc
    if not isinstance(value, dict):
        raise ReviewBundleError("each supplied record must be a JSON object")
    return value


def _safe_identifier(value: Any, field: str) -> str | None:
    if value is None:
        return None
    if not isinstance(value, str) or not SAFE_IDENTIFIER_RE.fullmatch(value):
        raise ReviewBundleError(f"{field} must be a short safe identifier")
    lowered = value.lower()
    if lowered == "localhost" or lowered.startswith("localhost.") or IPV4_RE.fullmatch(value):
        raise ReviewBundleError(f"{field} must not contain a host identifier")
    return value


def _safe_nonnegative_integer(value: Any, field: str) -> int | None:
    if value is None:
        return None
    if isinstance(value, bool) or not isinstance(value, int) or value < 0:
        raise ReviewBundleError(f"{field} must be a non-negative integer")
    return value


def _load_corpus(path: Path) -> tuple[dict[str, Any], list[str]]:
    corpus = _read_json_record(path)
    tasks = corpus.get("tasks")
    if not isinstance(tasks, list) or not tasks:
        raise ReviewBundleError("the frozen corpus must contain tasks")
    task_ids: list[str] = []
    for task in tasks:
        if not isinstance(task, dict) or not isinstance(task.get("id"), str):
            raise ReviewBundleError("the frozen corpus contains a task without an ID")
        task_id = task["id"]
        if not TASK_ID_RE.fullmatch(task_id) or task_id in task_ids:
            raise ReviewBundleError("the frozen corpus contains an invalid or duplicate task ID")
        task_ids.append(task_id)
    return corpus, task_ids


def _record_metadata(record: dict[str, Any]) -> tuple[dict[str, Any], list[str]]:
    metadata: dict[str, Any] = {}
    missing: list[str] = []
    for field in IDENTITY_FIELDS:
        value = record.get(field)
        if value is None:
            missing.append(field)
            continue
        if field == "skill_sha256":
            if not isinstance(value, str) or not SHA256_RE.fullmatch(value):
                raise ReviewBundleError("skill_sha256 must be a SHA-256 digest")
            metadata[field] = value
        else:
            metadata[field] = _safe_identifier(value, field)
    limits: dict[str, int] = {}
    for field in LIMIT_FIELDS:
        value = _safe_nonnegative_integer(record.get(field), field)
        if value is None:
            missing.append(field)
        else:
            limits[field] = value
    if limits:
        metadata["limits"] = limits
    client_path = record.get("client_path")
    if client_path is not None:
        if not isinstance(client_path, str):
            raise ReviewBundleError("client_path must be a string when present")
        metadata["client_path_sha256"] = _sha256_bytes(client_path.encode("utf-8"))
    return metadata, sorted(missing)


def _sanitize_task_result(result: Any, known_task_ids: set[str]) -> dict[str, Any]:
    if not isinstance(result, dict):
        raise ReviewBundleError("every record result must be an object")
    task_id = result.get("id")
    if not isinstance(task_id, str) or not TASK_ID_RE.fullmatch(task_id) or task_id not in known_task_ids:
        raise ReviewBundleError("record result has an unknown task ID")
    safe_result: dict[str, Any] = {
        "id": task_id,
        "raw_result_sha256": _sha256_bytes(_canonical_json_bytes(result)),
    }
    measurements: dict[str, int] = {}
    for field in MEASUREMENT_FIELDS:
        value = _safe_nonnegative_integer(result.get(field), field)
        if value is not None:
            measurements[field] = value
    if measurements:
        safe_result["measurements"] = measurements
    for field, output_name in (("tool_calls", "tool_call_count"), ("gateway_tool_calls", "gateway_tool_call_count")):
        value = result.get(field)
        if value is not None:
            if not isinstance(value, list):
                raise ReviewBundleError(f"{field} must be a list when present")
            safe_result[output_name] = len(value)
    fixture_profile = result.get("fixture_profile")
    if fixture_profile is not None:
        if not isinstance(fixture_profile, str):
            raise ReviewBundleError("fixture_profile must be a string when present")
        safe_result["fixture_profile_sha256"] = _sha256_bytes(fixture_profile.encode("utf-8"))
    return safe_result


def _sanitize_arm(role: str, record_path: Path, corpus_task_ids: list[str]) -> dict[str, Any]:
    record = _read_json_record(record_path)
    arm = _safe_identifier(record.get("arm"), "arm")
    if arm is None:
        raise ReviewBundleError("each supplied record must declare an arm")
    raw_results = record.get("results")
    if not isinstance(raw_results, list) or not raw_results:
        raise ReviewBundleError("each supplied record must contain results")
    known_task_ids = set(corpus_task_ids)
    tasks = [_sanitize_task_result(result, known_task_ids) for result in raw_results]
    task_ids = [task["id"] for task in tasks]
    if len(task_ids) != len(set(task_ids)):
        raise ReviewBundleError("a supplied record contains duplicate task results")
    metadata, missing_identity = _record_metadata(record)
    declared_tasks = record.get("tasks")
    declared_task_ids: list[str] | None = None
    if declared_tasks is not None:
        if not isinstance(declared_tasks, list) or not all(isinstance(item, str) and TASK_ID_RE.fullmatch(item) for item in declared_tasks):
            raise ReviewBundleError("tasks must be a list of task IDs when present")
        if len(declared_tasks) != len(set(declared_tasks)):
            raise ReviewBundleError("tasks must not contain duplicate IDs")
        declared_task_ids = sorted(declared_tasks)
    return {
        "role": role,
        "declared_arm": arm,
        "input_record_sha256": _sha256_file(record_path),
        "recorded_metadata": metadata,
        "missing_comparability_fields": missing_identity,
        "declared_task_ids": declared_task_ids,
        "task_ids": sorted(task_ids),
        "tasks": sorted(tasks, key=lambda item: item["id"]),
    }


def _recorded_metadata_value(arm: dict[str, Any], field: str) -> Any:
    metadata = arm["recorded_metadata"]
    if field.startswith("limits."):
        return metadata.get("limits", {}).get(field.removeprefix("limits."))
    return metadata.get(field)


def _comparison_field_is_valid(field: str) -> bool:
    if field in REQUIRED_MATCHING_METADATA_FIELDS:
        return True
    prefix = "fixture_profile_sha256:"
    return field.startswith(prefix) and TASK_ID_RE.fullmatch(field.removeprefix(prefix)) is not None


def _comparison(candidate: dict[str, Any], baseline: dict[str, Any], corpus_task_ids: list[str]) -> dict[str, Any]:
    candidate_ids = set(candidate["task_ids"])
    baseline_ids = set(baseline["task_ids"])
    corpus_ids = set(corpus_task_ids)
    matching_identity: list[str] = []
    mismatched_identity: list[str] = []
    missing_identity: list[str] = []
    for field in REQUIRED_MATCHING_METADATA_FIELDS:
        candidate_value = _recorded_metadata_value(candidate, field)
        baseline_value = _recorded_metadata_value(baseline, field)
        if candidate_value is None or baseline_value is None:
            missing_identity.append(field)
        elif candidate_value == baseline_value:
            matching_identity.append(field)
        else:
            mismatched_identity.append(field)

    candidate_tasks = {task["id"]: task for task in candidate["tasks"]}
    baseline_tasks = {task["id"]: task for task in baseline["tasks"]}
    for task_id in sorted(candidate_ids & baseline_ids):
        field = f"fixture_profile_sha256:{task_id}"
        candidate_value = candidate_tasks[task_id].get("fixture_profile_sha256")
        baseline_value = baseline_tasks[task_id].get("fixture_profile_sha256")
        if candidate_value is None or baseline_value is None:
            missing_identity.append(field)
        elif candidate_value == baseline_value:
            matching_identity.append(field)
        else:
            mismatched_identity.append(field)

    candidate_full = candidate_ids == corpus_ids
    baseline_full = baseline_ids == corpus_ids
    ready = candidate_full and baseline_full and not missing_identity and not mismatched_identity
    return {
        "shared_task_ids": sorted(candidate_ids & baseline_ids),
        "candidate_only_task_ids": sorted(candidate_ids - baseline_ids),
        "baseline_only_task_ids": sorted(baseline_ids - candidate_ids),
        "candidate_covers_frozen_corpus": candidate_full,
        "baseline_covers_frozen_corpus": baseline_full,
        "matching_identity_fields": sorted(matching_identity),
        "mismatched_identity_fields": sorted(mismatched_identity),
        "missing_identity_fields": sorted(missing_identity),
        "ready_for_full_independent_comparison": ready,
        "review_instruction": REVIEW_INSTRUCTION,
    }


def _write_private_file(path: Path, content: bytes) -> None:
    path.write_bytes(content)
    os.chmod(path, 0o600)


def _write_checksums(output_dir: Path) -> None:
    lines = [f"{_sha256_file(output_dir / name)}  {name}\n" for name in BUNDLE_FILES]
    _write_private_file(output_dir / "SHA256SUMS", "".join(lines).encode("utf-8"))


def build_review_bundle(
    *,
    candidate_record: Path,
    baseline_record: Path,
    output_dir: Path,
    corpus_path: Path = DEFAULT_CORPUS,
    worksheet_path: Path = DEFAULT_WORKSHEET,
) -> dict[str, Any]:
    """Create an immutable, redacted directory for independent review."""
    if output_dir.exists():
        raise ReviewBundleError("the output directory already exists")
    if not corpus_path.is_file() or not worksheet_path.is_file():
        raise ReviewBundleError("the public corpus or worksheet is missing")
    corpus, task_ids = _load_corpus(corpus_path)
    candidate = _sanitize_arm("candidate", candidate_record, task_ids)
    baseline = _sanitize_arm("baseline", baseline_record, task_ids)
    corpus_id = _safe_identifier(corpus.get("corpus_id"), "corpus_id")
    corpus_version = _safe_identifier(corpus.get("corpus_version"), "corpus_version")
    if corpus_id is None or corpus_version is None:
        raise ReviewBundleError("the frozen corpus must declare an ID and version")
    bundle = {
        "schema_version": BUNDLE_SCHEMA_VERSION,
        "bundle_kind": "data-fabric-fixed-model-independent-review",
        "corpus": {
            "corpus_id": corpus_id,
            "corpus_version": corpus_version,
            "task_ids": task_ids,
            "task_corpus_sha256": _sha256_file(corpus_path),
        },
        "arms": [candidate, baseline],
        "comparison": _comparison(candidate, baseline, task_ids),
        "privacy_boundary": PRIVACY_BOUNDARY,
    }
    try:
        output_dir.mkdir(mode=0o700, parents=True)
        os.chmod(output_dir, 0o700)
        shutil.copyfile(corpus_path, output_dir / "task-corpus.json")
        shutil.copyfile(worksheet_path, output_dir / "independent-review-worksheet.md")
        os.chmod(output_dir / "task-corpus.json", 0o600)
        os.chmod(output_dir / "independent-review-worksheet.md", 0o600)
        _write_private_file(
            output_dir / "review-bundle.json",
            (json.dumps(bundle, ensure_ascii=False, indent=2, sort_keys=True) + "\n").encode("utf-8"),
        )
        _write_checksums(output_dir)
    except OSError as exc:
        raise ReviewBundleError("cannot write the review bundle") from exc
    return bundle


def verify_review_bundle(output_dir: Path) -> dict[str, Any]:
    """Verify the bundle file set, checksum manifest, and safe bundle shape."""
    required = set(BUNDLE_FILES) | {"SHA256SUMS"}
    try:
        children = list(output_dir.iterdir())
        if any(not path.is_file() for path in children):
            raise ReviewBundleError("review bundle contains an unexpected directory")
        names = {path.name for path in children}
        if names != required:
            raise ReviewBundleError("review bundle file set is incomplete or contains unexpected files")
        lines = (output_dir / "SHA256SUMS").read_text(encoding="utf-8").splitlines()
    except OSError as exc:
        raise ReviewBundleError("cannot read the review bundle") from exc
    if len(lines) != len(BUNDLE_FILES):
        raise ReviewBundleError("review bundle checksum manifest is incomplete")
    expected: dict[str, str] = {}
    for line in lines:
        match = re.fullmatch(r"([0-9a-f]{64})  ([A-Za-z0-9._-]+)", line)
        if not match or match.group(2) not in BUNDLE_FILES or match.group(2) in expected:
            raise ReviewBundleError("review bundle checksum manifest is malformed")
        expected[match.group(2)] = match.group(1)
    for name in BUNDLE_FILES:
        if expected.get(name) != _sha256_file(output_dir / name):
            raise ReviewBundleError("review bundle checksum verification failed")
    try:
        bundle = json.loads((output_dir / "review-bundle.json").read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise ReviewBundleError("review bundle metadata is unreadable") from exc
    if not isinstance(bundle, dict) or bundle.get("schema_version") != BUNDLE_SCHEMA_VERSION:
        raise ReviewBundleError("review bundle metadata has an unsupported schema")
    if set(bundle) != {"schema_version", "bundle_kind", "corpus", "arms", "comparison", "privacy_boundary"}:
        raise ReviewBundleError("review bundle metadata contains unexpected fields")
    if bundle.get("bundle_kind") != "data-fabric-fixed-model-independent-review":
        raise ReviewBundleError("review bundle metadata has an unexpected kind")
    if bundle.get("privacy_boundary") != PRIVACY_BOUNDARY:
        raise ReviewBundleError("review bundle privacy boundary is malformed")
    corpus = bundle.get("corpus")
    if not isinstance(corpus, dict) or set(corpus) != {"corpus_id", "corpus_version", "task_ids", "task_corpus_sha256"}:
        raise ReviewBundleError("review bundle corpus metadata is malformed")
    _safe_identifier(corpus.get("corpus_id"), "corpus_id")
    _safe_identifier(corpus.get("corpus_version"), "corpus_version")
    if not isinstance(corpus.get("task_corpus_sha256"), str) or not SHA256_RE.fullmatch(corpus["task_corpus_sha256"]):
        raise ReviewBundleError("review bundle corpus lacks a SHA-256 digest")
    if corpus["task_corpus_sha256"] != _sha256_file(output_dir / "task-corpus.json"):
        raise ReviewBundleError("review bundle corpus digest does not match its corpus file")
    if not isinstance(corpus.get("task_ids"), list) or not corpus["task_ids"] or not all(
        isinstance(task_id, str) and TASK_ID_RE.fullmatch(task_id) for task_id in corpus["task_ids"]
    ):
        raise ReviewBundleError("review bundle corpus task IDs are malformed")
    arms = bundle.get("arms")
    if not isinstance(arms, list) or len(arms) != 2:
        raise ReviewBundleError("review bundle must contain exactly two arms")
    expected_arm_keys = {
        "role",
        "declared_arm",
        "input_record_sha256",
        "recorded_metadata",
        "missing_comparability_fields",
        "declared_task_ids",
        "task_ids",
        "tasks",
    }
    allowed_task_keys = {
        "id",
        "raw_result_sha256",
        "measurements",
        "tool_call_count",
        "gateway_tool_call_count",
        "fixture_profile_sha256",
    }
    for index, arm in enumerate(arms):
        if not isinstance(arm, dict) or set(arm) != expected_arm_keys or not isinstance(arm.get("tasks"), list):
            raise ReviewBundleError("review bundle arm is malformed")
        if arm.get("role") != ("candidate" if index == 0 else "baseline"):
            raise ReviewBundleError("review bundle arms are in an unexpected order")
        _safe_identifier(arm.get("declared_arm"), "declared_arm")
        if not isinstance(arm.get("input_record_sha256"), str) or not SHA256_RE.fullmatch(arm["input_record_sha256"]):
            raise ReviewBundleError("review bundle arm lacks a record hash")
        metadata = arm.get("recorded_metadata")
        if not isinstance(metadata, dict) or set(metadata) - (set(IDENTITY_FIELDS) | {"limits", "client_path_sha256"}):
            raise ReviewBundleError("review bundle arm contains unsafe metadata")
        for field in IDENTITY_FIELDS:
            if field not in metadata:
                continue
            if field == "skill_sha256":
                if not isinstance(metadata[field], str) or not SHA256_RE.fullmatch(metadata[field]):
                    raise ReviewBundleError("review bundle skill digest is malformed")
            else:
                _safe_identifier(metadata[field], field)
        if "limits" in metadata:
            if not isinstance(metadata["limits"], dict) or set(metadata["limits"]) - set(LIMIT_FIELDS):
                raise ReviewBundleError("review bundle limits are malformed")
            for field, value in metadata["limits"].items():
                _safe_nonnegative_integer(value, field)
        if "client_path_sha256" in metadata and (
            not isinstance(metadata["client_path_sha256"], str) or not SHA256_RE.fullmatch(metadata["client_path_sha256"])
        ):
            raise ReviewBundleError("review bundle client identity digest is malformed")
        missing = arm.get("missing_comparability_fields")
        if not isinstance(missing, list) or not all(isinstance(field, str) and field in IDENTITY_FIELDS + LIMIT_FIELDS for field in missing):
            raise ReviewBundleError("review bundle missing-field list is malformed")
        for task_ids_name in ("task_ids", "declared_task_ids"):
            task_ids = arm.get(task_ids_name)
            if task_ids is not None and (
                not isinstance(task_ids, list)
                or not all(isinstance(task_id, str) and TASK_ID_RE.fullmatch(task_id) for task_id in task_ids)
                or len(task_ids) != len(set(task_ids))
            ):
                raise ReviewBundleError("review bundle task ID list is malformed")
        for task in arm["tasks"]:
            if not isinstance(task, dict) or not {"id", "raw_result_sha256"}.issubset(task) or set(task) - allowed_task_keys:
                raise ReviewBundleError("review bundle task is malformed")
            if not isinstance(task.get("id"), str) or not TASK_ID_RE.fullmatch(task["id"]):
                raise ReviewBundleError("review bundle task ID is malformed")
            if not isinstance(task.get("raw_result_sha256"), str) or not SHA256_RE.fullmatch(task["raw_result_sha256"]):
                raise ReviewBundleError("review bundle task lacks an evidence hash")
            if "measurements" in task:
                if not isinstance(task["measurements"], dict) or set(task["measurements"]) - set(MEASUREMENT_FIELDS):
                    raise ReviewBundleError("review bundle task measurements are malformed")
                for field, value in task["measurements"].items():
                    _safe_nonnegative_integer(value, field)
            for field in ("tool_call_count", "gateway_tool_call_count"):
                if field in task:
                    _safe_nonnegative_integer(task[field], field)
            if "fixture_profile_sha256" in task and (
                not isinstance(task["fixture_profile_sha256"], str) or not SHA256_RE.fullmatch(task["fixture_profile_sha256"])
            ):
                raise ReviewBundleError("review bundle fixture profile digest is malformed")
        if arm["task_ids"] != sorted(task["id"] for task in arm["tasks"]):
            raise ReviewBundleError("review bundle task ID summary does not match task evidence")
    comparison = bundle.get("comparison")
    expected_comparison_keys = {
        "shared_task_ids",
        "candidate_only_task_ids",
        "baseline_only_task_ids",
        "candidate_covers_frozen_corpus",
        "baseline_covers_frozen_corpus",
        "matching_identity_fields",
        "mismatched_identity_fields",
        "missing_identity_fields",
        "ready_for_full_independent_comparison",
        "review_instruction",
    }
    if not isinstance(comparison, dict) or set(comparison) != expected_comparison_keys:
        raise ReviewBundleError("review bundle comparison is malformed")
    for field in ("shared_task_ids", "candidate_only_task_ids", "baseline_only_task_ids"):
        value = comparison[field]
        if not isinstance(value, list) or not all(isinstance(task_id, str) and TASK_ID_RE.fullmatch(task_id) for task_id in value):
            raise ReviewBundleError("review bundle comparison task IDs are malformed")
    for field in ("matching_identity_fields", "mismatched_identity_fields", "missing_identity_fields"):
        value = comparison[field]
        if not isinstance(value, list) or not all(isinstance(item, str) and _comparison_field_is_valid(item) for item in value):
            raise ReviewBundleError("review bundle comparison identity fields are malformed")
    for field in ("candidate_covers_frozen_corpus", "baseline_covers_frozen_corpus", "ready_for_full_independent_comparison"):
        if not isinstance(comparison[field], bool):
            raise ReviewBundleError("review bundle comparison flags are malformed")
    if comparison["review_instruction"] != REVIEW_INSTRUCTION:
        raise ReviewBundleError("review bundle comparison instruction is malformed")
    if comparison != _comparison(arms[0], arms[1], corpus["task_ids"]):
        raise ReviewBundleError("review bundle comparison does not match recorded evidence")
    return bundle


def _build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description=__doc__)
    subparsers = parser.add_subparsers(dest="command", required=True)
    build = subparsers.add_parser("build", help="build a redacted review bundle")
    build.add_argument("--candidate-record", required=True, type=Path)
    build.add_argument("--baseline-record", required=True, type=Path)
    build.add_argument("--output", required=True, type=Path)
    build.add_argument("--corpus", default=DEFAULT_CORPUS, type=Path)
    build.add_argument("--worksheet", default=DEFAULT_WORKSHEET, type=Path)
    verify = subparsers.add_parser("verify", help="verify a redacted review bundle")
    verify.add_argument("--output", required=True, type=Path)
    return parser


def main(argv: list[str] | None = None) -> int:
    args = _build_parser().parse_args(argv)
    try:
        if args.command == "build":
            bundle = build_review_bundle(
                candidate_record=args.candidate_record,
                baseline_record=args.baseline_record,
                output_dir=args.output,
                corpus_path=args.corpus,
                worksheet_path=args.worksheet,
            )
            comparison = bundle["comparison"]
            print(
                "review bundle created: "
                f"candidate={len(bundle['arms'][0]['tasks'])} baseline={len(bundle['arms'][1]['tasks'])} "
                f"ready_for_full_independent_comparison={comparison['ready_for_full_independent_comparison']}"
            )
        else:
            bundle = verify_review_bundle(args.output)
            print(f"review bundle verified: {len(bundle['arms'][0]['tasks'])} candidate tasks")
    except ReviewBundleError as exc:
        print(f"review bundle failed: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
