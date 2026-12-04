#!/usr/bin/env python3
"""Build WorkBuddy submission archives from the maintained Data Fabric skill."""
import argparse
import json
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo

ROOT = Path(__file__).resolve().parents[2]
HERE = Path(__file__).resolve().parent
SKILL = ROOT / "skills" / "data-fabric-query"
MARKET_METADATA = HERE / "skill-marketplace-metadata.json"


def marketplace_fields():
    metadata = json.loads(MARKET_METADATA.read_text(encoding="utf-8"))
    required = (
        "display_name", "display_name_en", "description_zh", "description_en",
        "examples_zh", "examples_en", "version", "author",
    )
    missing = [key for key in required if not metadata.get(key)]
    if missing:
        raise ValueError("Missing marketplace metadata: " + ", ".join(missing))
    if len(metadata["display_name_en"]) > 60:
        raise ValueError("WorkBuddy English display name must be at most 60 characters")
    if not all(isinstance(metadata[key], list) and metadata[key] for key in ("examples_zh", "examples_en")):
        raise ValueError("Marketplace examples must be non-empty lists")

    lines = []
    for key in ("display_name", "display_name_en", "description_zh", "description_en"):
        lines.append(f"{key}: {json.dumps(metadata[key], ensure_ascii=False)}")
    for key in ("examples_zh", "examples_en"):
        lines.append(f"{key}:")
        lines.extend(f"  - {json.dumps(example, ensure_ascii=False)}" for example in metadata[key])
    for key in ("version", "author"):
        lines.append(f"{key}: {json.dumps(metadata[key], ensure_ascii=False)}")
    return "\n".join(lines) + "\n"


def skill_files(url_mode="host", skill_name="data-fabric-access"):
    files = {}
    for path in sorted(SKILL.rglob("*")):
        if path.is_file():
            rel = path.relative_to(SKILL).as_posix()
            content = path.read_bytes()
            if rel == "references/workbuddy-setup-zh.md" and url_mode == "base-url":
                text = content.decode("utf-8")
                text = text.replace("自部署连接表单填写服务域名、端口和 /mcp 路径（不要填写 https:// 前缀）", "自部署连接表单填写完整 HTTPS 服务根地址（含端口，不含 /mcp 和末尾斜杠），例如 https://data-fabric.example.com")
                content = text.encode("utf-8")
            if rel == "SKILL.md":
                text = content.decode("utf-8")
                if not text.startswith("---\n") or "\n---\n" not in text[4:]:
                    raise ValueError("Expected skill YAML frontmatter")
                front, body = text[4:].split("\n---\n", 1)
                if "name: data-fabric-query" not in front:
                    raise ValueError("Expected canonical Skill name")
                front = front.replace("name: data-fabric-query", f"name: {skill_name}", 1)
                content = ("---\n" + front + "\n" + marketplace_fields() + "---\n" + body).encode("utf-8")
            files[rel] = content
    if "SKILL.md" not in files:
        raise ValueError("Missing SKILL.md")
    return files


def write_zip(path, files):
    with ZipFile(path, "w", ZIP_DEFLATED) as archive:
        for name, content in sorted(files.items()):
            entry = ZipInfo(name, (1980, 1, 1, 0, 0, 0))
            entry.compress_type = ZIP_DEFLATED
            entry.create_system = 3  # same host-OS marker whichever OS builds the archive
            entry.external_attr = 0o100644 << 16
            archive.writestr(entry, content)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="Output directory for the two ZIP files")
    parser.add_argument("--connector-source", choices=("data-fabric-selfhost", "data-fabric", "data-fabric-access"), default="data-fabric-selfhost", help="Connector source ID; must be available in the target WorkBuddy account")
    parser.add_argument("--url-mode", choices=("host", "base-url"), default="host", help="host preserves the previously accepted HTTPS-prefixed template; base-url is an unverified platform candidate")
    args = parser.parse_args()
    output = args.output
    output.mkdir(parents=True, exist_ok=True)
    connector_skill = skill_files(args.url_mode, "data-fabric-access")
    # The public standalone listing was originally created with this immutable
    # WorkBuddy asset name. Keep it stable for marketplace updates; the connector's
    # embedded Skill remains independently named data-fabric-access.
    standalone_skill = skill_files(args.url_mode, "data-fabric-connections")
    connector = {name: (HERE / name).read_bytes() for name in
                 ("connector-meta.json", "mcp.json", "token-schema.json")}
    if args.connector_source != "data-fabric-selfhost":
        meta = json.loads(connector["connector-meta.json"])
        config = json.loads(connector["mcp.json"])
        meta["source"] = args.connector_source
        config["mcpServers"][args.connector_source] = config["mcpServers"].pop("data-fabric-selfhost")
        connector["connector-meta.json"] = json.dumps(meta, ensure_ascii=False, indent=2).encode("utf-8")
        connector["mcp.json"] = json.dumps(config, ensure_ascii=False, indent=2).encode("utf-8")
    if args.url_mode == "base-url":
        config = json.loads(connector["mcp.json"])
        server = config["mcpServers"][args.connector_source]
        server["url"] = "${DATA_FABRIC_BASE_URL}/mcp"
        form = json.loads(connector["token-schema.json"])
        field = next(f for f in form["fields"] if f["key"] == "DATA_FABRIC_MCP_ENDPOINT")
        field.update({"key": "DATA_FABRIC_BASE_URL", "label": "HTTPS 服务根地址", "label_en": "HTTPS service base URL", "placeholder": "https://data-fabric.example.com", "description": "粘贴完整 HTTPS 服务根地址，可包含端口；不要包含 /mcp 或末尾斜杠。客户端需要能访问服务并信任证书。", "description_en": "Enter the full HTTPS service base URL with optional port, without /mcp or a trailing slash. The client must reach and trust the service."})
        connector["mcp.json"] = json.dumps(config, ensure_ascii=False, indent=2).encode("utf-8")
        connector["token-schema.json"] = json.dumps(form, ensure_ascii=False, indent=2).encode("utf-8")
    icon = (ROOT / "assets" / "data-fabric-icon.png").read_bytes()
    connector["icon.png"] = icon
    connector.update({"skills/data-fabric-access/" + name: value for name, value in connector_skill.items()})
    write_zip(output / "data-fabric-workbuddy-connector.zip", connector)
    # WorkBuddy's standalone-Skill uploader requires SKILL.md at the archive root.
    # Connector archives use a nested skills/ path, but that layout is rejected for
    # direct Skill publishing.
    standalone = dict(standalone_skill)
    # Keep an icon asset in standalone archives for clients that recognize it. WorkBuddy's
    # local standalone importer may use its default avatar instead; marketplace avatar
    # configuration remains a separate platform-side publishing setting.
    standalone["icon.png"] = icon
    write_zip(output / "data-fabric-workbuddy-skill.zip", standalone)
    print("Created WorkBuddy connector and standalone skill packages in", output)


if __name__ == "__main__":
    main()
