"""Validate same-workload comparison evidence before publishing it as an artifact."""
from collections import Counter
import itertools
import json
from pathlib import Path
import sys

BACKENDS = ("mysql", "sqlite", "sqlite", "mysql")
CASES = {"A01", "A05", "A06", "A12", "A13", "A14", "A15", "A16", "A17", "A19"}
MCP_ONLY = {"A14", "A15", "A16"}
SURFACES = {"rest", "mcp-http"}
EXPECTED_TASKS = set(itertools.product(SURFACES, {"mysql", "postgresql"}, {"first_page", "complete_result"}))


def require(condition, description):
    if not condition:
        raise ValueError(description)


def lines(path):
    with path.open(encoding="utf-8") as f:
        return [json.loads(line) for line in f if line.strip()]


def validate(directory):
    directory = Path(directory)
    revisions, images, fixtures = set(), set(), set()
    reports = []
    for index, backend in enumerate(BACKENDS, 1):
        prefix = directory / f"run-{index}-{backend}"
        with Path(str(prefix) + "-summary.json").open(encoding="utf-8") as f:
            summary = json.load(f)
        require(summary["metadata_backend"] == backend and summary["server_mode"] == "debug", f"{prefix}: incorrect backend or mode")
        require(not summary["working_tree_dirty"], f"{prefix}: dirty checkout")
        require(summary["source_revision"] and summary["gateway_image_id"], f"{prefix}: missing identity")
        revisions.add(summary["source_revision"])
        images.add(summary["gateway_image_id"])
        fixtures.add((summary["mysql_fixture_image"], summary["postgresql_fixture_image"]))
        for field in ("api_and_sources_ready_ns", "mcp_ready_since_start_ns", "first_authorized_rest_request_ns", "first_authorized_rest_since_start_ns"):
            require(summary[field] > 0, f"{prefix}: {field} missing")
        require(summary["periodic_sample_count"] > 0, f"{prefix}: no workload resource samples")
        records = lines(Path(str(prefix) + "-resources.jsonl"))
        require(len(records) == summary["resource_sample_count"], f"{prefix}: resource sample count differs")
        require(sum(r["phase"] == "workload" for r in records) == summary["periodic_sample_count"], f"{prefix}: missing workload samples")
        components = summary["post_setup_quiescent_sample"]["component_bytes"]
        require({"api", "mcp", "source_mysql", "source_postgresql", "issuer"} <= components.keys(), f"{prefix}: missing resource role")
        require(("metadata_mysql" in components) == (backend == "mysql"), f"{prefix}: metadata role mismatch")

        acceptance = lines(Path(str(prefix) + "-acceptance.jsonl"))
        expected_cases = set(itertools.product(CASES, SURFACES))
        require({(r["case"], r["transport"]) for r in acceptance} == expected_cases and len(acceptance) == len(expected_cases), f"{prefix}: incomplete acceptance matrix")
        for record in acceptance:
            expected = "unsupported" if record["case"] in MCP_ONLY and record["transport"] == "rest" else "pass"
            require(record["result"] == expected, f"{prefix}: acceptance {record['case']} {record['transport']} failed")
            require(record["candidate_sha"] == summary["source_revision"] and record["gateway_image_id"] == summary["gateway_image_id"], f"{prefix}: acceptance identity mismatch")
            require(record["profile"]["metadata_backend"] == backend and record["profile"]["server_mode"] == "debug", f"{prefix}: acceptance profile mismatch")

        tasks = lines(Path(str(prefix) + "-tasks.jsonl"))
        run = [r for r in tasks if r["type"] == "run"]
        require(len(run) == 1 and run[0]["gateway_image_id"] == summary["gateway_image_id"], f"{prefix}: benchmark identity mismatch")
        require(run[0]["server_mode"] == "debug" and run[0]["metadata_store"].lower() == backend, f"{prefix}: benchmark profile mismatch")
        sample_records = [r for r in tasks if r["type"] == "sample"]
        require(len(sample_records) == 160 and all(r["result"] == "pass" for r in sample_records), f"{prefix}: sample failures or missing samples")
        counts = Counter((r["transport"], r["source"], r["scenario"]) for r in sample_records)
        require(set(counts) == EXPECTED_TASKS and all(count == 20 for count in counts.values()), f"{prefix}: per-task samples mismatch")
        task_summaries = [r for r in tasks if r["type"] == "summary"]
        groups = {(r["transport"], r["source"], r["scenario"]) for r in task_summaries}
        require(groups == EXPECTED_TASKS and len(task_summaries) == len(EXPECTED_TASKS), f"{prefix}: benchmark groups mismatch")
        require(all(r["successful_sample_count"] == 20 and r["failed_sample_count"] == 0 for r in task_summaries), f"{prefix}: benchmark sample count mismatch")
        reports.append({
            "run": index, "backend": backend,
            "post_setup_gateway_and_metadata_bytes": summary["post_setup_quiescent_sample"]["gateway_and_metadata_bytes"],
            "sampled_peak_gateway_and_metadata_bytes": summary["gateway_and_metadata_sampled_peak_bytes"],
            "resource_samples": summary["resource_sample_count"],
            "first_authorized_since_start_ns": summary["first_authorized_rest_since_start_ns"],
        })
    require(len(revisions) == len(images) == len(fixtures) == 1, "comparison runs have different source, image or source fixture identities")
    result = {"source_revision": next(iter(revisions)), "gateway_image_id": next(iter(images)), "runs": reports,
              "notes": "Sequential ABBA runs with warm image cache. Sampled Docker stats are not RSS or true peak. Both modes use debug and a synthetic issuer; these are not production equivalence or capacity claims."}
    with (directory / "comparison-summary.json").open("x", encoding="utf-8") as f:
        json.dump(result, f, ensure_ascii=False, indent=2)
        f.write("\n")
    return result


if __name__ == "__main__":
    if len(sys.argv) != 2:
        raise SystemExit("usage: check_results.py EVIDENCE_DIRECTORY")
    try:
        print(json.dumps(validate(sys.argv[1]), ensure_ascii=False, indent=2))
    except (OSError, KeyError, ValueError, json.JSONDecodeError) as exc:
        raise SystemExit(f"comparison evidence invalid: {exc}") from exc
