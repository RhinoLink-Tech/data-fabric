# WorkBuddy marketplace submission package

This package prepares a self-hosted Data Fabric MCP connector and a separate marketplace Skill. It is a submission candidate: publication, WorkBuddy platform acceptance, and the end-to-end client flow have not been verified by building these archives. The shared Codex skill remains the source of truth.

## Build

From the repository root, with Python 3:

```sh
python3 integrations/workbuddy/build_packages.py /tmp/data-fabric-workbuddy
python3 -m unittest discover -s integrations/workbuddy -p 'test_*.py'
```

The default package keeps the HTTPS-prefixed host/path template that previously passed WorkBuddy package parsing. To prepare an alternative matching the current official variable-plus-path example, run `python3 integrations/workbuddy/build_packages.py /tmp/data-fabric-workbuddy-base --url-mode base-url`. Its form accepts an HTTPS service root with an optional port, without `/mcp` or a trailing slash. This alternative has not been parsed or accepted by the WorkBuddy platform; test it there before selecting it for release. The form does not itself enforce those formatting requirements.

The output directory contains `data-fabric-workbuddy-connector.zip` (configuration, icon and an embedded Skill) and `data-fabric-workbuddy-skill.zip` (a standalone Skill plus the product icon asset). The standalone archive places `SKILL.md`, `LICENSE.txt`, and `references/` at its root because WorkBuddy's Skill uploader rejects a nested Skill directory. The generator copies the shared `skills/data-fabric-query` and adds the WorkBuddy marketplace metadata only to the packaged copy. It includes the references and license; it does not package real credentials.

### Connector-first marketplace experience

The MCP connector is the product's canonical install surface: installing and
connecting it makes the embedded Skill available with actual Data Fabric tools.
A standalone Skill is useful for search and discovery, but cannot install or
configure a connector by itself. Its first-use text therefore tells users to
install or reconnect **Data Fabric Self-hosted** before asking a data question.

For a guided first-use entry point, build a separate WorkBuddy Expert package:

```sh
python3 integrations/workbuddy/build_expert_package.py /tmp/data-fabric-workbuddy-expert \
  --publisher-email your-publisher-contact@example.com
```

The Expert archive defaults to the published online connector
`data-connection-analysis` in `dependencies.connectors`. It directs each user
to authorize their own account for the RhinoLink-operated online service; the
connector identity is not a shared user login. Only report sources actually
returned for the current user, including any intentionally published read-only
samples. WorkBuddy's native connector card still requires the user to approve
connection and authorization; a standalone Skill cannot install a connector.

For a separately published self-hosted Expert, pass
`--connector-source data-fabric-selfhost` and verify that connector is available
on the target WorkBuddy platform. Other already-listed sources may be supplied
explicitly. Building a ZIP does not update a marketplace listing. The email is
supplied at build time rather than hardcoded in the repository.

For a Chinese first-use walkthrough, see [Quick Start](QUICKSTART-zh.md).

## Expert 1.0.9 compatibility

Run these offline checks from the repository root. Use the original hosted Expert ZIP
as the reference. Add `--legacy /path/to/earlier-expert.zip` to compare a prior build.

~~~sh
python3 -m unittest discover -s integrations/workbuddy -p 'test_*.py'
python3 integrations/workbuddy/verify_expert_compatibility.py /path/to/original-expert-1.0.9.zip
~~~

The verifier checks the pinned reference digest, rebuilds in memory using the
original publisher field, and compares every byte. The tests check packaged
instructions for both hosted and self-hosted connectors. These offline checks
cannot establish which tools a user sees or how a real client responds.

| Expert and current connection | Expected behavior to check in a fresh WorkBuddy session |
| --- | --- |
| Earlier 1.0.7 template at `766e868`, even with an updated gateway | The template lacks the real permission preview workflow. Use 1.0.9 before testing this entry. |
| Archived 1.0.7 with a demo prompt | It requires `permission_demo`. If the relay only offers real views, the old prompt must stop. A matching version label alone cannot identify the ZIP. |
| 1.0.9 without `permission_view`, even if SQL or simulation is available | Select the third prompt. The Expert should explain the missing capability and stop without fetching rows, running SQL or switching to simulated data. |
| 1.0.9 with `permission_view` | Check the source, projection and row restriction before any read. Cancel one preview and verify `state=ended`. Prepare again and confirm in a separate turn. Only `state=completed` permits displaying up to five rows. |
| Expired, rejected or disconnected session | Stop without an automatic retry. Start a new preview before any further confirmation. |

