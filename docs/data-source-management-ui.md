# Data-source Management UI

中文指南：[数据源管理界面与首次任务](data-source-management-ui-zh.md)。

Data Fabric serves a self-hosted management page at /ui/. The page is embedded in the server binary and calls the existing same-origin management APIs for data sources and table/column policies.

## Access and authentication

Open the HTTPS address for your deployment followed by /ui/ (or the corresponding local HTTP URL). When management authentication is enabled, paste an existing Bearer JWT into the page. The API continues to enforce its normal owner, tenant, and administrator access rules; the UI does not issue tokens or add an authentication bypass. A token is held only in the current page and is cleared when the page is closed or refreshed.

For production, keep security.enable_auth set to true, serve the page through HTTPS, and use the deployment's normal network access controls. The HTML, JavaScript, and CSS are served from the same Data Fabric origin with a restrictive Content Security Policy and Cache-Control: no-store.

## Configure a source

1. Select Add source and choose a connector shown as registered and supported by the server's support catalog.
2. Enter the common connection fields. Connector-specific fields can be supplied as a JSON object under Additional properties.
3. Use Test connection before saving. The connection test uses the entered configuration and does not save it.
4. For an existing source, the server never returns its stored password or sensitive additional properties. Leave the password blank to retain it; enter a replacement value to change it. An authorized owner or administrator can test unsaved edits with the retained password; entering a replacement tests it without saving. To avoid sending saved credentials to a changed destination, this test requires the saved host, port, username, TLS, time zone and non-secret additional properties to remain unchanged. Changing the database or schema during this test is currently limited to MySQL and PostgreSQL. To test changed connection or transport settings, use Add source and enter complete credentials.
5. Use the row actions to edit, activate or deactivate, and delete a source. Deletion requires a browser confirmation.

The form is intentionally generic. Some connectors require connector-specific configuration that must be provided through Additional properties; the UI does not expose schema browsing or query editing.

## Configure table, column and row policies

Select the permissions tab, enter an administrator Bearer JWT, and load the current policy. The Permissions action in a source row opens the same view filtered to that source. Policy management always requires an administrator. If the endpoint is unavailable, confirm that the deployment has enabled [managed table/column authorization](security/table-level-authorization.md). The page does not perform initial policy bootstrap.

1. Choose a data-source ID and enter a user ID, tenant ID, or both. Both values must match when supplied. A tenant-only rule applies to matching identities in that tenant.
2. Add read scopes and metadata scopes separately. Each scope specifies a catalog, schema, table, and column access. An empty catalog or schema matches only an omitted component. An explicit wildcard matches all. Choose specific columns, all columns, or no columns.
3. Save changes to a draft, validate and preview the full existing and proposed policies, then publish. Publication replaces the complete policy. Column grants from all matching rules are combined. The page preserves existing administrator-override settings and does not edit them.
4. On a revision conflict, the page retains the draft and stops publication. Copy any needed draft content, reload the latest policy, and review the changes again. After publication the page reports the current node's version. In multi-node deployments, verify each owner using the [policy synchronization guidance](security/table-level-authorization.md#versioned-policy-updates).

### Apply different row limits to two Agents on the same source

The row section appears when the gateway advertises row filtering. PostgreSQL and MySQL support this preview. On a test source, specify both tenant and user, one schema and table, and explicit columns. Give each Agent read access to `sales.orders.id` and add metadata access for discovery if needed. Add an equality on `region` with fixed value `east` for one Agent and `south` for the other. Identity options bind the authenticated tenant ID or user ID. All conditions must match. Filter columns may remain hidden. Fixed values are visible in policy history. Keep secrets out of policies.

Use one rule per tenant, user and table. A source cannot combine row rules with ordinary grants or administrator override. Migrate existing grants together in a reviewed draft or pilot on a separate source. Validate and publish, then run `SELECT id FROM sales.orders ORDER BY id` as both users. Check IDs, counts and continuations. After a filter change reaches every node, check the old cursors are rejected.

The preview supports single-table projections, a single `COUNT(column)`, bound equality predicates and single-column sorting. Use the request batch size for paging. Joins, subqueries, wildcards and SQL LIMIT are rejected on these sources.

Source and database privileges remain separate. Department administration is outside this page. Publication history covers policy changes. Access events remain in the existing audit interface. Changing the token or refreshing the page clears in-memory policies and drafts.

## Request temporary access for a member or an agent (preview)

Use a compatible gateway with authentication, read-only enforcement, managed table policies and `security.enable_access_approvals` enabled on each node. Approvals default to off. Start with a dedicated PostgreSQL or MySQL test source. Remove any existing direct grants and administrator overrides first and verify that all nodes have synchronized.

1. As an administrator, configure the tenant, beneficiary, table, allowed columns and row filters. Select the approval checkbox and specify a scope name, subject version, duration limit and independent reviewer. Members request their own access. Assign a separate sponsor to request access for an application. Validate and publish the template.
2. As the assigned `access_requester`, open **访问申请**. Select only the columns needed, for example the order ID from a template allowing ID and amount. Enter the purpose and duration. The UI starts the clock on submission, including time spent awaiting review.
3. As the assigned `access_reviewer`, check the beneficiary, columns, row scope and time window. Choose **批准申请** to approve. Reads remain blocked until the same reviewer chooses **确认生效**. Self-review and approval by administrator role alone are unavailable.
4. Query with the beneficiary's own credentials. The requester can withdraw before activation. Either party can revoke active access. After expiry or revocation, verify fresh reads, continuations and schema discovery. Previously delivered results cannot be recalled.

