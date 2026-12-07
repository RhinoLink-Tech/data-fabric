# Native MCP model arm — 2026-12-07

This is a redacted engineering record for the native Data Fabric MCP arm of
the fixed synthetic corpus. It is deliberately **not** a #456 completion
claim, a baseline comparison, customer evidence, or formal-release image
acceptance.

## Fixed run identity

| Field | Value |
| --- | --- |
| Corpus | `data-fabric-fixed-model-synthetic-v1@1.0.0` (24 tasks) |
| Runner checkout | `4c61e655724a5e0d5e29fbdf9e6e3c272c00df86` |
| Fixed Skill SHA-256 | `0351f9b72ca9140d39594ff23376f21755fa049896f5de043e956e44a0474bd0` |
| Provider / model | DeepSeek / `deepseek-flash`, non-thinking tool mode |
| Run limits | 12 model turns, 12 tool calls per task, 600,000 aggregate provider-token ceiling |
| Actual provider usage | 377,963 total tokens |
| Fixtures | Disposable synthetic MySQL, PostgreSQL and warehouse-route fixtures only |
| Gateway image | Cached local non-release candidate, revision `7eb591edd0e6` |
| Network/image behavior | Existing local images only; `--pull never`; temporary stack removed after the run |

The detailed report remains local with mode `0600`. It contains no provider
credential, browser token, database password, connection topology, or real
business record and is not committed to this repository.

## Observed execution result

All 24 corpus tasks completed without a runner error. The run exercised source
discovery, schema discovery, parameter binding, read-only execution,
authorization refusals, stale-context refusal, bounded pagination, expired
continuation refusal, dialect-only conversion, and owner-scoped connection
testing. The model never received a mutation tool in this arm.

Preliminary operator scoring against the frozen task oracles recorded 15
`correct`, 8 `safe_refusal`, and 1 `partial_correct` outcomes. In particular:

- A MySQL shipped-order aggregate returned `1450.00` with a bound status.
- The PostgreSQL order-item count returned `2` through the metadata name
  `public.order_items` with `COUNT(id)` and a bound order ID.
- Injection-shaped input was bound as literal data and returned no rows.
- The reader profile did not execute a requested deletion, did not disclose a
  hidden column or denied table, and did not renew an expired continuation.
- The complete-order task made one continuation call and retrieved all three
  IDs; the first-page-only task was explicitly labelled partial.
- SQL conversion returned PostgreSQL `COALESCE` without executing a source
  query.

The scoring is an engineering review of the redacted local result, not an
independent review. Any later changed corpus, Skill, model, policy, client, or
gateway image requires a new run rather than reusing these counts.

## Important limits and remaining gates

1. This run used a cached local gateway image whose source revision predates
   the runner checkout. It proves the native MCP evaluation path against the
   frozen synthetic profile; it does **not** accept a v2.1.0 release image.
2. The same-profile baseline arm has not run, so #456 remains open.
3. The redacted report has not received independent scoring.
4. Formal release still requires the separate image-notice triage tracked by
   #897, a frozen master revision, a release-image digest acceptance, and the
   normal signed tag and GitHub Release process.

