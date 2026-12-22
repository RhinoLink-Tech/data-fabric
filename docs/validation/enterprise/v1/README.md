# Enterprise authorization acceptance reference, v1

Status: **proposed for review**. Tracking issue: [#958](https://github.com/RhinoLink-Tech/data-fabric/issues/958). This is the first phase of [#957](https://github.com/RhinoLink-Tech/data-fabric/issues/957). It defines test data and expected behavior. It does not add row-level security or change the production gateway.

## What this reference covers

The proposed profile uses one isolated PostgreSQL source per tenant. The two sources point to a single physical orders table containing both tenants. A person's authenticated tenant and user identity determines the eligible source and table/column grants. A separate, not-yet-implemented execution boundary must enforce the approved row scope. An AI application receives its own principal. Matrix source names are logical aliases, not gateway UUIDs or credentials. An integration harness must record the actual source mappings it creates.

The four synthetic orders are E01 and E02 for A/east, S01 for A/south, and B01 for B/east. The shared region value tests tenant isolation. No customer information, credentials, or real identifiers are used.

| Principal | Expected rows | Readable columns | Discoverable columns |
| --- | --- | --- | --- |
| A/east member | E01, E02 | order_id, status | order_id, status |
| A/south member | S01 | order_id, status | order_id, status |
| B/east member | B01 | order_id, status | order_id, status |
| A/east application | E01, E02 | order_id | order_id |
| A reviewer with explicit grant | E01, E02, S01 | order_id, status, amount | order_id, status, amount |
| A read-only member | E01, E02 | order_id, status | none |
| A metadata-only member | none | none | order_id |
| A approver, auditor and unassigned principal | none | none | none |

The group/role names in this table describe a desired enterprise profile. They do not assert that the current code implements membership, approvals, or an auditor role. The SQL oracle uses a trusted test predicate to calculate the answers. **The oracle is not an authorization mechanism.**

[The machine-readable matrix](matrix.json) has 10 principals and 39 scenarios across REST, remote MCP, WorkBuddy, and management. It records requested action, expected business decision, ordered row IDs, output columns, total or scalar expectation where applicable, audit expectation, owner issue, and cleanup. A denial has no rows, columns, or count. Empty permitted results are a distinct success. Each scenario is explicitly marked `not_run` for E01 end-to-end execution. Existing component and public-smoke evidence is recorded separately.

The [proposed boundary decision](architecture-decision.md) maps each entry and current enforcement layer. The [baseline report](baseline-report.md) records what actually ran and what remains unverified.

## Reproduce the local checks

Use Go 1.26.1 and Linux Docker. Commands below run from the repository root. The unit tests check fixture consistency and the current source/table/column authorizer with resolved references. They do not parse SQL or exercise REST or MCP.

```sh
go test -count=1 -run '^TestEnterpriseMatrix' ./internal/security ./scripts/validation/enterprise
bash scripts/validation/enterprise/run-postgres.sh
```

The second command compiles a static test binary and starts PostgreSQL in a disposable container with `--network none`, no published ports, and a memory-backed data directory. The locally recorded PostgreSQL image and fallback registry reference are in `matrix.json`. If the fallback resolves to a different image ID, the script stops and requires a separately recorded profile. SQL is executed by the container's test-only local superuser. The data is created and rolled back in a transaction, and the test checks the table is gone. The trap removes this command's own container and temporary binary.

The database reference checks the data and row-set oracle only. It does not validate TLS, gateway identity, policy publication, row security, current REST/MCP behavior, or a real WorkBuddy client. The exact source version, image, test output and limits are listed in the report. To establish those other results, run a separately approved candidate profile and record pass, fail or not run for each transport and case.

## Next review

Review the trust boundary, expected rows and columns, metadata versus read permissions, protected row-scope mechanism and in-flight revocation semantics before implementing dependent issues. A passed authorizer unit test, a successful SQL query or a visual demo is insufficient to close the enterprise end-to-end gates.
