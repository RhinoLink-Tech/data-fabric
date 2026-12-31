package mcp

import "github.com/mark3labs/mcp-go/mcp"

// toolSafetyHints are MCP advisory annotations. They let compatible clients
// distinguish read-only inspection/query operations from operations that can
// change Data Fabric state. They never replace the server-side OAuth scope,
// tenant, owner, grant, or SQL read-only checks.
//
// Keep this registry explicit: an unclassified future tool gets the
// conservative (non-read-only) default in annotateToolSafety.
type toolSafetyHints struct {
	readOnly    bool
	destructive bool
	idempotent  bool
	openWorld   bool
}

var knownToolSafetyHints = map[string]toolSafetyHints{
	// Discovery, schema inspection, query execution and SQL translation do
	// not change a source or policy. execute_sql_query is constrained by the
	// same read-only validator as the REST query endpoint.
	"list_source_types":       {readOnly: true, idempotent: true},
	"list_data_sources":       {readOnly: true, idempotent: true, openWorld: true},
	"execute_sql_query":       {readOnly: true, idempotent: true, openWorld: true},
	"fetch_next_batch":        {readOnly: true, idempotent: true, openWorld: true},
	"get_data_source_info":    {readOnly: true, idempotent: true, openWorld: true},
	"validate_sql_query":      {readOnly: true, idempotent: true},
	"list_tables":             {readOnly: true, idempotent: true, openWorld: true},
	"describe_table":          {readOnly: true, idempotent: true, openWorld: true},
	"search_schema":           {readOnly: true, idempotent: true, openWorld: true},
	"translate_sql":           {readOnly: true, idempotent: true},
	"list_supported_dialects": {readOnly: true, idempotent: true},

	// Source-management reads and connection probes do not alter a configured
	// source. A probe can contact the configured upstream database, hence its
	// open-world hint remains true.
	"list_manageable_data_sources": {readOnly: true, idempotent: true, openWorld: true},
	"test_data_source_connection":  {readOnly: true, idempotent: true, openWorld: true},

	// Browser-flow status is an inspection of the caller's existing flow.
	"get_data_source_onboarding_status": {readOnly: true, idempotent: true},
	"get_data_source_update_status":     {readOnly: true, idempotent: true},

	// Policy reads/preflight do not publish a revision.
	"get_table_policy":               {readOnly: true, idempotent: true},
	"validate_table_policy":          {readOnly: true, idempotent: true},
	"list_table_policy_publications": {readOnly: true, idempotent: true},

	"permission_demo":         {openWorld: true},
	"preview_member_access":   {readOnly: true},
	"publish_member_access":   {destructive: true, openWorld: true},
	"list_access_requests":    {readOnly: true, idempotent: true},
	"get_access_request":      {readOnly: true, idempotent: true},
	"request_data_access":     {},
	"review_access_request":   {},
	"activate_access_grant":   {},
	"withdraw_access_request": {destructive: true},
	"revoke_data_access":      {destructive: true},

	// The remaining tools create a browser flow or change durable state.
	"begin_data_source_onboarding": {openWorld: true},
	"begin_data_source_update":     {openWorld: true},
	"rename_data_source":           {openWorld: true},
	"set_data_source_status":       {openWorld: true},
	"delete_data_source":           {destructive: true, openWorld: true},
	"publish_table_policy":         {openWorld: true},
}

func boolAnnotation(value bool) *bool { return &value }

func annotateToolSafety(name string, tool *mcp.Tool) {
	hints, ok := knownToolSafetyHints[name]
	if !ok {
		// A missing classification must remain conservative. The contract test
		// covers the registered public surface so a new public tool cannot
		// accidentally inherit a read-only classification.
		hints = toolSafetyHints{destructive: true, openWorld: true}
	}
	tool.Annotations = mcp.ToolAnnotation{
		ReadOnlyHint:    boolAnnotation(hints.readOnly),
		DestructiveHint: boolAnnotation(hints.destructive),
		IdempotentHint:  boolAnnotation(hints.idempotent),
		OpenWorldHint:   boolAnnotation(hints.openWorld),
	}
}
