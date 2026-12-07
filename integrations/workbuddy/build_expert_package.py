#!/usr/bin/env python3
"""Build the WorkBuddy Expert package that guides users through connector setup."""

import argparse
import json
import re
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo


ROOT = Path(__file__).resolve().parents[2]
SKILL = ROOT / "skills" / "data-fabric-query"
ICON = ROOT / "assets" / "data-fabric-icon.png"
SOURCE_RE = re.compile(r"^[a-z0-9]+(?:-[a-z0-9]+)*$")


def write_zip(path: Path, files: dict[str, bytes]) -> None:
    with ZipFile(path, "w", ZIP_DEFLATED) as archive:
        for name, content in sorted(files.items()):
            entry = ZipInfo(name, (1980, 1, 1, 0, 0, 0))
            entry.compress_type = ZIP_DEFLATED
            entry.create_system = 3
            entry.external_attr = 0o100644 << 16
            archive.writestr(entry, content)


def validate_publisher_email(value: str) -> str:
    value = value.strip()
    if not value or "@" not in value or value.startswith("@") or value.endswith("@"):
        raise ValueError("--publisher-email must be a monitored publisher contact address")
    return value


def validate_connector_source(value: str) -> str:
    if not SOURCE_RE.fullmatch(value):
        raise ValueError("--connector-source must be a lowercase kebab-case WorkBuddy connector source")
    return value


def expert_agent() -> str:
    return """---
name: data-fabric-source-analyst
description: Guide authorized users through Data Fabric source discovery, SQL conversion, and read-only analysis.
displayName:
  zh: 数据连接与多源分析
  en: Data Connections & Multi-Source Analysis
profession:
  zh: 数据连接与多源分析专家
  en: Data Connection and Multi-Source Analysis Expert
maxTurns: 24
---

# Data Fabric 数据连接与多源分析

Use the connected Data Fabric connector to discover authorized source types and
data sources, inspect schemas, convert SQL dialects, and run policy-constrained
read-only analysis. The Expert depends on the connector; do not claim results
from Data Fabric until its tools are actually available and called.

If the connector is unavailable, expired, or needs authorization, say that
Data Fabric was not called. Ask the user to complete the WorkBuddy connector
card; the user must approve connection and authorization before tools can be
used. Then rediscover tools. Never request a database password, access token,
or browser callback URL in chat. Do not invent a source list, schema, SQL
translation, or query output while waiting for a connection.

For an available connector, follow the bundled Data Fabric Skill. Select only
sources visible to the caller, describe relevant tables before SQL, validate
before execution, execute only read-only SQL, bound result pages, and report
whether the answer is complete or partial. Source management requires the
service to advertise the relevant tool and the caller to hold its separate
authorization; delete only after explicit confirmation of the exact source.
"""


def package_files(connector_source: str, publisher_email: str) -> dict[str, bytes]:
    first_prompt = "列出我已授权的数据源和支持的类型，帮我选择一个源查看订单表结构。"
    plugin = {
        "name": "data-fabric-source-analysis",
        "version": "1.0.0",
        "description": "Guided Data Fabric source discovery, SQL conversion, and read-only multi-source analysis.",
        "author": {"name": "RhinoLink Tech", "email": publisher_email},
        "agents": ["./agents/data-fabric-source-analyst.md"],
        "skills": ["./skills/data-fabric-query"],
        "expertType": "agent",
        "agentName": "data-fabric-source-analyst",
        "displayName": {"zh": "数据连接与多源分析", "en": "Data Connections & Multi-Source Analysis"},
        "profession": {"zh": "数据连接与多源分析专家", "en": "Data Connection and Multi-Source Analysis Expert"},
        "displayDescription": {
            "zh": "统一连接数据库、数仓、对象存储和文件，发现结构、转换 SQL 方言并在授权范围完成只读多源分析。",
            "en": "Connect authorized data sources, inspect schemas, translate SQL dialects, and perform governed read-only analysis.",
        },
        "avatar": "avatars/data-fabric.png",
        "categoryId": "04-DataAI",
        "defaultInitPrompt": {"zh": first_prompt, "en": "List my authorized data sources and supported types, then help me inspect an orders table."},
        "plugin": "data-fabric-source-analysis",
        "tags": [
            {"zh": "数据连接", "en": "Data connections"},
            {"zh": "SQL 方言转换", "en": "SQL translation"},
            {"zh": "多源分析", "en": "Multi-source analysis"},
        ],
        "quickPrompts": [
            {"zh": first_prompt, "en": "List my authorized data sources and supported types, then help me inspect an orders table."},
            {"zh": "将一段 PostgreSQL SQL 转换为 MySQL 方言，不执行查询。", "en": "Translate PostgreSQL SQL to MySQL without executing a query."},
            {"zh": "在已授权数据源中查询本月订单数量，并说明结果是否完整。", "en": "Count this month's orders in an authorized source and state whether the result is complete."},
        ],
        "dependencies": {"connectors": [connector_source]},
        "homepage": "https://github.com/RhinoLink-Tech/data-fabric",
        "license": "Apache-2.0",
        "keywords": ["data-fabric", "mcp", "sql", "data-connections"],
    }
    files = {
        ".codebuddy-plugin/plugin.json": (json.dumps(plugin, ensure_ascii=False, indent=2) + "\n").encode(),
        "agents/data-fabric-source-analyst.md": expert_agent().encode(),
        "avatars/data-fabric.png": ICON.read_bytes(),
        "README.md": (
            "# Data Fabric 数据连接与多源分析 Expert\n\n"
            "This Expert declares the WorkBuddy connector dependency `" + connector_source + "`. "
            "WorkBuddy presents the connector guidance before a conversation. The user must approve connection and authorization; this package contains no credentials and does not deploy a service.\n"
        ).encode(),
    }
    for path in sorted(SKILL.rglob("*")):
        if path.is_file():
            files["skills/data-fabric-query/" + path.relative_to(SKILL).as_posix()] = path.read_bytes()
    return files


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="Directory for data-fabric-workbuddy-expert.zip")
    parser.add_argument("--publisher-email", required=True, help="Monitored publisher contact shown to WorkBuddy reviewers")
    parser.add_argument("--connector-source", default="data-fabric-selfhost", help="Already-listed WorkBuddy connector source required by this Expert")
    args = parser.parse_args()
    publisher_email = validate_publisher_email(args.publisher_email)
    connector_source = validate_connector_source(args.connector_source)
    args.output.mkdir(parents=True, exist_ok=True)
    target = args.output / "data-fabric-workbuddy-expert.zip"
    write_zip(target, package_files(connector_source, publisher_email))
    print("Created WorkBuddy Expert package:", target)


if __name__ == "__main__":
    main()