Each tenant and beneficiary can have one binding per source. Changing the source's templates invalidates its existing temporary grants. Removing the last binding keeps the source closed with an empty approval scope. The page shows assigned templates and the current request. Review full event history separately.

## Check a published permission

Open **核对权限** next to an existing rule after loading the published policy.
Enter a member or application ID in your tenant, the schema and the table.
The gateway reads the live schema and shows effective read and discovery
columns separately, matched rules, row restrictions and any temporary request
ID and deadline. It evaluates the ordinary principal without administrator
override. Publish or discard drafts before checking. See [effective access
and audit history](security/temporary-access.md#check-effective-access-and-trace-an-approval)
for API coverage and limits.

## Complete the first authorized query

1. Choose the intended owner and tenant identity before registering the source. Use a least-privilege, read-only database account. Test the connection, save the source, and confirm that it is active. The connection test does not register the source.
2. Connect a remote MCP client to the endpoint from the deployment guide. For Claude Code, set an OIDC access token issued for the configured MCP audience and scope, then run:

   ```bash
   export MCP_HOST=localhost
   : "${MCP_ACCESS_TOKEN:?Set an OIDC access token first}"
   claude mcp add --transport http data-fabric "https://$MCP_HOST:8443/mcp" --header "Authorization: Bearer $MCP_ACCESS_TOKEN"
   ```

   Replace the host and port with the deployed MCP endpoint. The client stores the header in its local MCP configuration; protect that file and renew the token through the identity provider when it expires. The management JWT entered in the browser is a separate credential and must not be reused as an MCP token. For a local self-signed certificate, follow the deployment guide to set NODE_EXTRA_CA_CERTS; keep TLS verification enabled.
3. In the MCP client, call list_data_sources, list_tables, and describe_table under the intended principal, then call execute_sql_query with one bounded, read-only query using only visible tables and columns. Use the documented pagination or streaming mode that fits the task. For the synthetic local fixture, the sample is SELECT customer, amount FROM orders ORDER BY amount DESC.
4. Connect a second application with its own OIDC principal mapped to the approved tenant. It should reuse the registered source and policy without receiving the source credential. Repeat the authorized task, then use a principal from an unauthorized tenant to confirm it cannot read the source or rows. Where table or column policies are configured, confirm restricted objects stay hidden or are denied.

Run the same task for at least two operators unfamiliar with repository internals, in the same environment, with a baseline artifact and the candidate artifact. Record each artifact tag/digest, client version, active and elapsed time, failed attempts, expected and actual outcomes, and maintainer interventions. Label synthetic rehearsal evidence separately from model quality, real-team adoption, and customer value. Use synthetic or explicitly approved data; keep secrets and raw records out of the notes. Follow the [independent first-use rehearsal protocol](validation/independent-first-use.md) to lock artifacts, control image transfers, and record each run.

## Safe recovery and correlation IDs

| Failure | Safe next action |
| --- | --- |
| Connection test fails before save | Check that the source host resolves and is reachable from the API container, then check its port, TLS trust, and credentials. Keep the source unregistered until the connection is healthy. |
| MCP returns 401 or the session has expired | Issue a fresh access token from the configured identity provider for the required issuer, audience, and scope, then reconnect the MCP client. The management JWT is not an MCP token. |
| A source is missing or access is denied | Check that the source is active and that the OIDC subject and tenant mapping match the intended owner and approved policy. Ask an administrator for the narrow policy change needed; do not switch to an admin identity to bypass access checks. |
| A table or column is missing or denied | Treat the result as policy filtering. Ask the policy owner to verify the intended table and column grants, then retry only with objects visible to that principal. |
| A bounded query reports a source error | Check the connector health and retry with a read-only query using a visible table and column. Use local service logs to diagnose the underlying source failure; do not include credentials or raw rows in reports. |

Management REST error bodies include a top-level correlationId, and HTTP requests expose the X-Correlation-ID response header. Keep the ID with the UTC time, API or MCP tool, and sanitized error text. Some MCP clients hide response headers; if the client does not show an ID, record the request time and ask the deployment operator to match it in local logs. For the self-hosted Compose profile, inspect logs locally:

    docker compose logs --since=10m data-fabric-api data-fabric-mcp

Never share authorization headers, tokens, source configuration, or raw query results in an issue. Query cursors belong to one process and are lost when that process restarts.

The page uses existing APIs to manage data sources and table/column policies. Schema discovery, query execution, tenant isolation, and result continuation use the existing MCP tools and authorization contracts; the UI does not add a schema or query API.

## Pilot status

This interface is an engineering reference implementation. Reduced setup time or operator effort has not been established with a real team. Validate those outcomes using the [M4 pilot evidence protocol](validation/real-team-pilot-evidence.md) before making a customer-value claim.

## Running UI regression tests

Contributors can run the embedded UI regression tests with Node.js 22:

```bash
node --test scripts/ui/*.test.js
```
