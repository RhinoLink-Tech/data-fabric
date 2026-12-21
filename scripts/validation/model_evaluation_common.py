#!/usr/bin/env python3
"""Shared contract primitives for the frozen #456 model-evaluation assets.

Both the offline asset validator (validate_model_evaluation_assets.py) and the
redacted reviewer-bundle builder (build_model_evaluation_review_bundle.py)
re-check the same frozen corpus and SHA-256 commitments.  Keeping those
primitives in one module prevents the two tools from drifting apart (for
example, accepting a different task-ID shape or digest format) and gives every
failure the same meaning as far as the shared contract is concerned.
"""

from __future__ import annotations

import hashlib
import json
import re
from pathlib import Path
from typing import Any


ROOT = Path(__file__).resolve().parents[2]

# Task entries are the only identifier pinned by shape: M01..M30.
TASK_ID_RE = re.compile(r"M\d{2}\Z")
# Every fixture and evidence commitment is a SHA-256 digest.
SHA256_RE = re.compile(r"[0-9a-f]{64}\Z")


def sha256_file(path: Path) -> str:
    """Return the hex SHA-256 of *path*, streamed in 1 MiB chunks."""
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for chunk in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def read_json_object(
    path: Path,
    *,
    error: type[ValueError],
    read_failed: str,
    not_object: str,
) -> dict[str, Any]:
    """Load *path* as a JSON object, raising *error* with a caller-built message.

    Every JSON asset in this directory is UTF-8 encoded and must decode to an
    object.  Each call site passes its own exception type so the two tools keep
    their distinctive public errors (AssetValidationError vs ReviewBundleError).
    """
    try:
        value = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise error(f"{read_failed}: {exc}") from exc
    if not isinstance(value, dict):
        raise error(not_object)
    return value