# Experimental local SQLite profile

[中文](sqlite-first-use-zh.md) · [SQLite prototype](sqlite-metadata-prototype.md) · [#444](https://github.com/RhinoLink-Tech/data-fabric/issues/444)

This is an isolated, **local-only developer evaluation** using the unpublished SQLite/Core image. It exposes the REST API and TLS MCP only on the host's loopback interface, uses short-lived local JWTs, and does not provide public WorkBuddy/OAuth authorization. SQLite is debug-only and is not a supported production or high-availability profile. The Core image includes MySQL, MariaDB, PostgreSQL and Trino, not the full connector catalog.

Requirements: Linux with Docker Compose, Python 3 and OpenSSL. Building locally downloads base images and dependencies; remote CI can validate the image instead. Use an isolated machine and data source. Docker Desktop and other host-network arrangements are not covered by the recorded Linux CI evidence.

From the repository root:

```sh
cd deploy/sqlite
python3 ../../scripts/sqlite/init.py
docker compose --project-name data-fabric-sqlite up --build --detach --wait
curl --fail http://127.0.0.1:8080/health
```

Initialization creates an owner-only `.env` and a localhost certificate in `tls/`; it keeps existing valid values. If the metadata volume already exists while `.env` is missing, it stops rather than silently generating incompatible keys. Preserve and separately protect the original `.env` and credential keyring: losing the keyring makes stored source credentials unreadable. The TLS certificate is self-signed, so clients must explicitly trust `tls/tls.crt`; never bypass certificate verification. Both host ports default to loopback and can be changed through the protected `.env`.

Create a local test JWT for the same identity used by REST and MCP:

```sh
DF_TOKEN="$(python3 ../../scripts/mcp/onboard.py token --directory . --user local-operator --tenant local)"
curl --fail -H "Authorization: Bearer $DF_TOKEN" http://127.0.0.1:8080/api/v1/datasources
```

The token is valid for 15 minutes by default and is not automatically refreshed. Rerun the token command when it expires; do not put it in chat, source control or shared logs. MCP is at `https://localhost:8443/mcp` using the same token. Whether a specific client can trust this certificate and configure the token must be verified in that client. This profile does not implement the public WorkBuddy automatic OAuth flow.

Register an authorized read-only data source through the REST API, then query it through REST or MCP; see [API usage](../api_usage.md) and [MCP tools](../mcp-tools.md). For a database on the Docker host, the profile provides `host.docker.internal`; a database must be reachable from the containers and the supplied account should be limited to the intended tables.

Stop without deleting persistent metadata:

```sh
docker compose --project-name data-fabric-sqlite down
```

Do not add `--volumes` unless intentionally discarding the metadata. See the [prototype backup and restore procedure](sqlite-metadata-prototype.md#experimental-backup-and-restore); store snapshots and key backups separately from the live volume. The remote CI acceptance exercises a synthetic PostgreSQL source, TLS MCP, cross-tenant denial, snapshot restore and restart; it does not establish all database, client, platform or disaster-recovery behavior.

## Synthetic OIDC runtime acceptance

A separate [source-runtime acceptance test](../../cmd/server/sqlite_runtime_oidc_test.go) uses a temporary HTTPS issuer and signed synthetic tokens with debug-mode SQLite and TLS MCP. It checks an authorized query, invalid or missing tokens, cross-tenant denial, and a query after restart. This does not change the local Compose profile, establish a WorkBuddy or Codex login flow, or make SQLite a supported production deployment.

## CI-only resource evidence

A newer [same-workload metadata comparison](equivalent-metadata-comparison.md) holds the image, debug mode, synthetic source fixtures and OIDC checks constant across backends.

The [SQLite candidate workflow](../../.github/workflows/sqlite-metadata-prototype.yml) builds the SQLite/Core, Core/MySQL and full gateway images from the same source revision. Its isolated first-use test records the cached-image Compose readiness duration and Docker statistics for the two SQLite gateway containers after readiness and again after synthetic REST/MCP queries and a denied cross-tenant request. Readiness excludes image download/build, initialization and human setup. On the same runner, a separate disposable Core/MySQL reference profile records its component-level Docker statistics and public smoke outcomes. The workflow artifact retains the image identities, size records and raw logs.

These are sequential, single-run observations, not measured resource ceilings or an application benchmark. Docker memory statistics are not process RSS or peak memory. The reference stack also contains synthetic source databases and a test identity service; do not compare its total directly with only the two SQLite gateway containers. To assess added deployment cost, examine the gateway containers and MySQL metadata service separately from existing business sources and identity services. SQLite uses debug mode and local JWT, while the reference uses release mode and OIDC; the profiles do not establish equivalent security, independent adoption, production capacity or SQLite readiness for release.

### Initial synthetic observation (2026-12-12)

The [isolated workflow run](https://github.com/RhinoLink-Tech/data-fabric/actions/runs/48918235833) tested merge candidate `5a454fe99beff1c19899585b9a6b516773fd28d2`; its [artifact](https://github.com/RhinoLink-Tech/data-fabric/actions/runs/48918235833/artifacts/16593052403) records image IDs, first-use/recovery results and component snapshots. SQLite's cached-image Compose readiness took 11.712 seconds. After the synthetic first query, its API and MCP containers reported 29.28 and 27.97 MiB. The separate Core/MySQL reference snapshot reported 28.28 and 27.43 MiB for its gateway containers and 442.50 MiB for metadata MySQL; its whole synthetic stack, including sources and an identity fixture, reported 976.26 MiB. Docker reported SQLite/Core and Core/MySQL image sizes of 54,309,431 and 56,202,462 bytes; these are not registry download sizes.

The SQLite first-use, tenant-denial, snapshot restore and restart checks and the Core/MySQL public smoke passed. The two profiles have different identity, mode and source topologies, and these memory values are single Docker snapshots at different stages. They indicate a promising direction for single-host evaluation, not equivalent security or a general production saving.

## Back up and restore the Compose volume

From `deploy/sqlite`, create a private host directory and save a consistent online snapshot to a new file. The image must already exist locally; this command does not pull it. Protect the snapshot and separately back up the original `.env` and credential keyring: the snapshot does not contain the keys needed to decrypt source credentials.

```sh
mkdir -m 700 -p "$HOME/data-fabric-backups"
python3 ../../scripts/sqlite/volume_snapshot.py backup "$HOME/data-fabric-backups/metadata.sqlite"
```

The command refuses an existing output. It selects the current Compose metadata path and checks running API/MCP instances for matching paths and volumes; if configuration changed since they started, reconcile it before backup. When services are stopped, the current Compose configuration selects the file. Stop concurrent configuration and service changes during backup. For a non-default project add `--project-name NAME` before `backup`. An optional `--database NAME.sqlite` asserts the expected configured filename; it cannot select a different file. Only files directly inside the metadata volume are supported. If a snapshot operation fails after creating a volume file, inspect the volume before retrying. The command fails closed when a service is paused or restarting: such a container is still live, so its paths and volume cannot be checked reliably. Stop or remove it before backup.

To restore, stop both services and every other process that can access the volume. Use the same original `.env` and keyring, and restore to a new filename; the command does not replace the live database. Verify the restored file in an isolated profile before using it. This example restores within the existing volume, so separately retain the host snapshot:

Docker inspection commands time out after 30 seconds; snapshot helper operations default to 600 seconds each. For large snapshots, pass `--timeout-seconds N` before `backup` or `restore` (1–86400 seconds). A timeout stops the local Docker CLI, but does not prove that a Docker container has stopped; inspect the project and volume before retrying, and retain the original data and keys.

```sh
docker compose --project-name data-fabric-sqlite down
python3 ../../scripts/sqlite/volume_snapshot.py restore "$HOME/data-fabric-backups/metadata.sqlite" --output-name restored.sqlite
# For a subsequent isolated start, set DATA_FABRIC_SQLITE_PATH=/var/lib/data-fabric/restored.sqlite.
```

The script checks every container of the selected Compose project and refuses to restore while any of them can still reach the volume. Only these states are treated as stopped:

| Compose state | Treated as stopped | Why |
| --- | --- | --- |
| `running` | no | holds the volume open |
| `paused` | no | resumes on `docker compose unpause` and then reads or writes the volume |
| `restarting` | no | comes back on its own |
| `exited`, `created`, `dead` | yes | no process inside it can touch the volume until an operator starts it |

It cannot detect other projects or processes using the same volume. A restore alone does not verify the keyring, source connectivity, or disaster recovery. Never delete the original metadata or keys until an isolated restore has been checked.

## Snapshot troubleshooting

The wrapper reports a short operation-specific message and does not print Docker Compose's raw error output, which can contain credentials or configuration. Check details privately; do not paste `.env`, tokens, keys, SQL or raw Docker output into an issue.

- **Docker executable or Compose unavailable:** install Docker and its Compose plugin, and make the Docker executable available in the invoking user's `PATH`.
- **Docker daemon unavailable:** start Docker and verify the current user can access it. A running CLI alone does not prove the daemon is reachable.
- **Required local image missing:** build or load the experimental SQLite image referenced by the profile. Snapshot commands use `--pull never` and do not download it automatically.
- **Configuration could not be read:** privately verify the selected `.env`, required settings and Compose configuration. Avoid sharing the rendered configuration.
- **Snapshot helper or transfer could not complete:** check the configured metadata filename, image and volume permissions. Inspect the selected project and volume before retrying; preserve the original snapshot and keyring. Unknown failures receive a generic message because raw diagnostics may contain secrets.
- **Timeout:** the local Docker command may have stopped while its container continues. Inspect the project and volume before retrying; use `--timeout-seconds` only when a longer transfer is needed.
