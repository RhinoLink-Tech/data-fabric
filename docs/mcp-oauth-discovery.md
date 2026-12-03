# MCP OAuth protected resource discovery (opt-in)

Set DATA_FABRIC_MCP_OAUTH_RESOURCE to the exact external HTTPS MCP URL ending
in /mcp and set the OIDC audience to that same URL. The configured OIDC issuer
is advertised unchanged; it must be the verified issuer for access tokens.
A configuration mismatch fails startup. When omitted, existing behavior remains
unchanged. The server does not infer public URLs from request headers.

The server exposes RFC 9728 protected-resource metadata at
/.well-known/oauth-protected-resource/mcp and a root fallback. A 401 from /mcp
includes its path-specific resource_metadata challenge. A reverse proxy must
forward both metadata paths and /mcp, preserve the configured Host, and
terminate HTTPS. The restricted tunnel bridge also permits these metadata paths.

This only implements resource-server discovery; it does not implement dynamic
client registration, authorization endpoints, token issuance or refresh. Those
must come from the configured authorization server. For WorkBuddy cloud OAuth,
follow the official connector requirements, including platform registration,
callback allowlisting, PKCE and token refresh. The authorization server must
issue access tokens whose audience matches the exact configured resource URI;
verify resource indicator support end to end. This setting does not grant source
management permission, create user accounts or make an identity provider safe
to expose publicly.

## Native Codex client with browser OAuth

For a desktop client such as Codex, prefer a dedicated **public native OAuth
client** over copying a bearer token into a shell or configuration file. This is
an identity-provider operation; Data Fabric remains the protected resource and
does not create OAuth clients by itself.

Configure the identity-provider client with all of the following controls:

- Authorization Code flow enabled; direct/password grants and service accounts
  disabled.
- Public client with PKCE required using `S256`; there is no client secret to
  distribute or store in a Skill, connector package, repository, or chat.
- A loopback-native callback only. For providers such as Keycloak that require
  a pattern to allow a dynamically selected local port, restrict it to
  `http://127.0.0.1/*`. Do not add public HTTPS URLs, wildcard hosts, custom
  schemes, or another application's callbacks to this client.
- An access-token audience exactly matching the deployment's configured MCP
  audience. Map the deployment's tenant and authorization claims as well. For
  a query-only first connection, grant `data-fabric.query`; grant
  `data-fabric.sources.manage` only to a client, role, or audience explicitly
  permitted to start data-source management workflows.
- If the client requests refresh tokens, allow its controlled
  `offline_access` scope. Otherwise it must send the user back through browser
  OAuth when the session expires. Do not work around `invalid_scope` by
  embedding a long-lived bearer token.

The provider and gateway must agree on issuer, audience, required scopes,
tenant mapping, and source-level grants. The client ID is public metadata; all
other credentials remain outside the repository. Existing deployments that use
a deliberate legacy-audience transition must follow the transition rules above
rather than adding an unrestricted audience mapper.

With a supported Codex CLI, register the native client and complete its local
browser flow:

```sh
codex mcp add data-fabric \
  --url https://data-fabric.example.com/mcp \
  --oauth-client-id data-fabric-native-client

# Request the least privilege needed for the first read-only connection.
codex mcp login data-fabric \
  --scopes 'profile,data-fabric.query,email,offline_access'

codex mcp get data-fabric
```

Use the CLI registration rather than copying an authorization URL, callback
code, or token into `config.toml`. The checked-in
[`codex-oauth.config.toml`](../examples/mcp-clients/codex-oauth.config.toml)
shows only the stable, non-secret shape. When the protected-resource metadata
is available, let Codex discover it from the `401` challenge; do not also pass
an explicit `--oauth-resource` value, which can cause a duplicate resource
parameter in clients that already perform discovery.

Verify the connection in a fresh Codex session by listing the permitted source
types or supported SQL dialects, then run a small read-only query against a
synthetic or otherwise approved source. Confirm that a caller without the
query scope, with the wrong audience, or from another tenant is denied. Do not
use a production source just to validate OAuth.

### Native-client troubleshooting