Use an isolated account and synthetic records for acceptance. Keep client,
package and gateway versions with redacted tool names and outcomes. Check
cancellation, fresh confirmation and unchanged underlying permissions separately.

## Connection and authentication

The connector uses Streamable HTTP and the WorkBuddy user-supplied credential form. Each user provides their deployment host, optional port and MCP path without the `https://` prefix (for example, `data-fabric.example.com/mcp`) and an identity-provider-issued MCP access token. The connector adds the HTTPS scheme. Use a certificate the client trusts, and ensure the client can reach the server. The token must satisfy the gateway's configured issuer, audience and scope; replace it in the connector when expired. The management REST API JWT is a different credential. See [MCP deployment](../../docs/mcp-deployment.md) and [client setup](../../docs/agent-skill-zh.md).

The package uses `auth_mode: token`; this is a manually supplied OIDC access token, not an automated OAuth flow or a long-lived Data Fabric API key. WorkBuddy handles the credential according to its credential management behavior. A tenant's own policies govern where its service and identity provider run. Never include tokens, keys, or production data in a package or screenshot.

### Recovery when an advertised tool is unavailable in a conversation

This is a narrow, temporary client workaround, not a root-cause or
long-term-compatibility claim. In an isolated synthetic run with WorkBuddy
Desktop 5.11.3, one Data Fabric tool completed, then the same conversation
reported a different advertised tool as unavailable. Gateway audit showed that
WorkBuddy successfully refreshed `tools/list` but did not dispatch that tool
call. In a new conversation, the same tool completed as the first Data Fabric
call.

When that happens:

1. Do not present a remembered or model-generated source list, schema, SQL
   translation, or query result as Data Fabric output.
2. Do not paste an access token, database credential, or browser-flow link
   into the conversation, and do not mutate a source to troubleshoot it.
3. Start a new WorkBuddy task and make the original **read-only** operation
   the first Data Fabric request.
4. If the fresh task also cannot dispatch it, use the normal connection
   recovery path: check token expiry, connector authorization, HTTPS trust,
   network reachability, and the deployed tool list; record client, gateway,
   and connector versions for the operator.

