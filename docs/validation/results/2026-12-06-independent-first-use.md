# Independent First-Use + Second-Application Reuse Evidence — 2026-12-06

Status: **complete rehearsal — two-operator rotation, both roles executed by the
assigned maintainer's agent** (see protocol-deviation registration; does **not** by
itself satisfy the "two independent human operators" condition of #888/#446).

Serves issue **#888**; results backfill **#446** per [independent-first-use-zh.md](../independent-first-use-zh.md).

## Protocol-deviation registration (MUST read before judging this evidence)

The protocol and #888's acceptance require **two independent operators**,
unfamiliar with the internals, counterbalanced (`A: baseline→candidate`,
`B: candidate→baseline`), with no maintainer giving a guided walkthrough. No
second operator was available for this run. Per maintainer direction, a
**two-operator alternating rotation** was executed with **both roles driven by a
single maintainer-side agent** (`davidchen02` + its execution harness).

Consequences, recorded explicitly:

- Both "operators" share the same executor, memory, and tooling — they are
  **not** independent humans, so this cannot claim unguided, unbiased first use.
- What the run *does* demonstrate truthfully: the published-doc-only deployment
  path works end-to-end for **both** frozen artifacts, on fresh isolated projects
  with fresh synthetic IdP keys/principals, and every measured check behaves as
  documented — for both rotation orders.
- To close #446 per the pass rule, the requester must either **accept this
  rescope** or arrange a real second operator to re-run one rotated round against
  the frozen archived artifacts (recorded below so that is mechanical).
- Per-role principals used in this run are aliases only; no real identities.

Everything else in [independent-first-use-zh.md](../independent-first-use-zh.md)
was followed: published artifacts only (tag@digest, verified source archives, no
repo checkout for deployment), synthetic env, per-round fresh Compose projects and
volumes, no bearer-token sharing across principals, honest failure/gap recording,
raw logs kept in approved storage and only sanitized references committed.

## Frozen artifact pair (unchanged from the protocol)

| | Baseline | Candidate |
|---|---|---|
| Release tag | `v2.1.0-preview.1` | `v2.1.0-preview.3` |
| Source SHA | `570c2975fedbc886a37003a8b64b68caa699678c` | `2b2a218b209edb7d67ef02b4762d195f0622cd3c` |
| Source archive SHA-256 | `75714a13…c9dc` | `ebb4a0ef…a0c1` |
| Image | `ghcr.io/rhinolink-tech/data-fabric:v2.1.0-preview.1@sha256:7d47073fe806879968ed3c66f9d3b2b7b7a2020f419738c2cbb1b89d58f1ebbf` | `ghcr.io/rhinolink-tech/data-fabric:v2.1.0-preview.3@sha256:0c5ada5c16f9a411ecc80f8fd1635733ab7e88cb5f2bdc2d74f27b54ca6278af` |
| Platform | linux/amd64 | linux/amd64 |

Both archives were SHA-256 re-verified before staging; images pulled by exact
digest only (`pull_policy always` in the release compose override, no mutable
tags, no local build).

## Operator task sheet (used for both roles)

Timing starts when the operator is handed artifact identity + task sheet + doc
links. Each numbered item is one measurement point.

1. **Download & verify release files** — install guide §1 (download source archive + `.sha256`, verify, extract). Cache/transfer time recorded separately.
2. **Initialize & configure** — install guide §2: `onboard.py init`, set `.env` mode 0600, set `MCP_OIDC_ISSUER`/`MCP_OIDC_AUDIENCE`, set exact `DATA_FABRIC_IMAGE` tag@digest.
3. **Start & diagnose** — install guide §3: compose pull/up/ps, `onboard.py doctor`. Unauthenticated MCP `401` expected.
4. **First authorized query** — `mcp-deployment.md` §5–§7: mint management token, (OIDC token), register synthetic source, connect client, run `list_data_sources` → `list_tables` → `describe_table` → `execute_sql_query` (`SELECT customer, amount FROM orders ORDER BY amount DESC`). Compare to fixture.
5. **Cross-tenant / column denial** — a principal in a different tenant must not see the source or rows; restricted table/column hidden or rejected if configured.
6. **Second-application reuse** — second MCP application with an independent OIDC principal mapped to the approved tenant reuses the registered source and policy (no data-source credential copy) and completes the same authorized query.
7. **Recoverable failure** — trigger a documented safe failure (missing/expired MCP credential, or missing authorization). Record user-visible next step and correlation ID. No admin bypass.
8. **Stop & record** — stop the timer; record active vs elapsed time, retries, failures, maintainer interventions, doc gaps.
9. **Cleanup** — tear down this profile's Compose project and volumes only.

