#!/usr/bin/env python3
"""Build the WorkBuddy Expert package that guides users through connector setup."""

import argparse
import json
import re
from pathlib import Path
from zipfile import ZIP_DEFLATED, ZipFile, ZipInfo


ROOT = Path(__file__).resolve().parents[2]
ICON = ROOT / "assets" / "data-fabric-icon.png"
CAPABILITY_CATALOG = ROOT / "docs" / "data-source-support.md"
SOURCE_RE = re.compile(r"^[a-z0-9]+(?:-[a-z0-9]+)*$")
ONLINE_CONNECTOR_SOURCE = "data-connection-analysis"
SELF_HOSTED_CONNECTOR_SOURCE = "data-fabric-selfhost"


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
description: Explain Data Fabric capabilities, guide source discovery, convert SQL, and perform authorized read-only analysis.
displayName:
  zh: 数据连接与多源分析
  en: Data Connections & Multi-Source Analysis
profession:
  zh: 数据连接与多源分析专家
  en: Data Connection and Multi-Source Analysis Expert
maxTurns: 24
---

# Data Fabric 数据连接与多源分析

Follow the bundled Expert Skill. It deliberately separates packaged product
facts from live account facts: first answer useful questions from the bundled
capability catalog, then use the connected Data Fabric connector only for
caller-visible sources, schemas, and query results. Do not let an unavailable
connector turn a whole response into an authorization failure notice.

The Expert depends on the connector for live data. If it is unavailable,
expired, or needs authorization, give the packaged answer that is available,
identify only the live portion that cannot be read, and direct the user to
complete the WorkBuddy connector card; the user must approve connection and
authorization before live data is accessible. Never request a database password,
access token, or browser callback URL in chat. Do not invent a caller-visible
source list, schema, or query output.

For an available connector, select only sources visible to the caller,
describe relevant tables before SQL, validate before execution, execute only
read-only SQL, bound result pages, and report whether the answer is complete
or partial. Source management requires the service to advertise the relevant
tool and the caller to hold its separate authorization; delete only after
explicit confirmation of the exact source.
"""


def connection_guidance(connector_source: str) -> str:
    if connector_source == ONLINE_CONNECTOR_SOURCE:
        return (
            "user one clear next step: connect **数据连接与多源分析 · SQL 方言转换** "
            "in WorkBuddy and complete browser authorization with their own Data Fabric account. "
            "Explain before connecting that this is the RhinoLink-operated online service. "
            "Only use sources returned for that account; an administrator-published read-only "
            "sample source may be shared."
        )
    if connector_source == SELF_HOSTED_CONNECTOR_SOURCE:
        return (
            "user one clear next step: connect **Data Fabric Self-hosted** in WorkBuddy, "
            "provide their own service endpoint, and complete the connector's supported "
            "authorization flow."
        )
    return (
        f"user one clear next step: connect the WorkBuddy connector `{connector_source}` "
        "and follow its supported authorization flow. Verify the service endpoint before use."
    )


def expert_skill(connector_source: str) -> str:
    template = """---
name: data-fabric-expert
description: Answer Data Fabric product capability questions from a bundled catalog, then use an authorized connector for live source discovery, schema inspection, SQL conversion, and read-only analysis.
license: Apache-2.0
---

# Data Fabric Expert: two evidence lanes

This Expert has two distinct kinds of evidence. Keep them separate in every
answer.

1. **Bundled product catalog** — `references/data-source-support.md` is a
   static catalog packaged with this Expert. It is appropriate for questions
   such as “which database types and file formats does Data Fabric support?”
   It reports types registered in this build, not sources visible in a user's
   account and not a promise that every deployment enables every type.
2. **Live account data** — caller-visible data sources, tables, rows, totals,
   connection health, and a service-verified SQL translation require the
   Data Fabric connector and an actual tool result.

Do not let a missing live connector suppress an answer that the bundled
catalog can support. Conversely, never present catalog entries, a remembered
table, or a model guess as the caller's live source list or query result.

## First response and connection state

__SERVICE_DISCLOSURE__

Classify the request before answering:

- **Product capability question:** answer from the bundled catalog immediately.
  Start that section with **“产品能力目录（包内静态）”**. Group the result
  usefully: relational/warehouse systems, object storage and files, table
  formats, and SQL dialect conversion. State that the detailed registered type
  matrix is in the packaged catalog and that a deployment can expose a subset.
- **Live account question:** discover the available connector tools. If tools
  are available, use them. If they are unavailable, state only in a short
  **“账户实时数据”** section that the account's source list/table/query cannot
  be read until the WorkBuddy connector is connected and authorized. Give the
  __CONNECTION_GUIDANCE__
  Do not begin or end the entire answer with “no result”.
- **Mixed question:** answer the catalog portion first, then separately report
  the status of the live portion.

Never ask the user to paste a database password, access token, endpoint with
credentials, or browser callback URL into chat.

## Capability answer baseline

When a user asks about support, give a concise factual overview before offering
to inspect the connected deployment. The packaged catalog covers, among others:

- **Databases and warehouses:** MySQL, PostgreSQL, MariaDB, SQL Server,
  Oracle, ClickHouse, Trino, Presto, openLooKeng, Hive, Druid, Databricks,
  BigQuery, Snowflake, Redshift, MaxCompute, Doris, StarRocks, Hologres,
  MongoDB, Dameng, KingbaseES, openGauss, TDSQL, TiDB, OceanBase
  (MySQL/Oracle), GaussDB (MySQL/PostgreSQL), GBase 8s/8t, and Oscar.
