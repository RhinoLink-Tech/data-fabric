# Next patch preparation

[中文](next-patch-preparation-zh.md) · [Release process](../releasing.md) · [Current formal release](https://github.com/RhinoLink-Tech/data-fabric/releases/tag/v2.1.0)

This is a **preparation record, not a new release or a commitment to a version or date**. A patch such as `v2.1.1` is a possible next step after the checks below. The published formal release remains v2.1.0.

The scope below was reviewed on 2026-12-15 at master `afd8a7062942b78d44f955019f32902cc84e70a6`, after v2.1.0 source `4021936f37a635491a223e0a823dcb234e0bb0aa`. Recheck the [current comparison](https://github.com/RhinoLink-Tech/data-fabric/compare/v2.1.0...master), open issues and exact candidate SHA before freezing a release; later work is not automatically included in this snapshot.

## Candidate changes and boundaries

| Change since v2.1.0 | Current status and release wording |
| --- | --- |
| Oracle pagination | [#918](https://github.com/RhinoLink-Tech/data-fabric/pull/918) removes one trailing SQL terminator before batch pagination and rejects ambiguous multiple statements. It is in the reviewed master snapshot, not in the v2.1.0 image. Consult the [connector catalog](../data-source-support.md) for exact supported Oracle operations and versions. |
| WorkBuddy Expert | [#917](https://github.com/RhinoLink-Tech/data-fabric/pull/917) prepares Expert v1.0.4 with online-connector guidance and an explicit self-hosted build option. At merge time the package had not been submitted to WorkBuddy or independently tested by a separate user. Verify the platform's current state separately; a repository merge does not publish a marketplace asset. |
| v2.1.0 archive recovery and guidance | [#920](https://github.com/RhinoLink-Tech/data-fabric/pull/920) adds the v2.1.0 archive identity to the current **external** recovery helper and corrects installation/status guidance. The v2.1.0 archive, its bundled helper and image remain unchanged. The published archive/image recovery was rehearsed with synthetic data; adopters still need to verify their own backup and keys. |
| Local MCP TLS compatibility | [#939](https://github.com/RhinoLink-Tech/data-fabric/pull/939) generates a server-auth end-entity certificate for newly initialized local profiles. Existing certificate/key pairs remain unchanged; older local certificates may require deliberate rotation and renewed client trust. The fix is on master, not in the v2.1.0 archive or image. |
| Experimental SQLite snapshot safety | [#933](https://github.com/RhinoLink-Tech/data-fabric/pull/933) refuses operations while a selected service is paused or restarting; [#934](https://github.com/RhinoLink-Tech/data-fabric/pull/934) bounds Docker operations; [#938](https://github.com/RhinoLink-Tech/data-fabric/pull/938) preserves the primary error when cleanup fails. A timed-out Docker CLI does not prove its container stopped. Ownership-safe temporary-file cleanup remains open in [#927](https://github.com/RhinoLink-Tech/data-fabric/issues/927). These changes apply to the experimental profile. |
| Lightweight and client evidence | [#921](https://github.com/RhinoLink-Tech/data-fabric/pull/921) and [#935](https://github.com/RhinoLink-Tech/data-fabric/pull/935) add synthetic Full/Core and equivalent-workload metadata comparisons. Core and SQLite remain experimental and unpublished. A bounded Codex run is documented, but standard-image client acceptance remains open in [#926](https://github.com/RhinoLink-Tech/data-fabric/issues/926). See [#448](https://github.com/RhinoLink-Tech/data-fabric/issues/448) and [#444](https://github.com/RhinoLink-Tech/data-fabric/issues/444). |

The current published profile is single-host `linux/amd64` with MySQL metadata and separate REST/MCP processes. It does not promise HA, failover, production capacity, an SLA, universal connector compatibility or marketplace acceptance. The next release must state the boundary actually tested for its own artifact.

## Gates before any publication

1. Select a version and freeze the exact candidate on master. Reconcile the [Unreleased changelog](../../CHANGELOG.md), versioned installation/upgrade guidance, support catalog, notices and known issues with that SHA. Resolve release blockers and record any accepted risk.
2. Complete exact-candidate CI, including applicable source contracts, public REST/MCP, security, build and recovery checks. Verify the artifact inventory, licenses and provenance under the [release process](../releasing.md).
3. After the approved tag workflow produces a digest-pinned image, run clean-install and public-interface acceptance against that exact image. Verify the downloaded source archive and checksum independently; do not substitute evidence from v2.1.0 or an earlier Preview.
4. Complete the [archive-recovery gate](../releasing.md#gate-archive-based-recovery-for-each-new-release): update the current external helper with the new archive's final checksum, source revision and image digest, then exercise that archive/image in isolated recovery acceptance. Keep the new helper outside the immutable extracted archive and disclose this in the release notes.
5. Verify the final English/Chinese guide links, release notes, asset checksums and support limitations. Confirm any WorkBuddy marketplace submission or client acceptance separately. Do not add claims about broad adoption, model accuracy, paid demand or SLA without corresponding evidence.

## Draft release-note wording

Subject to the final scope and checks: “This candidate fixes Oracle batch pagination for SQL ending in a terminator, improves documented archive recovery, and generates compatible server certificates for new local MCP profiles. Experimental SQLite snapshot tooling also receives safety improvements. The repository prepares a WorkBuddy Expert package; marketplace availability is a separate platform step.” Replace or remove any sentence that does not match the final tagged artifact and actual platform state.
