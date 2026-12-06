# Independent First-Use + Second-Application Reuse Evidence — 2026-12-06

Status: **in progress (maintainer rehearsal / single-operator run)**.

Serves issue **#888**; results backfill **#446** per [independent-first-use-zh.md](../independent-first-use-zh.md).

## Protocol-deviation registration (MUST read before judging this evidence)

The protocol and #888's acceptance require **two independent operators** with
counterbalanced order (`A: baseline→candidate`, `B: candidate→baseline`) and no
maintainer involvement. At the time of this run no second operator is available,
so this run is executed by the single assigned maintainer, `davidchen02`.

Consequences, recorded explicitly:

- This run **does not** by itself satisfy #888/#446's "two independent operators"
  acceptance as written. It is submitted as **rehearsal + single-operator
  evidence with a recorded deviation**.
- Learning-order bias is not counterbalanced: both artifact orders are executed
  by the same person, so "second run is smoother" cannot be attributed to the
  artifact.
- The operator is not "unfamiliar with repository internals"; gaps found are
  still valid, but a fluent pass is weaker evidence.
- Decision needed before closing #888: either (a) re-scope the issue to accept
  a maintainer single-operator run as a documented protocol deviation, or
  (b) obtain a second independent operator to complete the pair.

## Frozen artifact pair

| Role | Release | Source SHA | Immutable image (linux/amd64) | Install guide (doc revision) |
|---|---|---|---|---|
| Baseline | `v2.1.0-preview.1` (2026-11-09) | `570c2975fedbc886a37003a8b64b68caa699678c` | `ghcr.io/rhinolink-tech/data-fabric:v2.1.0-preview.1@sha256:7d47073fe806879968ed3c66f9d3b2b7b7a2020f419738c2cbb1b89d58f1ebbf` | `docs/releases/v2.1.0-preview.1-install.md` |
| Candidate | `v2.1.0-preview.3` (2026-11-25) | `2b2a218b209edb7d67ef02b4762d195f0622cd3c` | `ghcr.io/rhinolink-tech/data-fabric:v2.1.0-preview.3@sha256:0c5ada5c16f9a411ecc80f8fd1635733ab7e88cb5f2bdc2d74f27b54ca6278af` | `docs/releases/v2.1.0-preview.3-install.md` |

