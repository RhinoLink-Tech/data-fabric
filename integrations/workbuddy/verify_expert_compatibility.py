#!/usr/bin/env python3
"""Reproduce the published 1.0.9 Expert ZIP offline. No WorkBuddy or gateway calls."""

import argparse
import hashlib
import io
import json
import re
from pathlib import Path
from zipfile import BadZipFile, ZipFile

import build_expert_package as builder


MARKET_SHA256 = "e1a0679c9514cfedf83c6eac8b1e21bfa3ed9c305fdf5908d5ffd117d7dbe7dc"
PLUGIN = ".codebuddy-plugin/plugin.json"
AGENT = "agents/data-fabric-source-analyst.md"
SKILL = "skills/data-fabric-expert/SKILL.md"


def archive_summary(content):
    """Allowlist evidence fields. Never print the manifest or the publisher contact."""
    with ZipFile(io.BytesIO(content)) as archive:
        manifest = json.loads(archive.read(PLUGIN))
        if not re.fullmatch(r"[0-9]+[.][0-9]+[.][0-9]+", manifest["version"]):
            raise ValueError("Expected a numeric Expert version")
        return {
            "sha256": hashlib.sha256(content).hexdigest(),
            "version": manifest["version"],
            "entry_count": len(archive.namelist()),
            "prompt_count": len(manifest["quickPrompts"]),
            "real_view_in_agent": b"permission_view" in archive.read(AGENT),
            "real_view_in_skill": b"permission_view" in archive.read(SKILL),
            "demo_in_agent": b"permission_demo" in archive.read(AGENT),
            "demo_in_skill": b"permission_demo" in archive.read(SKILL),
        }


def compare(reference, legacy=None):
    if hashlib.sha256(reference).hexdigest() != MARKET_SHA256:
        raise ValueError("Expected the original published 1.0.9 archive")
    with ZipFile(io.BytesIO(reference)) as archive:
        manifest = json.loads(archive.read(PLUGIN))
        # Reuse the archive's public author field only in memory, never in argv or logs.
        contact = builder.validate_publisher_email(manifest["author"]["email"])
    files = builder.package_files(builder.ONLINE_CONNECTOR_SOURCE, contact)
    buffer = io.BytesIO()
    builder.write_zip(buffer, files)
    rebuilt = buffer.getvalue()
    result = {
        "scope": "offline_archive_only",
        "market": archive_summary(reference),
        "rebuilt": archive_summary(rebuilt),
        "byte_identical": rebuilt == reference,
    }
    if legacy is not None:
        with ZipFile(io.BytesIO(legacy)) as archive:
            old = json.loads(archive.read(PLUGIN))
        result["legacy"] = archive_summary(legacy)
        result["legacy_changed_fields"] = [
            key for key in ("name", "version", "displayName", "homepage", "quickPrompts",
                            "defaultInitPrompt", "tags", "dependencies")
            if old.get(key) != manifest.get(key)
        ]
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("reference", type=Path, help="Original published Expert 1.0.9 ZIP")
    parser.add_argument("--legacy", type=Path, help="Optional earlier Expert ZIP for comparison")
    args = parser.parse_args()
    try:
        report = compare(args.reference.read_bytes(), args.legacy.read_bytes() if args.legacy else None)
    except (BadZipFile, KeyError, OSError, TypeError, ValueError):
        parser.error("Cannot verify archive. Supply the original published 1.0.9 ZIP and a valid optional legacy ZIP.")
    print(json.dumps(report, indent=2))
    return 0 if report["byte_identical"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