| Symptom | Check |
| --- | --- |
| `invalid_scope` during refresh | The native client must be allowed to request every scope in the authorization request, including `offline_access` when refresh is enabled. Re-authorize after correcting the client; never paste a replacement token into the package. |
| `Auth required` after a successful browser callback | Compare the issued access token's issuer, configured MCP audience, `data-fabric.query` scope, tenant claim, and source grant with the gateway configuration. |
| Intermittent `GET /mcp` event-stream `520` | Treat this as a proxy/tunnel reliability defect even when an individual tool retries successfully. Verify the reverse proxy forwards Streamable HTTP's session/event traffic before advertising a seamless desktop-client experience. |

See [the Skill guide](agent-skill.md#codex) for installing the client-neutral
workflow after the MCP connection is working.


The optional WorkBuddy identity proxy template forwards exactly the two
protected-resource metadata paths to the gateway, preserving its fixed public
Host. It does not enable discovery: an unconfigured gateway still returns 404
for metadata paths. The proxy continues to deny unrelated paths, including the
management API. The preview.2 source includes the gateway discovery feature;
an operator must still opt in and configure the proxy and issuer consistently.

Before enabling discovery, verify that existing clients receive tokens with the
configured resource audience. Changing the gateway's accepted audience to the
resource URL can break existing WorkBuddy clients whose tokens use a different
audience. Coordinate the identity-provider audience mapping and compatibility
checks before rollout; preserve the existing default when not explicitly enabled.
Discovery alone does not create clients, register callbacks, or issue tokens.

### Optional legacy-audience transition

For an explicitly planned transition, set `MCP_OIDC_AUDIENCE` and
`DATA_FABRIC_MCP_OAUTH_RESOURCE` to the same canonical HTTPS `/mcp` resource,
and set `MCP_OIDC_LEGACY_AUDIENCE` to one distinct existing audience. The
gateway accepts an access token containing either exact audience, while still
requiring the configured issuer, signature, expiry, scopes and source/tenant
authorization. The legacy setting is empty by default and requires OIDC with
resource discovery. It is a compatibility exception, not a resource-bound
token: any trusted issuer token for the legacy audience that meets the same
scope and authorization checks is accepted. Choose a legacy audience dedicated
to this gateway; do not enable this when that audience is shared with other
services or its token issuance and scopes are not understood.

Configure the identity provider to issue tokens with the resource audience for
new clients, verify both clients' issuance and refresh behavior in isolation,
and inventory existing clients before changing a live service. Discovery and
the dual-audience setting do not add an authorization server, client
registration, audience mapping, or refresh support. Remove the legacy setting
after clients migrate and verify revocation and denied access again. Existing
installations remain unchanged unless the operator explicitly configures it.

## Standard Compose profile

In `deploy/mcp/.env`, optionally set `DATA_FABRIC_MCP_OAUTH_RESOURCE` to the
exact external HTTPS URL ending in `/mcp`, and set `MCP_OIDC_AUDIENCE` to the
same value. Leave the resource blank to keep discovery disabled. Run
`python3 scripts/mcp/onboard.py doctor` to check the URL and audience, then
recreate the MCP container through your normal deployment process. The doctor
checks configuration, not issuer token behavior or external proxy routing.
Docker Compose environment variables exported in the shell take precedence over
`.env` when running Compose directly; verify the effective MCP configuration
without exposing secrets before restarting the container.
Verify both public metadata paths, the 401 challenge, token audience, callback
and refresh using an authorized client before claiming a working connection.
The authorization server must support the chosen client onboarding method.
Changing the audience can invalidate existing WorkBuddy tokens; do not change a
live deployment until the identity provider and all affected clients are ready.

## Check the public proxy

From a host that should reach the deployment, use the exact public resource and
configured issuer (replace the example values):

```sh
python3 scripts/mcp/oauth_probe.py \
  --resource https://fabric.example.com/mcp \
  --issuer https://identity.example.com/realms/team
```

This optional, unauthenticated HTTPS check compares both public metadata paths
with the resource and issuer, and checks that `/mcp` returns a 401 Bearer
challenge pointing to the path-specific metadata. A 404 may indicate a missing
gateway or reverse-proxy route; network or TLS errors require a reachable host
and a trusted certificate. Redirects are not followed. The check sends no
token or source credentials and does not test login, token issuance, refresh,
permissions or actual client use. Use the configured issuer exactly.
