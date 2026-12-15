# Experimental SQLite: Codex client observation

[中文](sqlite-codex-acceptance-zh.md) · [First-use profile](sqlite-first-use.md) · [Tracking issue #926](https://github.com/RhinoLink-Tech/data-fabric/issues/926)

On 2026-12-14, a maintainer exercised the experimental SQLite profile with synthetic orders and a real Windows Codex CLI. This was not an independent human installation or an evaluation of the Agent Skill. SQLite remains experimental and unpublished.

## Environment

The gateway source was `b9d130184e119f560b226d46b1cb72a78ec9ba6b`, built with Go 1.26.1 and the SQLite/Core tags. The local Docker image `sha256:097a23bc0e45e967bef4d1984fe3ae2212381dc50c9d7ea241ade8ee0d7ec477` combined that binary with an already-cached Data Fabric Alpine runtime and SQLGlot 30.23.0. It was **not** the standard `Dockerfile.sqlite` image or a released artifact; its size and timings are not deployment-footprint evidence.

The client was Codex CLI 0.177.4 on Windows 11 Pro 10.0.26100. Docker 29.10.1 and Compose 5.8.1 ran in Ubuntu 26.04.1 LTS on WSL. A disposable PostgreSQL source contained three synthetic orders and a read-only account. The client's existing configuration was ignored, and the test certificate was explicitly trusted through `CODEX_CA_CERTIFICATE`. TLS verification remained enabled. Because WSL could not use its ordinary `127.0.0.1` route, this test used a local-only WSL loopback alias and a temporary Windows loopback byte relay; this was an environment-specific adaptation, not a recommended public deployment.

## Results and limits

The older generated self-signed certificate had `CA:TRUE`; Codex rejected its TLS handshake even when it was configured as trusted. A separate test CA and server certificate succeeded, as did a self-signed `CA:FALSE` server certificate. The initializer now generates the latter for new profiles and preserves existing pairs.

Before a full profile restart, Codex queried the source as `alice` in `team-a` and received three rows; `bob` in `team-b` received an access-denied response. A later Codex query succeeded after restarting MCP. The first Codex invocation took 149.7 seconds, including upstream model WebSocket retries and HTTP fallback. This is not gateway query latency. The separate synthetic Compose startup, source setup and first REST query took 14.7 seconds after the custom image was built; this excludes image build, client setup and human work.

After recreating both API and MCP containers with the original metadata volume and keyring, a direct MCP protocol check verified the authorized rows and cross-tenant denial with the new certificate and hostname verification. Missing and invalid credentials returned HTTP 401. A Codex attempt after the full restart spent about 25 minutes in upstream model retries; its 15-minute test token expired, so it received an authentication error instead of reaching the intended tenant check. Subsequent Codex invocations with fresh tokens returned the three authorized rows and denied the other tenant after the full restart, taking 145.7 and 147.0 seconds respectively, including upstream model retries.

Use the [first-use guide](sqlite-first-use.md) for configuration. If a token expires, mint another and start a new Codex session with the updated environment. If TLS fails, check the endpoint hostname and the exact trusted certificate; older certificates are preserved and may require a planned rotation. If services are unavailable, inspect the selected Compose project's health and local network route. Keep TLS verification enabled and do not share tokens, private keys or raw configuration.

The 2026-12-14 observation covers one client version, one locally assembled image and one synthetic source. It does not establish WorkBuddy compatibility, an independently operated first-use experience, general Windows/WSL support, all client versions or a production release decision. #926 remains open for the remaining independent-client evidence.


## Automated standard-image client check

The [SQLite image workflow](../../.github/workflows/sqlite-metadata-prototype.yml) also builds the repository's standard experimental `Dockerfile.sqlite` image on a clean Linux runner and exercises the documented Compose profile against a synthetic PostgreSQL source. For isolation, Docker assigns loopback ports that the test rediscovers after restarts. It installs pinned Codex CLI 0.177.4 and uses its app-server API as a real programmatic MCP client, with verified local TLS and separately minted short-lived identities. The check compares all three ordered synthetic rows for the allowed identity and the source-denial result for another tenant, then repeats both after snapshot restore with the original key material. Earlier MCP checks share the default per-peer rate bucket, so the workflow allows ten seconds for its burst to refill before each Codex check; this is test pacing, not an installation-time measurement.

A successful workflow's `experimental-sqlite-image` artifact records the candidate source revision, image identity, OS, Docker, Compose, Node and client versions, and the Compose acceptance log. Check the actual run and outcome before citing the evidence. The probe does not call a model, exercise a Skill, or measure an independent human installation; it does not establish WorkBuddy compatibility or production readiness. SQLite remains experimental, and [#926](https://github.com/RhinoLink-Tech/data-fabric/issues/926) stays open for the remaining normal interactive-client evidence.