This does not refresh a token, replace OAuth, or establish successful
multi-tool conversations, browser onboarding, or management mutations. The
sanitized reproduction and audit correlation are tracked in
[#822](https://github.com/RhinoLink-Tech/data-fabric/issues/822).

The connector uses bilingual name and examples, so `minWorkbuddyVersion` is 4.24.0. The self-hosted connector uses `source: data-fabric-selfhost`, separate from the hosted OAuth connector. Verify source availability on the platform. The matching MCP server key is generated together with the source. The standalone and embedded Skill marketplace metadata is defined once in [`skill-marketplace-metadata.json`](skill-marketplace-metadata.json), currently version 1.2.9. The standalone marketplace asset keeps its immutable `data-fabric-connections` name; the connector's embedded Skill remains `data-fabric-access`. WorkBuddy caps the English display name at 60 characters; the package builder enforces that limit. The connector manifest has an independent version; do not change either version merely by rebuilding the archives.

### Skill v1.2.9 release note

This Skill release keeps the connector-recovery contract: if Data Fabric is unavailable, expired, or requires authorization, the Skill must say that Data Fabric was not called, direct the user to reconnect and finish browser authorization, then rediscover tools. It must not present a model-generated SQL rewrite, source list, schema, or query result as a verified Data Fabric result. It preserves the immutable `data-fabric-connections` identity required for an update to the existing standalone marketplace asset, while keeping the connector's embedded `data-fabric-access` identity unchanged. The separate archive layout, 60-character English display-name limit, and product icon asset are retained. The separately versioned self-hosted connector is v1.2.1 and bundles this v1.2.9 Skill. These source-package versions are ready for a future marketplace update; building the ZIP files neither uploads nor submits them to WorkBuddy.

### Standalone Skill icon in WorkBuddy

The standalone archive includes a root-level `icon.png`, and the connector archive includes the identical asset. However, a local WorkBuddy standalone-Skill import was verified to unpack `SKILL.md`, `LICENSE.txt`, and references without retaining that archive icon. In that installation path, WorkBuddy displays its default avatar even when the archive contains the product asset. Configure the deep-blue Data Fabric image in the WorkBuddy Open Platform Skill **avatar/icon** field when publishing or updating the listing; do not copy files into the application's local skill cache. Confirm the marketplace/detail page shows the configured avatar after the update.

## Capabilities and deployment version

The connector and Skill use a Data Fabric service supplied by each user or
organization; installing them does not deploy the server or connect a database.
The published v2.1.0-preview.3 source includes source-type discovery and
existing-source management for a Streamable HTTP MCP deployment. The client
must still discover the deployed tools, and management requires the separate
scope plus the operation's ownership or administrator authorization. Browser
credential onboarding and updates are separate default-off experiments: they
require an isolated OIDC and network-policy deployment and have not completed
actual WorkBuddy client end-to-end acceptance.

When supported and authorized, users can discover registered source types,
rename and enable or disable existing sources, test existing MySQL or
PostgreSQL connections, and delete a source after explicit confirmation. The
opt-in restricted MariaDB and TiDB candidates also support connection tests.
PostgreSQL connection tests also depend on server platform prerequisites.
Management requires a separate scope and ownership or administrator access;
deletion additionally requires tenant and exact-ownership checks.

Preview.3 Streamable HTTP deployments may include `owned_by_caller` in
source-list entries for identified callers. It reports an exact owner and
tenant match, not permission to manage: scopes, current grants and
operation-specific checks still apply. Older servers and calls without an
identifiable caller may omit the field; do not infer ownership or permission
from its absence.

Preview.3 Streamable HTTP deployments advertise
`list_manageable_data_sources` when management is enabled. The tool checks the
management scope and any configured current grant, then lists exact
owner-and-tenant matches; administrators can see additional sources. Follow
its pagination. Deletion still requires exact ownership for administrators,
and each later operation rechecks authorization. Older deployments do not
advertise this tool.

The separate browser onboarding tools are experimental and opt-in in the
v2.1.0-preview.3 source; actual WorkBuddy end-to-end acceptance remains outstanding. When deployed and advertised, they start a
separately authenticated browser flow and report its status; credentials are
entered only in the browser, not in chat or MCP tool arguments. The current
workflow defaults to MySQL/PostgreSQL on explicitly allowed IPv4 targets and
ports, with a matching OIDC identity and server-side management grant. Newer
source builds add separate, default-off MariaDB, openGauss and TiDB candidates;
openGauss and TiDB require verified TLS; their drivers are not included in the
experimental Core build. The source-update browser tools are separately enabled
and subject to the same actual source-type policy. Discover the update tools
and check the deployed server's policy before offering this flow.
For an unavailable or unsupported workflow use an administrator or supported
management UI. See [Quick Start](QUICKSTART-zh.md).
The [source onboarding expansion plan](../../docs/workbuddy-source-onboarding-expansion.md) describes proposed next types and their acceptance gates; it does not change current availability.

## Before submitting

1. On the WorkBuddy open platform, verify account eligibility, identifier availability, required metadata, and the current import/upload format. Follow [connector](https://open.workbuddy.cn/docs/connector) and [skill](https://open.workbuddy.cn/docs/skill) documentation; the platform is the authority for acceptance. The ZIP is a candidate, not evidence of approval.
2. In WorkBuddy, install the candidate with a reachable **isolated synthetic** Data Fabric profile and a dedicated authorized identity. Complete connection and trust setup without bypassing certificate checks. Verify the connector shows the expected tools, then inspect the sample schema, validate and run a read-only query and fetch its continuation. The reference scenario and expected IDs are in the [client guide](../../docs/agent-skill-zh.md#用合成订单验收).
3. Check invalid/expired token, denied source/table, inaccessible server, and untrusted certificate behavior; never disclose tokens in results. Record WorkBuddy version, gateway version, scenario and observed results. A standalone skill install does not configure a connection.
4. With the candidate service and a separately authenticated, management-authorized identity, verify the tools are advertised in the actual WorkBuddy client. Begin onboarding, authenticate as the same issuer/subject/tenant, test and create an isolated synthetic PostgreSQL or MySQL source through the browser, check completion from the client, then discover and query it. Also test denied grants, expired flows, unreachable targets and untrusted certificates and disallowed endpoints without leaking secrets. Record versions and results. If any required flow fails, do not submit this candidate as complete.
5. Only after those checks pass, submit the connector and standalone Skill separately for platform review; publish only after approval. Review platform presentation and dependencies before release.

Existing WorkBuddy native connector and query validation is tracked in [#504](https://github.com/RhinoLink-Tech/data-fabric/issues/504); this packaging does not close that issue.


The TiDB browser candidate is separately enabled by an administrator
with `DATA_FABRIC_WORKBUDDY_TIDB=true`. It requires verified TLS and an
operator-configured network allowlist. TiDB has no verified gateway read-only
session initializer; the database administrator must provision and verify a
SELECT-only source account for the intended tables. The wizard does not verify
all database privileges. This source candidate is not a supported published
Preview.3 feature; WorkBuddy client and published-image acceptance remain
separate.
