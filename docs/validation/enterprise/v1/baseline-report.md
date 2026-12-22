# Enterprise E01 baseline report

2026-12-22 · [#958](https://github.com/RhinoLink-Tech/data-fabric/issues/958) · synthetic fixtures only

## Result and limits

The target matrix contains 10 principals and 39 scenarios. The reference database produced the independently reviewed expected ID sets. Existing authorizer component tests passed for source ownership, table and column grants, and metadata visibility. A separate existing public acceptance smoke ran against actual isolated REST and remote MCP processes, producing 23 passes and one unsupported REST operation.

**None of these results establishes enterprise row-level enforcement.** The public smoke uses the repository's existing three-row reference fixture, not the four E01 orders. It does not run the 39 E01 cases, an actual WorkBuddy client, a real enterprise identity provider, expiring approval or an auditor/export workflow. Those remain planned in #959–#967. This is baseline evidence, not a release, customer, compliance or performance claim.

## Execution profile

| Component | Observed value |
| --- | --- |
| Source archive | `git archive 2ba21d8cd91451979d6b4b1b33b9485a64276fda` from the fetched source repository |
| Go | `go1.26.1 linux/amd64` |
| Gateway image | Local test image `data-fabric-e01:2ba21d8-local`, ID `sha256:237d5c3b48c60ab4112e46e6c011767aab0d32b08064543ae908451d18792618` |
| Gateway construction | Locally rebuilt `cmd/server` and `cmd/replica-ingress` from that archive. Copied both binaries and that commit's SQL translator into local runtime image `sha256:9f273f7a91aeeb50b0e9220c298e26fe1e2abd9999c98871916b0142dfe8842d`. The resulting image is a test artifact, not a published release. |
| Gateway binary SHA-256 | `8ee2abfa9f09a585e76b53499e6543357d428889988e5891d68c091e35878897` |
| SQL translator SHA-256 | `52780d40459d415b0d765ac022f35133e637b3bd0f8b84bfd6f471b5db3c75ff`, also checked against `git show` for the source commit |
| PostgreSQL fixture | `postgres:17-alpine`, local image ID `sha256:266d3c257594e195b309ae9d1805e54c788f1d7b375f56bf6c367aac6c917e7b`, server reported 17.11; driver `github.com/lib/pq v1.12.0` |
| Metadata and second source | `mysql:8.4.13`, local image ID `sha256:a81d043930e51745522bd5c430961cf8286f0a23f0a9a2a6e0108f7ea71b0902` |
| Tooling | Docker Server 29.10.1, Compose 5.8.1. The offline reference used direct container networking. |
| Reference topology | One REST owner, one remote MCP owner, isolated MySQL metadata, synthetic OIDC issuer, one MySQL and one PostgreSQL source. Table policy and audit enabled. See the raw profile for limits. |

The checkout identifier in the [raw smoke records](baseline-smoke.jsonl) is empty because the source archive did not contain Git metadata. The accompanying `working_tree_dirty: false` therefore **cannot be used to claim a clean checkout**. The source SHA is separately tied to the archive, embedded linker value and image label. A later release gate must build from a verifiable checkout and rerun the exact candidate. Local image tags are mutable, so the image IDs above identify this run.

## Actual checks

| Check | Result | What it establishes |
| --- | --- | --- |
| Matrix and expected-answer tests | Passed for 10 principals and 39 specifications | The recorded principal scopes, denial shape and required test references are internally consistent. These are test expectations. |
| Current authorization components | Passed all 10 synthetic principals using the actual source and table/column authorizer | The selected source/tenant pair and configured allowlists enforce the tested resolved table and column references. The test does not parse SQL, contact a database or filter rows. |
| PostgreSQL answer calculation | Passed on PostgreSQL 17.11. A/east E01,E02, A/south S01, B/east B01, application E01,E02, A reviewer E01,E02,S01 | The four rows and expected sets are correct for the explicitly supplied oracle predicates. The transaction rolled back and checked table removal. The privileged test connection is not a row-security test. |
| Existing public gateway smoke | 23 pass, 1 unsupported. REST 11 pass, 1 unsupported; remote MCP 12 pass | On the public smoke's own fixture, the exercised baseline includes source discovery, parameters, session expiry, authentication, cross-tenant source access, column denial, query deadlines, logical-query metrics, audit/policy recovery and concurrent-data pagination observations. REST schema search is unsupported because there is no policy-filtered public REST schema-search endpoint. Detailed cases are in the raw records. |
| Existing Go suites | Five packages passed inside an isolated test container, with 420 top-level tests passed and 10 skipped | Security 72, auditlog 16, service 162, MCP 121, controller 49. The 10 skipped cases require separately provisioned live database or TLS inputs. No skip is counted as a pass for its live environment. |

The initial native WSL run was stopped after local TCP calls reported `no route to host` and associated OIDC tests failed. Recompiling with CGO and running the test binaries inside an isolated container allowed those loopback-dependent tests to complete. An initial CGO-disabled attempt could not run SQLite-backed tests and was superseded. Results above refer to the subsequent CGO-enabled run. No claim is made for the interrupted runs.

The stock smoke runs 12 case IDs over two transports, including a deliberate REST unsupported outcome. Its results do not show that E01's row restrictions are implemented. In the pagination cases the test observed source changes moving OFFSET-based pages, consistent with the documented lack of a general cross-page snapshot.

## Reproduction and outstanding evidence

Use [README.md](README.md) to rerun the matrix and database oracle. For a separate real gateway smoke, build or select an explicitly identified local gateway image, record the image and source provenance, and use the repository's disposable reference stack. For example:

```sh
go run ./scripts/validation/enterprise/cmd/smoke \
  -image <gateway-image> \
  -mysql-image <cached-mysql-image> \
  -postgres-image <cached-postgres-image> \
  -direct-container-networking
```

The three image arguments must be supplied by the operator. The command starts only its own temporary Compose project and deletes it on exit. The run above ended with no containers or named volumes carrying its project label.

Before the phase can be reviewed as complete, a maintainer must review [the proposed decision](architecture-decision.md), the expected matrix and the effect of same-table source credentials. The later phase gates require independently provisioned identities, execution-enforced row scope, real REST/MCP/WorkBuddy replays against the four-row fixture, revocation and audit/export evidence. The unavailable canonical PostgreSQL image could not be fetched during this run. The local 17.11 image is recorded separately and does not establish that a registry digest resolves to the same content.
