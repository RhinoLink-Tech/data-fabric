# WorkBuddy permission workflows and rollback

This candidate aligns the gateway with the three existing Expert prompts. It does not install an Expert, change an account's permissions or enable a new public endpoint on startup. See the [Chinese walkthrough](../integrations/workbuddy/QUICKSTART-zh.md) for examples.

## Identify the components

| Component | Capabilities and limits |
| --- | --- |
| Server at `766e868` (includes #984) | The original gateway has source and query tools. The Expert builder produces 1.0.7. Neither adds a one-time real view. |
| Expert 1.0.9 | Connect and discover, compare sources, try row and column restrictions. Keep the online connector dependency and the published archive. A prompt alone cannot enable a tool. |
| Candidate `/app/main` | Run a regular gateway or a managed tenant. Managed member grants require separate configuration. Running the server alone does not add `permission_view`. |
| Candidate `/app/workbuddy-ingress` | Dedicated private relay for the existing two-account pilot topology. Real views and the synthetic demo can be selected independently. |

This branch contains no data health check workflow. The original 1.0.9 archive has six entries and SHA-256 `e1a0679c9514cfedf83c6eac8b1e21bfa3ed9c305fdf5908d5ffd117d7dbe7dc`. Verify the archive offline before considering a change to the installed Expert. The verifier reads the original publisher metadata in memory and reports only selected fields.

~~~sh
python3 integrations/workbuddy/verify_expert_compatibility.py "$EXPERT_ZIP" --legacy "$LEGACY_ZIP"
python3 -m unittest discover -s integrations/workbuddy -p 'test_packages.py'
go test -count=1 ./cmd/workbuddy-ingress ./internal/mcp ./internal/permissiondemo
~~~

Two distinct earlier 1.0.7 archives exist. The old source template has neither workflow. The archived package with SHA-256 `61e6389f16e0468c99d5c0cf9ad9cfb1052ca18d75d8c65c0b5bd2cb52dd28f3` has a demo-only third prompt. If these users still need that prompt, keep the synthetic service through the transition. With real views alone, the old demo prompt must stop. A version string cannot identify the artifact.

Omit `--legacy` when the older ZIP is unavailable. The reference must match the original digest. For a source build, use the Go toolchain in [go.mod](../go.mod) and the runtime dependencies in the [Dockerfile](../Dockerfile). Build the gateway and both ingress binaries from one checkout. Record the commit, image digest, binary hashes, connector, client and Expert versions separately.

## Configure the private relay

1. Keep the verified public TLS proxy, OAuth discovery and onboarding endpoints in place. Forward exactly `/mcp` to the new process on port 8082 on an unpublished private network. Set `WORKBUDDY_INGRESS_NGINX_IP` to the actual private peer address. Optionally add a distinct private `WORKBUDDY_INGRESS_SMOKE_IP` during testing. The loopback-only `GET /healthz` checks process liveness.
2. Set `MCP_OIDC_ISSUER` and `MCP_OIDC_AUDIENCE` for the same protected resource on both routes. Require the query scope `data-fabric.query`. Normal accounts use the original private `gateway:8082/mcp`. Keep this network isolated.
3. This relay requires a configured pilot even when only real views are selected. Set `DATA_FABRIC_ENTERPRISE_TENANT`, `DATA_FABRIC_ENTERPRISE_SUBJECTS` (exactly two distinct comma-separated subjects without spaces) and `DATA_FABRIC_ENTERPRISE_UPSTREAM` (fixed private HTTPS IP and port, certificate valid for that IP, path `/mcp`). Use an isolated tenant service with its own secrets, metadata and session ownership. Mismatched tenant and subject claims are denied. Upstream errors never route pilot users to the personal gateway.
4. Set the view switch explicitly. A configured demo requires a separately provisioned [synthetic database](../deploy/mcp/permission-demo/README.md). Never supply a DSN in a prompt. A malformed switch or unusable configured demo prevents startup.

| `DATA_FABRIC_WORKBUDDY_PERMISSION_VIEW` | `DATA_FABRIC_WORKBUDDY_DEMO_DSN_FILE` | Relay tools eligible for discovery |
| --- | --- | --- |
| `true` | unset | `permission_view` |
| `true` | configured | `permission_view` and `permission_demo` |
| `false` | configured | `permission_demo` only |
| `false` | unset | neither |
| unset or empty | configured / unset | both / neither, preserving the previous pilot default |

The two subjects select the enterprise destination. They do not restrict the real view to those two accounts. An authenticated personal account needs its own readable source. Manage exposure at the ingress before enabling the switch.

For actual **member grants**, configure `mcp.grant_directory_file` on the managed server only. This requires authenticated read-only Streamable HTTP with OIDC, audit logging and managed table authorization. Restrict the `access_manager` role and `data-fabric.access.manage` scope to the authorized manager. Follow the [directory example](../integrations/workbuddy/QUICKSTART-zh.md#成员授权配置示例). Use `preview_member_access` and, after separate confirmation, `publish_member_access`. Never enable managed table policies globally to test a personal view.

## Test before switching traffic

Use synthetic identities and the [PostgreSQL and MySQL fixture](../examples/permission-view-check/README.md). Check the actual authenticated session, including after reconnecting. The relay checks for `list_data_sources`, `list_tables`, `describe_table` and `execute_sql_query` when listing and when invoking the view. Discovery alone cannot guarantee a particular source or column is readable. Only supported dialects and validated identifiers can be used. The [query builder](../internal/mcp/view_query.go) lists accepted dialect mappings. The two tested engines are representative.

| Combination | Required observation |
| --- | --- |
| 1.0.7 + candidate | Existing connector tools remain available. The old Expert has no real-view workflow. Do not advertise it as upgraded. |
| 1.0.9 + original gateway or relay missing prerequisites | If `permission_view` is absent, explain the missing capability and stop. Never substitute ordinary SQL, sample records or cached rows. |
| 1.0.9 + candidate with real views | Discover one authorized source and table. Preview only the selected readable columns and restrictions. Cancel and verify no data read. Preview again, then confirm in a separate reply. Verify at most five rows and no hidden columns. |
| Scope mismatch, changed grants, expired or consumed preview | Deny stale confirmation. Verify a fresh preview under current permissions. Check the independent user still has the original access. |

The Expert must wait for a separate human reply. The relay checks an identity-bound, single-use preview, revalidates the scope and uses the caller's existing access. A protocol token cannot attest to a human reply. Pending previews are local to the ingress process and expire after ten minutes. Restarting the process or changing replicas can require a new preview. The five-row limit bounds the returned view, not the amount of work performed by the database. A view never tightens the original grant for other sessions.

## Roll back without restoring withdrawn access

1. Stop sending new view requests. Preserve the original deployment manifests, image digests and audit records. If the enterprise route is being removed, disable pilot access and verify that those subjects cannot be provisioned as ordinary accounts.
2. For a view-only rollback set `DATA_FABRIC_WORKBUDDY_PERMISSION_VIEW=false` on **every** relay, recreate the processes and reconnect the client. Unset the demo file as well to remove both tools. Verify the authenticated tool list, rejection of an old preview and absence of a fallback read.
3. For a full rollback, drain the isolated route before restoring the previously verified proxy target and compatible images. Keep the current authorization state. Do not restore an older authorization snapshot to re-enable access. Follow the [recovery checks](../examples/enterprise-row-security/README.md) before reconnecting traffic.
4. Recheck unauthenticated challenges, identity routing, a previously revoked user's new and continued reads, a separate valid user, and audit correlation. Keep traffic stopped if any check fails. Record each result against the tested artifact. Package reproduction, database migration checks and isolated tests do not constitute production release approval.
