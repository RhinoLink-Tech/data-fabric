# Try a permitted query and a denied query

[简体中文](DEMO-zh.md) · [SQLite/Core setup](../../docs/performance/sqlite-first-use.md) · [Interactive client follow-up](https://github.com/RhinoLink-Tech/data-fabric/issues/926)

From the root of a trusted checkout on Linux, run the following command. It builds the experimental gateway locally. The first build needs access to container registries and package repositories and can take several minutes.

```sh
python3 scripts/sqlite/demo.py
```

Use Python 3.10+, OpenSSL, a local Docker Engine with a working `/var/run/docker.sock` and Docker Compose 2.24.4 or later. Run as a user with Docker access. The script ignores remote Docker contexts and deployment settings. No cloud sign-in, model, external identity provider or pre-existing database is required.

## What to look for

One temporary PostgreSQL source, one read-only database login and one query are used throughout.

```sql
SELECT id, status FROM public.df_runtime_orders ORDER BY id
```

| Who | What the demo verifies |
| --- | --- |
| Alice, team A | Registers the source and reads three rows through REST and TLS MCP. The statuses are new, shipped and new. |
| Bob, team B | Requests the same source and query. Both interfaces deny access. |
| Anonymous caller | MCP initialization requires authentication. |

The demo calls the actual gateway with a scripted client and synthetic orders. SQLite holds gateway metadata. An isolated Docker network connects the services without published ports. This tests tenant isolation. The [separate permissions example](https://github.com/RhinoLink-Tech/data-fabric/issues/975) covers row filters, column policies and revocation. An independent user still needs to verify the interactive client experience.

## Repeat or troubleshoot

- Add `--restart` to restart both gateway processes and repeat the checks with the same stored source. A separate invocation starts from scratch.
- To skip the build, supply `--image your-local-sqlite-image:tag` with a trusted local image built from [Dockerfile.sqlite](../../Dockerfile.sqlite). The ordinary release image uses a different profile.
- If startup fails, check `docker info`, `docker compose version`, `openssl version` and access to the image registry. To isolate build issues run `docker build -f Dockerfile.sqlite -t data-fabric:demo-sqlite .` from the repository root. Use the image option to retry.
- A transport error, an unexpected row or a missing denial fails the check. Only a final `PASS` confirms that every requested check and cleanup succeeded.
- Normal exit, a failed check and Ctrl+C trigger cleanup of this run's containers, network, volume and temporary keys. Images and build caches remain for reuse. If Docker stops unexpectedly, inspect only the unique `df-first-…` project printed at startup after restarting Docker. Never share environment files, keys, tokens or raw logs.

For a persistent experiment with a real MCP client, follow the [local client instructions](../../docs/performance/sqlite-first-use.md). For the supported release path see the [stable install guide](../../docs/releases/v2.1.0-install.md).
