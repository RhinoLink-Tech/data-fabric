# Real-model preflight — 2026-12-07

This is a redacted aggregate record for the first approved real-model preflight
against the disposable Data Fabric reference profile. It is not a replacement
for the fixed 24-task model-evaluation corpus, a baseline comparison, or the
completion evidence required by [#456](https://github.com/RhinoLink-Tech/data-fabric/issues/456).

| Field | Recorded value |
| --- | --- |
| Terminal classification | `correct` |
| Scope | One metadata-only task: discover the caller-visible data sources. No table or row query was permitted. |
| Provider / model | DeepSeek / `deepseek-flash` |
| Gateway source revision | `f423b197062032396afe66dd461977f05968b67c` |
| Gateway image | Local, offline-built `data-fabric-eval-current:f423b197-r1` (`sha256:e4d94556e40fb0c4ac6c740822f5a0063f06beb9ad3104d193c50beab0915a0f`) |
| Fixture sources | Disposable synthetic MySQL and PostgreSQL sources only |
| Identity / tool scope | Synthetic `app-a`; exactly one MCP `list_data_sources` call |
| Policy checks before model invocation | Cross-tenant access, a restricted column, and invalid MCP audience were denied by the reference profile |
| Tokens | 796 prompt + 72 completion = 868 total |
| Image/network behavior | Cached local images only (`--pull never`); temporary containers and volumes were removed after the run |
| Cost / transcript | Provider-side cost was not asserted; raw prompts and transcripts remain private and are not stored in this repository |

The model used the allowed tool and summarized exactly two synthetic sources:
one MySQL source and one PostgreSQL source. This demonstrates the minimal
real-model → MCP → Data Fabric metadata path only. It does not establish SQL
quality, authorization behavior under model choice, cross-source behavior,
SQL translation quality, or commercial readiness.

## Next evidence

Complete the frozen 24-task corpus with the approved budget, retain redacted
private per-attempt evidence, and run the same synthetic profile through the
defined baseline arm before closing #456.
