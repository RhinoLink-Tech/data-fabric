# Local MCP origin behind a tunnel

This profile runs the existing remote MCP stack on one machine with a seeded
PostgreSQL source. It persists the metadata and sample database in named Docker
volumes and binds both gateway ports to loopback. It requires a real OIDC
provider and a separately managed tunnel; it does not provide either service.
The machine, Docker engine, tunnel connector and identity provider must all be
running when a remote client connects. It is a single-machine demonstration,
not a high-availability deployment.

## Prerequisites

- Follow [the MCP deployment guide](../mcp-deployment.md) to initialize the
  private `.env`, credential keyring, local management secret and TLS files.
  Keep them stable across restarts and back them up securely; losing the vault
  key can make stored source credentials unreadable.
- Configure a real OIDC provider that issues signed JWT access tokens with the
  configured issuer, audience and query scope. For source management, grant
  only authorized operators the `data-fabric.sources.manage` scope and the
  corresponding Data Fabric resource permissions. The reference test issuer
  and its temporary tokens are not a persistent identity service.
- Confirm the client can obtain and renew its access token. A token pasted into
  a static client configuration expires according to its issuer; restarting
  Data Fabric does not renew it. Check the client and provider's supported
  renewal flow before relying on unattended access.
- Install Docker Compose 2.24 or newer. Keep the tunnel connector on the same
  host/network namespace as the loopback listener. If the connector is in a
  separate container or on Windows while the gateway runs in WSL, loopback may
  refer to a different network namespace; explicitly configure and verify
  reachability without exposing the gateway to the public network.

## Start

From `deploy/mcp` after configuring the prerequisites:

```sh
docker compose -p data-fabric-demo \
  -f docker-compose.yml -f docker-compose.postgres.yml \
  -f docker-compose.tunnel.yml up -d --build
```

The API binds to `127.0.0.1:${API_PORT}` (default 8080), and MCP to
`127.0.0.1:${MCP_HTTPS_PORT}` (default 8443). Choose unused fixed ports in
`.env`. The PostgreSQL example currently uses an unpinned `postgres:18` tag;
pin and validate a digest when reproducibility is required. The metadata
database remains MySQL; both databases and the API are private to the host.

Register the sample source and configure policy as described in the
[PostgreSQL section](../mcp-deployment.md#postgresql-sample-source-variant).
Use a stable subject and tenant shared between the appropriate management and
MCP identities. Check the local origin before connecting a tunnel, including
an authorized query and a denied unauthorized request.

Configure the tunnel to forward the public MCP hostname to the local HTTPS
origin and preserve certificate verification: use a certificate trusted by the
connector and an origin name matching its certificate. The generated local
certificate and the public tunnel hostname are distinct; configure the
connector's origin server name and CA accordingly. Never disable origin
certificate verification as a shortcut. The public path must reach `/mcp`.
Test the public endpoint with a valid token and confirm an unauthenticated
request is rejected. Store tunnel and identity credentials outside the repo.

For Streamable HTTP, configure every reverse proxy and tunnel in the public
path to preserve an idle `/mcp` event stream: disable request/response
buffering for that route and set upstream read/send deadlines to at least 15
minutes. Keep this exception scoped to `/mcp`; do not weaken timeout or route
policy for identity, management, or unrelated endpoints. If the client reports
an `unexpected EOF` or a public `520` after an otherwise successful OAuth
login, inspect the proxy and tunnel timeout before replacing credentials.

## Restart and recovery

Services use `restart: unless-stopped`; Docker and the tunnel connector must
also start after host reboot. To restart after checking that they are available:

```sh
docker compose -p data-fabric-demo \
  -f docker-compose.yml -f docker-compose.postgres.yml \
  -f docker-compose.tunnel.yml up -d
```

Recheck container health, OIDC token validity, tunnel routing, a query and the
intended management permissions. `docker compose down -v` deletes the named
database volumes: do not use it for a deployment whose data must survive.
For encrypted backups and recovery of metadata and key material, follow the
[backup and recovery runbook](mcp-profile-backup-recovery.md). Test restores
separately before depending on the demonstration.

### Windows Docker Desktop host-reboot recovery

Use this path when the Data Fabric stack runs in Docker Desktop on Windows and
a remote MCP client reports a tunnel error, cannot reach the login page, or
asks to reconnect after the host restarts. Run these commands in **Windows
PowerShell**, rather than an unrelated WSL distribution whose Docker Desktop
integration may be disabled. They are status/start checks only: they do not
print credentials, rebuild images, delete volumes, or send a query.

First make sure that the Docker engine is actually running. A stopped engine
can leave a separately started tunnel process present while its gateway and
proxy are unavailable.

```powershell
docker desktop status
docker desktop start                 # only when status is not "running"

$deadline = (Get-Date).AddMinutes(2)
do {
  Start-Sleep -Seconds 2
  $status = docker desktop status 2>&1 | Out-String
} until ($status -match 'Status\s+running' -or (Get-Date) -ge $deadline)

if ($status -notmatch 'Status\s+running') {
  throw 'Docker Desktop did not become ready within two minutes. Inspect Docker Desktop before continuing.'
}

docker version                       # must show both Client and Server
```

If the `docker desktop` subcommand is not installed, start the existing Docker
Desktop application normally, wait until its engine reports ready, and then
run `docker version`. Do not install a second Docker engine or enable a broad
WSL integration merely to work around this check.

Next, operate only the selected Data Fabric Compose project and the exact
overlay files used for that deployment. The example below is the synthetic
profile from this document; replace the project name and file list as a unit
for another profile. Do **not** copy commands for another local project and do
not substitute `down -v`. Run the example from the Data Fabric checkout root.

```powershell
docker compose -p data-fabric-demo `
  -f deploy/mcp/docker-compose.yml `
  -f deploy/mcp/docker-compose.postgres.yml `
  -f deploy/mcp/docker-compose.tunnel.yml ps

docker compose -p data-fabric-demo `
  -f deploy/mcp/docker-compose.yml `
  -f deploy/mcp/docker-compose.postgres.yml `
  -f deploy/mcp/docker-compose.tunnel.yml up -d
```

Wait for the selected gateway, proxy (when used), metadata database and tunnel
connector to become healthy or running. Then check the public MCP route before
opening the client authorization flow. Substitute your public MCP origin; an
unauthenticated `401` plus a `www-authenticate` header is the expected healthy
result, not a failure. A tunnel error, `502`, `503`, timeout, or missing
challenge means the deployment still needs operator diagnosis.

```powershell
$publicMcpEndpoint = 'https://mcp.example.com/mcp'
curl.exe -sS -D - -o NUL --max-time 15 $publicMcpEndpoint
```

Only after this check succeeds, return to WorkBuddy, Codex, or another MCP
client and use its **Reconnect** action. A reboot or expired access token can
still require the user to sign in again; the gateway cannot safely renew a
client-owned OAuth session. Do not paste access tokens, source passwords, or
connection strings into a chat, browser URL, issue, or diagnostic output.