Candidate clean-runner acceptance: [run 45555480608](https://github.com/RhinoLink-Tech/data-fabric/actions/runs/45555480608).

## Environment (frozen before timing)

- Host: Windows 11 (10.0.26300), x86_64; Docker Engine 29.4.3 (build 055a478), Compose v5.1.3.
- Identity provider and tenant mapping: to be recorded per run.
- Sample source: seeded synthetic MySQL `orders` (3 rows), read-only `sample_reader` account.
- Policy: private source owned by first-usage principal in `quickstart` tenant; cross-tenant and second-app reuse configurations per `docs/mcp-deployment.md` §5–§6 and `docs/data-source-management-ui.md`.
- Approved synthetic environment only; no real business data.

## Task sheet (operator script, per artifact)

Timing starts when the operator is handed artifact identity + task sheet + doc
links. Each numbered item is one measurement point.

1. **Download & verify release files** — follow install guide §1 (download source archive + `.sha256`, verify, extract). Cache/transfer time recorded separately.
2. **Initialize & configure** — install guide §2: `onboard.py init`, set `.env` mode 0600, set `MCP_OIDC_ISSUER`/`MCP_OIDC_AUDIENCE`/scope, set exact `DATA_FABRIC_IMAGE` tag@digest.
3. **Start & diagnose** — install guide §3: compose pull/up/ps, `onboard.py doctor`. Unauthenticated MCP `401` expected.
4. **First authorized query** — `mcp-deployment.md` §5–§7: mint management token, (OIDC token), register synthetic source, connect client, run `list_data_sources` → `list_tables` → `describe_table` → `execute_sql_query` (`SELECT customer, amount FROM orders ORDER BY amount DESC`). Compare to fixture.
5. **Cross-tenant / column denial** — a principal outside `quickstart` (different tenant, no shared tenant) must not see the source or rows; restricted table/column hidden or rejected if configured.[^1]
6. **Second-application reuse** — second MCP application with an independent OIDC principal mapped to the approved tenant reuses the registered source and policy (no data-source credential copy) and completes the same authorized query.
7. **Recoverable failure** — trigger a documented safe failure (missing/expired MCP credential, or missing authorization). Record user-visible next step and correlation ID. No admin bypass.
8. **Stop & record** — stop the timer; record active vs elapsed time, retries, failures, maintainer interventions, doc gaps.
9. **Cleanup** — tear down this profile's Compose project and volumes only. Keep the release archive, `.env`, TLS key, keyring, digest, and source revision together in the change record.

[^1]: The evaluated profile registers one read-only table (`orders`) with no restricted
columns; column denial is exercised only if such a restriction is configured for the
run. Otherwise this check records the tenant-level denial and marks column denial
"not configured / unsupported" per the protocol's pass rule.

## Per-round record template

One block per operator per artifact. Filled below as runs complete.

### Run identity

- Operator alias & confirmation of unfamiliarity: `davidchen02` (maintainer; **not** independent — see deviation).
- Artifact type: baseline / candidate.
- Release tag, source SHA, image digest, platform:
- Doc revision (install guide commit/SHA):
- Host OS, arch, Docker Engine, Compose:
- MCP client & version:
- IdP & synthetic source config:
- Image cache state before timing & transfer bytes (separate from operator time):
- Order & UTC start/end:

### Results

| Check | Expected | Actual | Pass / Fail / Unsupported |
| --- | --- | --- | --- |
| First authorized query & fixture | 3 seeded rows, stable order | | |
| Unauthorized-tenant rejection | source + rows invisible | | |
| Restricted table/column rejection (if configured) | hidden or denied | | |
| Second app, independent principal, reuses source+policy | same authorized query, no credential copy | | |
| Safe failure & next-step guidance | documented next step + correlation ID | | |
| No credential leak | no token/password in captured output | | |

- Active operator time:
- Total elapsed:
- Failed attempts & retries:
- Maintainer interventions:
- Doc mismatches / missing prerequisites:
- Redacted evidence references:
- Unsupported cases & limitations:

## Rehearsal gap log

Filled during the rehearsal pass. Each entry: step, what the doc led to, what
broke or was ambiguous, severity (blocker/confusing/cosmetic).

| # | Step | Observation | Severity |
|---|---|---|---|
| G1 | Install §1→§2 (2026-12-06) | `onboard.py init` crashes on Windows hosts: `command_init` calls Unix-only `os.getgid()` (`AttributeError`). Prerequisites list "Python 3, sha256sum, bash-style `tar -xzf`" but never state a host-OS requirement, and the first command after extraction fails. Linux/macOS host assumed without being documented. | **blocker on Windows host** |
| G2 | Install §3+ (2026-12-06, doc trace) | The evaluated profile targets a single self-hosted `linux/amd64` host; there is no documented Windows host path, and the rehearsal workstation (Windows 11, WSL unavailable) cannot boot the Compose stack past §2. An operator therefore needs a Linux or macOS host (or a working WSL distribution with a Docker CLI). This is an environment prerequisite gap more than a doc bug; it blocks the stack steps on this host. | **blocker on this host** |

## Run matrix

| Run | Operator | Artifact | Order | Starts |
|---|---|---|---|---|
| R1 (candidate) | `davidchen02` | `v2.1.0-preview.3` | — | 2026-12-06 |

An `R2` baseline pass and a second-order pass of the same pair are planned but
not yet measured.

## Redaction & retention

- Commit only sanitized content from this file; keep detailed logs (full API
  responses, TLS, keyring, `.env`) in approved storage and reference them
  opaquely.
- Never commit tokens, passwords, source credentials, unredacted queries, raw
  row data, or real business data.