- **Object storage and file systems:** S3, MinIO, Alibaba OSS, Tencent COS,
  Azure Blob, Google Cloud Storage, Ozone, and HDFS.
- **File and table formats:** CSV, JSON/JSON Lines, Parquet, ORC, Avro OCF,
  text, Delta Lake, Apache Iceberg, and Apache Hudi, subject to the exact
  backend/format combinations in the catalog.
- **SQL:** read-only source-native SQL and dialect conversion when the deployed
  connector advertises the relevant translation tool.

Do not claim all listed entries are configured for the caller. Use the full
catalog to give exact type names, categories, support status, and limitations
when the user asks for detail.

## SQL conversion

If the connector advertises `list_supported_dialects` and `translate_sql`, use
them for a service-verified conversion and label the result as verified by the
connected service. If live tools are unavailable but the user supplies SQL and
names both dialects, you may provide a clearly labeled **“离线 SQL 转换草案（未
调用 Data Fabric，未执行）”**. Preserve identifiers where possible, call out
semantic risks such as date arithmetic, quoting, pagination, NULL ordering,
and upsert behavior, and invite the user to verify it after connecting. Do not
call an offline draft a tool result.

## Live discovery and read-only analysis

When live tools are available, list the caller's visible sources first. Pick a
source by its returned name/ID, inspect its relevant tables and columns, then
validate and execute only read-only SQL. Use a bounded page size, never invent
rows or aggregates, and say whether an answer is complete or partial. For a
source-management request, use only advertised management tools and keep
credential entry inside the browser-based onboarding flow. Any deletion needs
an explicit confirmation naming the exact source.
"""
    if connector_source == ONLINE_CONNECTOR_SOURCE:
        disclosure = (
            "Before the first live operation, briefly explain that this Expert uses "
            "RhinoLink's online Data Fabric service and that the user authorizes "
            "with their own account. Work only with sources returned for that identity; "
            "an administrator may also publish read-only sample sources for multiple "
            "accounts. Do not claim that an uncalled service returned data."
        )
    elif connector_source == SELF_HOSTED_CONNECTOR_SOURCE:
        disclosure = "This package uses the user's configured self-hosted Data Fabric service."
    else:
        disclosure = "Verify the selected connector and service endpoint before live operations."
    return (template.replace("__CONNECTION_GUIDANCE__", connection_guidance(connector_source))
            .replace("__SERVICE_DISCLOSURE__", disclosure))


def package_files(connector_source: str, publisher_email: str) -> dict[str, bytes]:
    first_prompt = "先展示 Data Fabric 的静态支持目录（数据库、文件和 SQL 方言），再检查连接器是否已就绪；若已连接，列出我可见的数据源。"
    first_prompt_en = "First show Data Fabric's static support catalog for databases, files, and SQL dialects, then check whether the connector is ready; if connected, list my visible data sources."
    plugin = {
        "name": "data-fabric-source-analysis",
        "version": "1.0.4",
        "description": "Data Fabric capability guidance, source discovery, SQL conversion, and governed read-only multi-source analysis.",
        "author": {"name": "RhinoLink Tech", "email": publisher_email},
        "agents": ["./agents/data-fabric-source-analyst.md"],
        "skills": ["./skills/data-fabric-expert"],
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
        "defaultInitPrompt": {"zh": first_prompt, "en": first_prompt_en},
        "plugin": "data-fabric-source-analysis",
        "tags": [
            {"zh": "数据连接", "en": "Data connections"},
            {"zh": "SQL 方言转换", "en": "SQL translation"},
            {"zh": "多源分析", "en": "Multi-source analysis"},
        ],
        "quickPrompts": [
            {"zh": first_prompt, "en": first_prompt_en},
            {"zh": "列出 Data Fabric 支持的数据库、文件格式和 SQL 方言，并说明哪些需要连接后确认。", "en": "List supported databases, file formats, and SQL dialects, then identify what needs a live connection."},
            {"zh": "将一段 PostgreSQL SQL 转换为 MySQL 方言；没有连接时请给出明确标记的离线草案。", "en": "Translate PostgreSQL SQL to MySQL; if offline, provide a clearly labeled draft."},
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
            "It can answer bundled product-capability questions before a live connection is available; caller-visible sources, schemas, and query results still require the user to approve connection and authorization. This package contains no credentials and does not deploy a service.\n"
        ).encode(),
        "skills/data-fabric-expert/SKILL.md": expert_skill(connector_source).encode(),
        "skills/data-fabric-expert/references/data-source-support.md": CAPABILITY_CATALOG.read_bytes(),
    }
    return files


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="Directory for data-fabric-workbuddy-expert.zip")
    parser.add_argument("--publisher-email", required=True, help="Monitored publisher contact shown to WorkBuddy reviewers")
    parser.add_argument("--connector-source", default=ONLINE_CONNECTOR_SOURCE, help="Already-listed WorkBuddy connector source required by this Expert; defaults to the published online connector")
    args = parser.parse_args()
    publisher_email = validate_publisher_email(args.publisher_email)
    connector_source = validate_connector_source(args.connector_source)
    args.output.mkdir(parents=True, exist_ok=True)
    target = args.output / "data-fabric-workbuddy-expert.zip"
    write_zip(target, package_files(connector_source, publisher_email))
    print("Created WorkBuddy Expert package:", target)


if __name__ == "__main__":
    main()