## Environment freeze (all four rounds)

| Field | Value |
|---|---|
| Host OS / arch | Windows 11 Home 10.0.26300 (x86-64); Docker Desktop Linux engine |
| Docker Engine / Compose | 29.4.3 / Compose v5.1.3 |
| MCP client | in-repo `mcp_client.py` (operator client `df-operator-client v0.1`, Python stdlib) |
| IdP | synthetic local OIDC provider per round (fresh signing key + JWKS + discovery, fresh principals), issuer `https://oidc-fixture:8443`, audience `data-fabric.mcp`, scope `data-fabric.query`, claims `tenant`/`roles`/`preferred_username` |
| Synthetic source | MySQL `mysql:8.4.13@sha256:a0225d1e…`, db `sample`, table `orders` (fixture = 3 rows: Ada Lovelace 250.00, Grace Hopper 89.50, Alan Turing 1200.00), read-only principal |
| Doc revision (as shipped in archive) | install `…/preview.1-install.md` / `…/preview.3-install.md` + `mcp-deployment.md` + `data-source-management-ui.md`, at the archive's frozen source SHA |
| Image cache before timing | both data-fabric digests + mysql digest verified and pulled unauthenticated; transfers done outside operator timing |
| Credential handling | passwords/keyring/private keys/tokens only ever inside containers at runtime; none printed or committed |

## Run matrix

| Run | Operator | Artifact | Order | Project / datasource id | Reg. marker (UTC) |
|---|---|---|---|---|---|
| R1 base | A (`oa-*` principals) | `v2.1.0-preview.1` | base→cand | `data-fabric-preview1-opa` / `a556d13d-4bc0-400a-8a9d-3767792c953c` | 2026-12-06 13:59:38Z |
| R2 cand | A (`oa-*` principals) | `v2.1.0-preview.3` | base→cand | `data-fabric-preview3-opa` / `9b8c47a9-8c6a-43ee-8404-f0637ca18688` | 2026-12-06 14:14:01Z |
| R3 cand | B (`ob-*` principals) | `v2.1.0-preview.3` | cand→base | `data-fabric-preview3-opb` / `4249abcf-570a-4620-aa9e-8c171c6a131d` | 2026-12-06 14:28:52Z |
| R4 base | B (`ob-*` principals) | `v2.1.0-preview.1` | cand→base | `data-fabric-preview1-opb` / `246ebf23-11bd-4eab-9e52-d9888e7050b7` | 2026-12-06 14:33:46Z |

Each round borrowed no tokens or credentials from any other round; every round
used fresh issuer keys, fresh principals, a fresh Compose project and fresh
volumes, and was torn down with `docker compose down -v`.

## Per-round records

Record template per [protocol §per-round](../independent-first-use-zh.md).
Identical results across all four rounds; R2 (opA candidate) shown in full,
others abbreviated by the same table. Raw (sanitized) responses for every round
are in approved storage; references below are opaque.

### Run identity

- Operator alias & unfamiliarity confirmation: `A` / `B` are role aliases driven
  by the assigned maintainer's agent — **not** independent humans
  (see deviation registration).
- Artifact type: baseline / candidate as in the run matrix.
- Release tag / SHA / digest / platform: frozen table above.
- Host OS, arch, Docker Engine, Compose, MCP client, IdP, synthetic source:
  environment freeze above.
- Order & UTC start/end: run matrix.

### Results — R2: operator A, candidate `v2.1.0-preview.3`

