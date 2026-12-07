#!/usr/bin/env python3
"""Generate an offline inventory of tracked container image references.

The inventory intentionally reads only files in a checked-out source tree.  It
does not contact a registry, inspect a local Docker daemon, pull an image, or
make a licensing conclusion.  That makes it suitable for producing the input
record required by the container-provenance gate before a release or incident
response.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from collections import Counter
from dataclasses import asdict, dataclass
from pathlib import Path
from typing import Iterable


ROOT = Path(__file__).resolve().parents[2]

FROM_RE = re.compile(
    r"^\s*FROM\s+(?:(?:--[^\s]+)\s+)*(?P<reference>[^\s]+)", re.IGNORECASE
)
YAML_IMAGE_RE = re.compile(r"^\s*image\s*:\s*(?P<reference>[^#\r\n]+?)(?:\s+#.*)?\s*$")
DIGEST_RE = re.compile(r"@sha256:[0-9a-fA-F]{64}$")


@dataclass(frozen=True)
class ImageReference:
    """One literal or templated image reference in tracked configuration."""

    path: str
    line: int
    surface: str
    reference: str
    registry: str | None
    registry_resolution: str
    digest_pinned: bool


def _normalise_reference(value: str) -> str:
    value = value.strip()
    if len(value) >= 2 and value[0] == value[-1] and value[0] in {"'", '"'}:
        value = value[1:-1].strip()
    return value


def _registry_details(reference: str) -> tuple[str | None, str]:
    """Return a registry host and whether Docker resolves it implicitly.

    OCI image references without a host component conventionally resolve via
    Docker Hub.  A template is deliberately left unresolved because its value
    belongs to the operator or workflow at render time.
    """

    if "${" in reference or "$" in reference:
        return None, "templated-at-render-time"

    components = reference.split("/")
    # A colon in a single-component reference is an image tag (for example,
    # ``postgres:17``), not a registry port.  Docker considers a registry host
    # only when that component is followed by an image path.
    if len(components) == 1:
        return "docker.io", "implicit-default-registry"
    first_component = components[0]
    if "." in first_component or ":" in first_component or first_component == "localhost":
        return first_component, "explicit-registry"
    return "docker.io", "implicit-default-registry"


def _record(path: Path, root: Path, line: int, surface: str, reference: str) -> ImageReference:
    reference = _normalise_reference(reference)
    registry, resolution = _registry_details(reference)
    return ImageReference(
        path=path.relative_to(root).as_posix(),
        line=line,
        surface=surface,
        reference=reference,
        registry=registry,
        registry_resolution=resolution,
        digest_pinned=bool(DIGEST_RE.search(reference)),
    )


def _scan_dockerfile(path: Path, root: Path) -> Iterable[ImageReference]:
    for line_number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), start=1):
        match = FROM_RE.match(line)
        if match:
            yield _record(path, root, line_number, "build-base", match.group("reference"))


def _scan_yaml(path: Path, root: Path, surface: str) -> Iterable[ImageReference]:
    for line_number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), start=1):
        match = YAML_IMAGE_RE.match(line)
        if match:
            yield _record(path, root, line_number, surface, match.group("reference"))


def _files_to_scan(root: Path) -> Iterable[tuple[Path, str]]:
    for path in sorted(root.glob("Dockerfile*")):
        if path.is_file():
            yield path, "build-base"

    deploy_root = root / "deploy"
    if deploy_root.is_dir():
        for pattern in ("*.yml", "*.yaml"):
            for path in sorted(deploy_root.rglob(pattern)):
                if path.is_file():
                    yield path, "deployment"

    workflow_root = root / ".github" / "workflows"
    if workflow_root.is_dir():
        for pattern in ("*.yml", "*.yaml"):
            for path in sorted(workflow_root.glob(pattern)):
                if path.is_file():
                    yield path, "ci"


def collect_image_references(root: Path = ROOT) -> list[ImageReference]:
    """Collect the supported tracked Dockerfile, Compose, and workflow forms."""

    root = root.resolve()
    records: list[ImageReference] = []
    for path, surface in _files_to_scan(root):
        if surface == "build-base":
            records.extend(_scan_dockerfile(path, root))
        else:
            records.extend(_scan_yaml(path, root, surface))
    return sorted(records, key=lambda item: (item.path, item.line, item.reference, item.surface))


def build_inventory(root: Path = ROOT, source_revision: str = "unknown") -> dict[str, object]:
    """Return a deterministic, serializable image-reference inventory."""

    records = collect_image_references(root)
    by_surface = Counter(record.surface for record in records)
    by_resolution = Counter(record.registry_resolution for record in records)
    return {
        "format_version": 1,
        "source_revision": source_revision,
        "collection_boundary": "offline tracked Dockerfile, deploy Compose/YAML, and GitHub workflow image fields",
        "network_access": False,
        "summary": {
            "total_references": len(records),
            "by_surface": dict(sorted(by_surface.items())),
            "by_registry_resolution": dict(sorted(by_resolution.items())),
            "implicit_docker_hub_references": sum(
                record.registry_resolution == "implicit-default-registry" for record in records
            ),
            "digest_pinned_references": sum(record.digest_pinned for record in records),
        },
        "references": [asdict(record) for record in records],
    }


def render_markdown(inventory: dict[str, object]) -> str:
    """Render a reviewer-friendly view without changing the source inventory."""

    def cell(value: object) -> str:
        return str(value).replace("|", "\\|")

    lines = [
        "# Container image reference inventory",
        "",
        f"- Source revision: `{inventory['source_revision']}`",
        "- Collection: offline tracked configuration only; this is not a registry, license, or legal finding.",
        "",
        "| Surface | Location | Reference | Registry resolution | Digest pinned |",
        "| --- | --- | --- | --- | --- |",
    ]
    for record in inventory["references"]:  # type: ignore[index]
        location = f"{record['path']}:{record['line']}"
        registry = record["registry"] or "unresolved template"
        resolution = f"{registry} ({record['registry_resolution']})"
        lines.append(
            "| "
            + " | ".join(
                (
                    cell(record["surface"]),
                    cell(location),
                    cell(record["reference"]),
                    cell(resolution),
                    "yes" if record["digest_pinned"] else "no",
                )
            )
            + " |"
        )
    return "\n".join(lines) + "\n"


def parse_args(argv: list[str]) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--source-revision",
        default="unknown",
        help="Exact source SHA or reviewed revision represented by this checkout.",
    )
    parser.add_argument("--format", choices=("json", "markdown"), default="json")
    parser.add_argument("--output", type=Path, help="Write the report to this path instead of stdout.")
    return parser.parse_args(argv)


def main(argv: list[str] | None = None) -> int:
    args = parse_args(sys.argv[1:] if argv is None else argv)
    inventory = build_inventory(ROOT, args.source_revision)
    if args.format == "json":
        output = json.dumps(inventory, indent=2, sort_keys=True) + "\n"
    else:
        output = render_markdown(inventory)
    if args.output:
        args.output.parent.mkdir(parents=True, exist_ok=True)
        args.output.write_text(output, encoding="utf-8")
    else:
        print(output, end="")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