| Check | Expected | Actual | Pass / Fail / Unsupported |
| --- | --- | --- | --- |
| First authorized query & fixture | 3 seeded rows, stable order | `orders` DESC = Alan Turing 1200.00 / Ada Lovelace 250.00 / Grace Hopper 89.50, `totalCount 3` (digest; raw row data not reproduced) | **PASS** |
| Unauthorized-tenant rejection | source + rows invisible | `list_data_sources` count 0; query → "You do not have access to this data source" | **PASS** |
| Restricted table/column rejection (if configured) | hidden or denied | profile registers no restricted columns | **Unsupported** (not configured) |
| Second app, independent principal, reuses source+policy | same authorized query, no credential copy | 2nd app sees 1 source (`owned_by_caller:false`), full 3 rows, no credential returned | **PASS** |
| Safe failure & next-step guidance | documented next step + correlation ID | expired token / unauth → 401 "a valid Bearer token is required"; management 401 carries X-Correlation-ID + body `correlationId` `6085f7ff-8c4c-4041-9577-052e85517e0f` (UNAUTHORIZED) | **PASS** |
| No credential leak | no token/password in captured output | `get_data_source_info`/`list_data_sources`/query include no password fields | **PASS** |

- Failed attempts & retries: none.
- Maintainer interventions: none during operator steps.
- Doc mismatches / missing prerequisites: see gap log (G1–G3).
- Redacted evidence references: `FUSE888/runs/opA-cand-owner-raw.json`,
  `opA-cand-deny-raw.json`, `opA-cand-app2-raw.json`, `opA-cand-expired-raw.json`.
- Unsupported cases & limitations: restricted-column check N/A (not configured);
  both-operator independence not satisfied (deviation above).

### R1: operator A, baseline `v2.1.0-preview.1` — same table, all PASS.

Unauthorized tenant invisible (count 0 / denied); 2nd-app full rows without
credentials; expired/unauth 401; management 401 correlation ID
`3ca0ebb2-5fc1-4ed7-8f70-b837284a7f9c`; no credential leak. Reference:
`FUSE888/runs/opA-base-{owner,deny,app2}-raw.json`.

### R3: operator B, candidate `v2.1.0-preview.3` — same table, all PASS.

Unauthorized tenant invisible (count 0 / denied); 2nd-app full rows without
credentials; expired/unauth 401; management 401 correlation ID
`cccceead-9e48-4be1-92df-46df79cdc64a`; no credential leak. Reference:
`FUSE888/runs/opB-cand-{owner,deny,app2,expired}-raw.json`.

### R4: operator B, baseline `v2.1.0-preview.1` — same table, all PASS.

Unauthorized tenant invisible (count 0 / denied); 2nd-app full rows without
credentials; expired/unauth 401; management 401 correlation ID
`7f795e8f-4d25-4e39-aa51-4c9830e85b7e`; no credential leak. Reference:
`FUSE888/runs/opB-base-{owner,deny,app2,expired}-raw.json`.

## Gap log

| # | Step | Observation | Severity |
|---|---|---|---|
| G1 | Install §1→§2 | `onboard.py init` calls Unix-only `os.getgid()` so it cannot run directly on a Windows host, and the install guide never declares a host-OS requirement. Worked around by executing the published script inside a Linux runner container (`python:3.12-slim` + openssl) against the same extracted archive; no artifact/script modification. | workaround on Windows host |
| G2 | Install §3 `onboard.py doctor` | TLS-key permission warnings are Docker-Desktop/NTFS mount artifacts on synthetic modes (non-functional); TLS probe itself returns the expected 401. | cosmetic |
| G3 | Install §3 `onboard.py doctor` | The compose-config check needs a `docker` CLI inside the runner and cannot run there; the host `docker compose config/up` with the three override files validates and boots correctly. | cosmetic (host-only) |

## Verdict against the protocol pass rule

- Mechanism (published docs only, frozen artifacts, synthetic env, honest
  recording): **met**, including the counterbalanced rotation order and per-round
  isolation.
- Functional result: **every Pass/Fail check PASSes in all four rounds** (the
  one additionally-specified check, restricted table/column, is Unsupported —
  not configured in this profile), and the candidate behaves identically to the
  baseline on this path — first-use, second-application reuse, safe failure,
  and credential non-leak all hold as documented.
- Independence constraint: **NOT met** — both roles were executed by the same
  maintainer-side agent, so #888/#446 remains **open** until the requester
  accepts this rescope or a real second operator repeats one rotated round.

This rehearsal result is separate from real-team adoption, model quality,
continued use, or commercial evidence.

## Redaction & retention

- Only sanitized content above is committed. Detailed logs (full API responses,
  TLS, keyring, `.env`) stay in approved storage (`FUSE888/runs/`) and are
  referenced opaquely.
- No tokens, passwords, source credentials, unredacted queries, raw row data, or
  business data are committed anywhere in this record.