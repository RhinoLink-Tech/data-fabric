package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"

	"github.com/RhinoLink-Tech/data-fabric/internal/auditlog"
	"github.com/RhinoLink-Tech/data-fabric/internal/database/metadata"
	"github.com/RhinoLink-Tech/data-fabric/internal/middleware"
	"github.com/RhinoLink-Tech/data-fabric/internal/model"
	"github.com/RhinoLink-Tech/data-fabric/internal/repository"
	"github.com/RhinoLink-Tech/data-fabric/internal/security"
	queryservice "github.com/RhinoLink-Tech/data-fabric/internal/service"
	"github.com/RhinoLink-Tech/data-fabric/internal/sqlanalysis"
	"github.com/RhinoLink-Tech/data-fabric/internal/unified_service"
	"github.com/RhinoLink-Tech/data-fabric/internal/utils/sql_translator"
)

// defaultMCPInitialBatchSize bounds the first response for AI clients.
// REST and continuation defaults intentionally follow their own contracts.
const defaultMCPInitialBatchSize = 100

// TableDescriber reads table metadata from a data source. The metadata
// extractor implements it; tests substitute a fake (#184).
type TableDescriber interface {
	ExtractTableSchema(ctx context.Context, dataSourceID, tableName string) (*metadata.TableSchema, error)
}

// TableLister exposes schema/table identities for policy-filtered discovery.
type TableLister interface {
	ListTables(ctx context.Context, dataSourceID string) ([]metadata.TableIdentity, error)
}

type SchemaQualifiedTableDescriber interface {
	ExtractTableSchemaInSchema(ctx context.Context, dataSourceID, schemaName, tableName string) (*metadata.TableSchema, error)
}

// MCPServer represents the MCP server that exposes Data Fabric functionality
type MCPServer struct {
	unifiedQueryService      unifiedservice.UnifiedQueryService
	datasourceRepo           repository.DataSourceRepository
	tableDescriber           TableDescriber
	tableAuthorizer          *security.TableAuthorizer
	sqlTranslator            *sql_translator.SQLTranslationManager // Added SQL translator
	server                   *server.MCPServer
	auditRecorder            auditlog.Recorder
	tablePolicyManager       *security.TablePolicyManager
	datasourceService        queryservice.DataSourceService
	sourceConnectivityTester SourceConnectivityTester
	sourceConnectivitySlots  chan struct{}
	managementGrant          SourceManagementGrant
	onboardingCoordinator    OnboardingCoordinator
	updateCoordinator        SourceUpdateCoordinator
	onboardingBaseURL        string
	sourceTypePolicy         sourceTypePolicy
	sourceOnboardingType     func(model.DatabaseType) bool
	schemaCursorKey          []byte
}

// NewMCPServer creates a new MCP server instance. A nil tableDescriber leaves
// out the describe_table tool; callers without metadata extraction keep the
// rest of the tool set.
func NewMCPServer(unifiedQueryService unifiedservice.UnifiedQueryService, datasourceRepo repository.DataSourceRepository, tableDescriber TableDescriber, translators ...*sql_translator.SQLTranslationManager) *MCPServer {
	return NewMCPServerWithTableAuthorizer(unifiedQueryService, datasourceRepo, tableDescriber, nil, translators...)
}

// NewMCPServerWithTableAuthorizer applies the same table policy to MCP
// metadata tools as the REST/query services.
func NewMCPServerWithTableAuthorizer(unifiedQueryService unifiedservice.UnifiedQueryService, datasourceRepo repository.DataSourceRepository, tableDescriber TableDescriber, authorizer *security.TableAuthorizer, translators ...*sql_translator.SQLTranslationManager) *MCPServer {
	translator := sql_translator.NewSQLTranslationManager(true)
	if len(translators) > 0 && translators[0] != nil {
		translator = translators[0]
	}
	hooks := &server.Hooks{}
	hooks.AddAfterInitialize(markOwnerInitialized)
	s := server.NewMCPServer(
		"Data Fabric MCP Server",
		"1.0.0",
		server.WithHooks(hooks),
	)

	mcpServer := &MCPServer{
		unifiedQueryService: unifiedQueryService,
		datasourceRepo:      datasourceRepo,
		tableDescriber:      tableDescriber,
		tableAuthorizer:     authorizer,
		sqlTranslator:       translator,
		server:              s,
	}

	// Record completed discovery without storing client-supplied parameters,
	// tokens, session identifiers, or the returned tool definitions.
	hooks.AddAfterListTools(func(ctx context.Context, _ any, _ *mcp.ListToolsRequest, _ *mcp.ListToolsResult) {
		mcpServer.auditToolDiscovery(ctx)
	})

	// A per-process key binds schema continuations without exposing table names.
	// If randomness is unavailable, a search that needs a continuation fails closed.
	key := make([]byte, 32)
	if _, err := rand.Read(key); err == nil {
		mcpServer.schemaCursorKey = key
	}

	// Register tools that will be available to LLMs
	mcpServer.registerTools()

	return mcpServer
}

// registerTools registers all available tools with the MCP server
func (m *MCPServer) registerTools() {
	m.addTool("list_source_types", mcp.NewTool("list_source_types",
		mcp.WithDescription("List registered connector types and formats in this server build, not configured data sources. Verification depends on version and scenario. When present, allowed_by_instance_type_policy indicates only whether this instance policy permits the type; allowed_by_onboarding_type_policy indicates the browser wizard type gate. Credentials, network, authorization and actual functionality still require verification. Use include_details for connector limitations and operations."),
		mcp.WithString("type", mcp.Description("Optional exact connector type filter")),
		mcp.WithString("category", mcp.Description("Optional exact category filter")),
		mcp.WithString("format", mcp.Description("Optional exact file format filter, such as csv or parquet")),
		mcp.WithBoolean("include_details", mcp.Description("Include version policy, limitations, operations and authentication details; defaults to false"))), m.handleListSourceTypes)

	// Tool to list available data sources
	listDataSourcesTool := mcp.NewTool("list_data_sources",
		mcp.WithDescription("List a page of data sources visible to the caller. When present, owned_by_caller identifies the caller's exact owner and tenant match; it does not grant management permission. If has_more is true, call again with offset=next_offset; results may change when sources or permissions change."),
		mcp.WithNumber("limit", mcp.Description("Page size, integer 1–1000; default 1000")),
		mcp.WithNumber("offset", mcp.Description("Starting offset, nonnegative integer; default 0")))
	m.addTool("list_data_sources", listDataSourcesTool, m.handleListDataSources)

	// Tool to execute SQL queries against data sources
	executeSQLQueryTool := mcp.NewTool("execute_sql_query",
		mcp.WithDescription("Execute a read-only SQL query and return its first bounded batch. The result reports appliedBatchSize and timeoutLimitSeconds; an upstream deadline or server budget may stop it sooner. Continue with fetch_next_batch using the returned queryId, slug and token whenever nextUri is present; do not treat the first batch as complete based on its length."),
		mcp.WithString("datasource_id", mcp.Required(), mcp.Description("The ID of the data source to query")),
		mcp.WithString("sql", mcp.Required(), mcp.Description("The SQL query to execute")),
		mcp.WithString("source_dialect", mcp.Description("Source SQL dialect for translation (e.g., mysql, trino, presto, openlookeng, postgres)")),
		mcp.WithArray("parameters", mcp.Description("Ordered values bound by the driver to ? (MySQL) or $1..$N (PostgreSQL) placeholders; never interpolated into the SQL text"),
			mcp.MaxItems(64),
			mcp.Items(map[string]interface{}{
				"type": []string{"null", "boolean", "number", "string"},
			})),
		mcp.WithString("count_mode", mcp.Description("Optional exact (default) or none. none omits the helper count for supported sources and returns totalCount null with explicit hasMore; follow nextUri until absent.")),
		mcp.WithNumber("batch_size", mcp.Description("Initial page size; omitted or non-positive defaults to 100, values above 10000 are capped at 10000. Follow nextUri to retrieve all results; request 10000 explicitly for the former default.")),
		mcp.WithNumber("timeout", mcp.Description("Initial request timeout in seconds; non-positive defaults to 60, values above 1800 are capped at 1800")),
		mcp.WithString("execution_mode", mcp.Description("Optional execution path: pagination re-executes bounded pages; streaming holds a source cursor. Default prefers streaming, subject to server configuration.")))
	m.addTool("execute_sql_query", executeSQLQueryTool, m.handleExecuteSQLQuery)

	fetchNextBatchTool := mcp.NewTool("fetch_next_batch",
		mcp.WithDescription("Fetch the next page from execute_sql_query. Use the newest query_id, slug and token, and continue until the response omits nextUri. Each successful batch rotates the token."),
		mcp.WithString("query_id", mcp.Required(), mcp.Description("Query ID returned by execute_sql_query")),
		mcp.WithString("slug", mcp.Required(), mcp.Description("Query slug returned by execute_sql_query")),
		mcp.WithString("token", mcp.Required(), mcp.Description("Current pagination token")),
		mcp.WithNumber("batch_size", mcp.Description("Optional page size; omitted uses the previous effective size. Explicit invalid values default to 10000.")))
	m.addTool("fetch_next_batch", fetchNextBatchTool, m.handleFetchNextBatch)

	// Tool to get information about a specific data source
	getDataSourceInfoTool := mcp.NewTool("get_data_source_info",
		mcp.WithDescription("Get detailed information about a specific data source"),
		mcp.WithString("datasource_id", mcp.Required(), mcp.Description("The ID of the data source to get info for")))
	m.addTool("get_data_source_info", getDataSourceInfoTool, m.handleGetDataSourceInfo)

	// Tool to validate a SQL query against a data source
	validateSQLQueryTool := mcp.NewTool("validate_sql_query",
		mcp.WithDescription("Validate a SQL query without executing it"),
		mcp.WithString("datasource_id", mcp.Required(), mcp.Description("The ID of the data source to validate against")),
		mcp.WithString("sql", mcp.Required(), mcp.Description("The SQL query to validate")),
		mcp.WithString("source_dialect", mcp.Description("Source SQL dialect for translation (e.g., mysql, trino, presto, openlookeng, postgres)")))
	m.addTool("validate_sql_query", validateSQLQueryTool, m.handleValidateSQLQuery)

	// Tool to list tables in a specific data source
	listTablesTool := mcp.NewTool("list_tables",
		mcp.WithDescription("List visible tables in a data source. When table_identities is present, use its name and schema with describe_table to distinguish same-named tables."),
		mcp.WithString("datasource_id", mcp.Required(), mcp.Description("The ID of the data source to list tables from")))
	m.addTool("list_tables", listTablesTool, m.handleListTables)

	// Tool to describe one table's schema (#184). Complements list_tables
	// (enumerate first, inspect one table here) and validate_sql_query (check
	// column names and types before executing).
	if m.tableDescriber != nil {
		describeTableTool := mcp.NewTool("describe_table",
			mcp.WithDescription("Get one table's schema, keys and indexes. Use list_tables first and pass schema for repeated names. When readable_columns is present, select explicit columns only from that list. An empty list means no visible column is granted for reading. If row_filter_enforced is true, the gateway adds filters. Select explicit columns from one table or COUNT(column), with optional bound equality predicates and one sort column. Use batch_size for paging, omit SQL LIMIT. Queries are authorized separately."),
			mcp.WithString("datasource_id", mcp.Required(), mcp.Description("The ID of the data source holding the table")),
			mcp.WithString("table_name", mcp.Required(), mcp.Description("The name of the table to describe")),
			mcp.WithString("schema", mcp.Description("Optional schema name when the data source contains tables with the same name in multiple schemas")))
		m.addTool("describe_table", describeTableTool, m.handleDescribeTable)

		searchSchemaTool := mcp.NewTool("search_schema",
			mcp.WithDescription("Search permitted table, schema and visible column names/comments. At most 100 tables are scanned per call; continue with next_cursor using identical inputs. Cursors expire and are invalidated by table-list or access changes."),
			mcp.WithString("datasource_id", mcp.Required(), mcp.Description("The ID of the data source to search")),
			mcp.WithString("query", mcp.Required(), mcp.Description("Case-insensitive substring, 2–128 characters")),
			mcp.WithString("schema", mcp.Description("Optional exact schema filter")),
			mcp.WithNumber("limit", mcp.Description("Maximum matches, default 10 and maximum 20")),
			mcp.WithString("cursor", mcp.Description("Optional next_cursor from the previous search with identical inputs")),
		)
		m.addTool("search_schema", searchSchemaTool, m.handleSearchSchema)
	}

	if m.sqlTranslator != nil && m.sqlTranslator.Enabled() {
		// Tool to translate SQL between dialects
		translateSQLTool := mcp.NewTool("translate_sql",
			mcp.WithDescription("Translate SQL from one dialect to another"),
			mcp.WithString("sql", mcp.Required(), mcp.Description("The SQL to translate")),
			mcp.WithString("source_dialect", mcp.Required(), mcp.Description("Source SQL dialect (e.g., mysql, trino, presto, openlookeng, postgres)")),
			mcp.WithString("target_dialect", mcp.Required(), mcp.Description("Target SQL dialect (e.g., mysql, trino, presto, openlookeng, postgres)")))
		m.addTool("translate_sql", translateSQLTool, m.handleTranslateSQL)

		// Tool to list supported SQL dialects
		listDialectsTool := mcp.NewTool("list_supported_dialects",
			mcp.WithDescription("List all supported SQL dialects"))
		m.addTool("list_supported_dialects", listDialectsTool, m.handleListSupportedDialects)
	}
}

func (m *MCPServer) SetAuditRecorder(recorder auditlog.Recorder) { m.auditRecorder = recorder }

func (m *MCPServer) auditToolDiscovery(ctx context.Context) {
	if m.auditRecorder == nil {
		return
	}
	transport, _ := ctx.Value(auditTransportKey{}).(string)
	if transport == "" {
		transport = "mcp-stdio"
	}
	correlation, _ := ctx.Value(auditCorrelationIDKey{}).(string)
	if correlation == "" {
		correlation = uuid.NewString()
	}
	caller := callerFromContext(ctx)
	event := auditlog.Event{
		CorrelationID: correlation, ActorID: caller.UserID, TenantID: caller.TenantID,
		Transport: transport, Operation: "tools/list", Decision: auditlog.DecisionAllow,
		ReasonCode: "discovery_completed", Outcome: "success", OccurredAt: time.Now().UTC(),
	}
	recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if err := m.auditRecorder.Record(recordCtx, event); err != nil {
		middleware.RecordAuditPersistenceFailure(transport)
		slog.ErrorContext(recordCtx, "failed to persist MCP discovery audit event", "correlation_id", correlation, "error", err)
	}
}

func (m *MCPServer) SetTablePolicyManager(manager *security.TablePolicyManager) {
	if m == nil || manager == nil {
		return
	}
	m.tablePolicyManager = manager
	m.registerTablePolicyTools()
	if manager.AccessRequests() != nil {
		m.registerAccessTools()
	}
}

func (m *MCPServer) addTool(name string, tool mcp.Tool, handler server.ToolHandlerFunc) {
	annotateToolSafety(name, &tool)
	m.server.AddTool(tool, func(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		if m.tableAuthorizer != nil {
			ctx = m.tableAuthorizer.PinRequest(ctx)
		}
		recorder := m.auditRecorder
		if recorder == nil {
			return handler(ctx, request)
		}
		started := time.Now()
		ctx = auditlog.WithCapture(security.WithAccessCapture(ctx))
		if correlation, _ := ctx.Value(auditCorrelationIDKey{}).(string); correlation == "" {
			ctx = context.WithValue(ctx, auditCorrelationIDKey{}, uuid.NewString())
		}
		transport, _ := ctx.Value(auditTransportKey{}).(string)
		if transport == "" {
			transport = "mcp-stdio"
		}
		caller := callerFromContext(ctx)
		args := request.GetArguments()
		datasourceID := mcpArgumentString(args, "datasource_id", "data_source_id", "dataSourceId")
		tables := []string{}
		if table := mcpArgumentString(args, "table_name", "table", "tableName"); table != "" {
			tables = append(tables, table)
		}
		query := mcpArgumentString(args, "sql", "query")
		fingerprint := ""
		if f, ok := recorder.(interface{ Fingerprint(string) string }); ok {
			fingerprint = f.Fingerprint(query)
		}
		handlerCtx, rowsHolder := prepareRowsReturned(ctx)
		result, err := handler(handlerCtx, request)
		tables = append(tables, auditlog.CapturedTables(ctx)...)
		decision, outcome, reason := auditlog.DecisionAllow, "success", "tool_completed"
		if capturedDecision, capturedReason := auditlog.CapturedDecision(ctx); capturedDecision != "" {
			decision, reason = capturedDecision, capturedReason
			if decision == auditlog.DecisionDeny {
				outcome = "denied"
			} else {
				outcome = "failed"
			}
		}
		if err != nil {
			if decision != auditlog.DecisionDeny {
				decision, outcome, reason = auditlog.DecisionError, "failed", "tool_error"
			}
		} else if result != nil && result.IsError {
			if decision != auditlog.DecisionDeny {
				decision, outcome, reason = auditlog.DecisionError, "failed", "tool_error"
			}
			if decision != auditlog.DecisionDeny && resultMentionsDenial(result) {
				decision, outcome, reason = auditlog.DecisionDeny, "denied", "authorization_denied"
			}
		}
		correlation, _ := ctx.Value(auditCorrelationIDKey{}).(string)
		binding := security.AccessBinding(ctx)
		if binding.SourceID != "" {
			datasourceID = binding.SourceID
		}
		event := auditlog.Event{
			AccessRequestID: binding.RequestID, CorrelationID: correlation, ActorID: caller.UserID, TenantID: caller.TenantID,
			Transport: transport, Operation: "tools/call " + name, DataSourceID: datasourceID,
			Tables: tables, QueryFingerprint: fingerprint,
			PolicyRevision: security.PolicyRevisionFromContext(ctx), Decision: decision, ReasonCode: reason,
			Outcome: outcome, DurationMS: time.Since(started).Milliseconds(), OccurredAt: started.UTC(),
			RowsReturned: resolvedRowsReturned(rowsHolder, result),
		}
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		if recordErr := recorder.Record(recordCtx, event); recordErr != nil {
			middleware.RecordAuditPersistenceFailure(transport)
			slog.ErrorContext(recordCtx, "failed to persist MCP audit event", "correlation_id", correlation, "tool", name, "error", recordErr)
		}
		return result, err
	})
}

func mcpArgumentString(arguments map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := arguments[key].(string); ok {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func resultMentionsDenial(result *mcp.CallToolResult) bool {
	for _, item := range result.Content {
		if text, ok := item.(mcp.TextContent); ok {
			value := strings.ToLower(text.Text)
			if strings.Contains(value, "access denied") || strings.Contains(value, "unauthorized") || strings.Contains(value, "forbidden") {
				return true
			}
		}
		if text, ok := item.(*mcp.TextContent); ok && text != nil {
			value := strings.ToLower(text.Text)
			if strings.Contains(value, "access denied") || strings.Contains(value, "unauthorized") || strings.Contains(value, "forbidden") {
				return true
			}
		}
	}
	return false
}

func mcpRowsReturned(result *mcp.CallToolResult) int64 {
	if result == nil {
		return 0
	}
	if content, ok := result.StructuredContent.(map[string]any); ok {
		if count, ok := content["totalCount"].(float64); ok {
			return int64(count)
		}
		if entries, ok := content["entries"].([]any); ok {
			return int64(len(entries))
		}
	}
	for _, item := range result.Content {
		text, ok := item.(mcp.TextContent)
		if !ok {
			pointer, pointerOK := item.(*mcp.TextContent)
			if !pointerOK || pointer == nil {
				continue
			}
			text = *pointer
		}
		var payload map[string]any
		if json.Unmarshal([]byte(text.Text), &payload) != nil {
			continue
		}
		if entries, ok := payload["entries"].([]any); ok {
			return int64(len(entries))
		}
		if rows, ok := payload["rows"].([]any); ok {
			return int64(len(rows))
		}
		if count, ok := payload["totalCount"].(float64); ok {
			return int64(count)
		}
	}
	return 0
}

// rowsReturnedHolder carries the row count for the tool call currently being
// audited. Row-bearing handlers (execute_sql_query, fetch_next_batch) already
// hold the typed *model.FetchQueryResponse before serializing the response; by
// reporting the count here the audit path reuses a value it already computed
// instead of re-parsing the serialized text just to count rows.
type rowsReturnedHolder struct{ count int64 }

type rowsReturnedHolderKey struct{}

func prepareRowsReturned(ctx context.Context) (context.Context, *rowsReturnedHolder) {
	holder := &rowsReturnedHolder{count: -1}
	return context.WithValue(ctx, rowsReturnedHolderKey{}, holder), holder
}

func reportRowsReturned(ctx context.Context, count int64) {
	if holder, ok := ctx.Value(rowsReturnedHolderKey{}).(*rowsReturnedHolder); ok && count >= 0 {
		holder.count = count
	}
}

// resolvedRowsReturned prefers a handler-reported count and falls back to the
// historical extraction for tools that report nothing.
func resolvedRowsReturned(holder *rowsReturnedHolder, result *mcp.CallToolResult) int64 {
	if holder != nil && holder.count >= 0 {
		return holder.count
	}
	return mcpRowsReturned(result)
}

// fetchQueryRowsReturned mirrors what mcpRowsReturned's text fallback extracts
// from a serialized FetchQueryResponse, but from the typed response: a non-nil
// entries array wins (even when empty), and only a nil entries array falls back
// to totalCount — matching the JSON decoding order, where null is not a []any.
func fetchQueryRowsReturned(result *model.FetchQueryResponse) int64 {
	if result == nil {
		return 0
	}
	if result.Entries != nil {
		return int64(len(result.Entries))
	}
	return int64(result.TotalCount)
}

// handleListDataSources handles the list_data_sources tool call
func (m *MCPServer) handleListDataSources(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	const maxOffset = 2147482647 // allow adding a maximum-sized page without integer overflow
	limit, offset := 1000, 0
	if raw, ok := request.GetArguments()["limit"]; ok {
		value, valid := mcpPolicyRevision(raw)
		if !valid || value < 1 || value > 1000 {
			return mcp.NewToolResultError("limit must be an integer between 1 and 1000"), nil
		}
		limit = int(value)
	}
	if raw, ok := request.GetArguments()["offset"]; ok {
		value, valid := mcpPolicyRevision(raw)
		if !valid || value < 0 || value > maxOffset {
			return mcp.NewToolResultError("offset must be a nonnegative integer no greater than 2147482647"), nil
		}
		offset = int(value)
	}
	// Restrict every page to the caller's current source visibility, including
	// explicitly operator-published shared read-only catalogue entries.
	caller := callerFromContext(ctx)
	scope := repository.ScopeForCaller(caller)
	identity, identified := ctx.Value(callerContextKey{}).(*security.Caller)
	identified = identified && identity != nil && strings.TrimSpace(identity.UserID) != "" && identity.UserID != security.SystemUserID
	dataSources, total, err := m.datasourceRepo.GetAll(ctx, scope, "", limit, offset)
	if err != nil {
		return nil, fmt.Errorf("failed to list data sources: %w", err)
	}

	var result []map[string]interface{}
	for _, ds := range dataSources {
		dsMap := map[string]interface{}{
			"id":               ds.ID,
			"name":             ds.Name,
			"type":             ds.Type,
			"status":           ds.Status, // Use Status instead of Description/Enabled
			"shared_read_only": ds.SharedReadOnly,
			"created_at":       ds.CreatedAt,
			"updated_at":       ds.UpdatedAt,
		}
		if !ds.SharedReadOnly || caller == nil || caller.IsAdmin() {
			dsMap["host"] = model.PublicDataSourceHost(ds.Config.Host)
			dsMap["port"] = ds.Config.Port
			dsMap["database"] = ds.Config.Database
		}
		// Ownership is informational: management scopes, grants and each
		// operation's authorization are checked separately at execution time.
		// Omit it when there is no identifiable caller instead of suggesting
		// that an authorization-disabled or anonymous caller owns a source.
		if identified {
			dsMap["owned_by_caller"] = ds.OwnerID == identity.UserID && ds.TenantID == identity.TenantID
		}
		result = append(result, dsMap)
	}

	// Count and page are separate repository operations: concurrent changes
	// can cause the total and page to disagree. Do not emit a looping cursor.
	hasMore := len(result) > 0 && int64(offset)+int64(len(result)) < total
	if hasMore && offset+len(result) > maxOffset {
		return mcp.NewToolResultError("data source inventory exceeds the supported pagination range"), nil
	}
	response := map[string]interface{}{
		"data_sources": result,
		"count":        len(result),
		"total":        total,
		"offset":       offset,
		"limit":        limit,
		"has_more":     hasMore,
	}
	if hasMore {
		response["next_offset"] = offset + len(result)
	}

	jsonResp, err := json.Marshal(response)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal response: %w", err)
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.NewTextContent(string(jsonResp)),
		},
	}, nil
}

func queryTypeForExecutionMode(mode string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "streaming":
		return 2, nil
	case "pagination":
		return 1, nil
	default:
		return 0, errors.New("execution_mode must be pagination or streaming")
	}
}

// handleExecuteSQLQuery handles the execute_sql_query tool call
func (m *MCPServer) handleExecuteSQLQuery(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	// Extract parameters from the request
	datasourceID := mcp.ParseString(request, "datasource_id", "")
	sql := mcp.ParseString(request, "sql", "")
	sourceDialect := mcp.ParseString(request, "source_dialect", "") // Optional source dialect
	parameters, err := parseExecuteParameters(request)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	var countMode model.QueryCountMode
	if raw, supplied := request.GetArguments()["count_mode"]; supplied {
		value, ok := raw.(string)
		if !ok {
			return mcp.NewToolResultError(model.ErrInvalidQueryCountMode.Error()), nil
		}
		countMode = model.QueryCountMode(value)
		if err := countMode.Validate(); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
	}
	batchSize := int(mcp.ParseInt(request, "batch_size", defaultMCPInitialBatchSize))
	if batchSize <= 0 {
		batchSize = defaultMCPInitialBatchSize
	}
	timeout := int(mcp.ParseInt(request, "timeout", 60))
	queryType, err := queryTypeForExecutionMode(mcp.ParseString(request, "execution_mode", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	batchSize, timeout = model.NormalizeInitialFetchLimits(batchSize, timeout)
	ctx, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()

	// The query service performs dialect translation before execution.
	// Keep the original SQL here so it is not translated twice.
	// Prepare the fetch query request
	req := &model.FetchQueryRequest{
		DataSourceID:  datasourceID,
		SQL:           sql,
		SourceDialect: sourceDialect,
		CountMode:     countMode,
		Type:          queryType,
		BatchSize:     batchSize,
		Timeout:       timeout,
		Parameters:    parameters,
	}

	// Attribute remote query history to the authenticated user; stdio stays in
	// the shared local "mcp" bucket.
	ctx = queryservice.WithQueryUser(ctx, queryUserFromContext(ctx))
	result, err := m.unifiedQueryService.FetchQuery(ctx, callerFromContext(ctx), req)
	if err != nil {
		markMCPAuthorizationError(ctx, err)
		return mcp.NewToolResultError(queryservice.SafeQueryErrorMessage(err)), nil
	}

	// Report the normalized initial request limits without claiming that an
	// upstream deadline or server-wide budget cannot end the query sooner.
	result.AppliedBatchSize = batchSize
	result.TimeoutLimitSeconds = timeout

	// The audit middleware reads this count, so it never re-parses the
	// serialized response below just to recover the number of rows returned.
	reportRowsReturned(ctx, fetchQueryRowsReturned(result))

	// Convert result to JSON for response
	jsonResp, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal response: %w", err)
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.NewTextContent(string(jsonResp)),
		},
	}, nil
}

// parseExecuteParameters extracts the ordered bind values for
// execute_sql_query. The values pass through untouched; the query service
// normalizes and validates them, so composite or invalid elements fail there
// with messages that never echo the values themselves (#21).
func parseExecuteParameters(request mcp.CallToolRequest) ([]interface{}, error) {
	const invalid = "parameters must be an array of null, boolean, number, or string values"
	// The SDK preserves the original argument bytes for requests received over
	// either transport. Decode only the bind parameters with UseNumber: the
	// generic SDK argument map has already rounded integers larger than 2^53.
	if raw, ok := request.GetRawArguments().(json.RawMessage); ok {
		var arguments struct {
			Parameters json.RawMessage `json:"parameters"`
		}
		if err := json.Unmarshal(raw, &arguments); err != nil {
			return nil, errors.New(invalid)
		}
		if len(arguments.Parameters) == 0 {
			return nil, nil
		}
		decoder := json.NewDecoder(bytes.NewReader(arguments.Parameters))
		decoder.UseNumber()
		var parameters []interface{}
		if err := decoder.Decode(&parameters); err != nil {
			return nil, errors.New(invalid)
		}
		return parameters, nil
	}

	// Direct in-process callers can supply an already-decoded argument map.
	raw, ok := request.GetArguments()["parameters"]
	if !ok || raw == nil {
		return nil, nil
	}
	parameters, ok := raw.([]interface{})
	if !ok {
		return nil, errors.New(invalid)
	}
	return parameters, nil
}

// handleFetchNextBatch handles the fetch_next_batch tool call.
func (m *MCPServer) handleFetchNextBatch(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	queryID := mcp.ParseString(request, "query_id", "")
	slug := mcp.ParseString(request, "slug", "")
	token := mcp.ParseString(request, "token", "")
	// Zero signals the service to use the session's previous effective size.
	batchSize := 0
	if _, supplied := request.GetArguments()["batch_size"]; supplied {
		batchSize = int(mcp.ParseInt(request, "batch_size", 10000))
		if batchSize <= 0 || batchSize > 10000 {
			batchSize = 10000
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()

	result, err := m.unifiedQueryService.FetchNextBatch(ctx, callerFromContext(ctx), queryID, slug, token, batchSize)
	if err != nil {
		markMCPAuthorizationError(ctx, err)
		return mcp.NewToolResultError(queryservice.SafeQueryErrorMessage(err)), nil
	}
	reportRowsReturned(ctx, fetchQueryRowsReturned(result))
	jsonResp, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal response: %w", err)
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{mcp.NewTextContent(string(jsonResp))},
	}, nil
}

// handleGetDataSourceInfo handles the get_data_source_info tool call
func (m *MCPServer) handleGetDataSourceInfo(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	// Extract parameters from the request
	datasourceID := mcp.ParseString(request, "datasource_id", "")

	// Get the data source from the repository
	dataSource, err := m.datasourceRepo.GetByID(ctx, datasourceID)
	caller := callerFromContext(ctx)
	if err != nil || !caller.CanRead(dataSource) {
		// Keep missing and forbidden IDs indistinguishable to non-admin users.
		return mcp.NewToolResultError("data source not found or access denied"), nil
	}

	info := map[string]interface{}{
		"id":               dataSource.ID,
		"name":             dataSource.Name,
		"type":             dataSource.Type,
		"status":           dataSource.Status, // Use Status instead of Description/Enabled
		"shared_read_only": dataSource.SharedReadOnly,
		"created_at":       dataSource.CreatedAt,
		"updated_at":       dataSource.UpdatedAt,
	}
	if !dataSource.SharedReadOnly || caller == nil || caller.IsAdmin() {
		info["host"] = model.PublicDataSourceHost(dataSource.Config.Host)
		info["port"] = dataSource.Config.Port
		info["database"] = dataSource.Config.Database
	}

	jsonResp, err := json.Marshal(info)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal response: %w", err)
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.NewTextContent(string(jsonResp)),
		},
	}, nil
}

// handleValidateSQLQuery handles the validate_sql_query tool call
func (m *MCPServer) handleValidateSQLQuery(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	// Extract parameters from the request
	datasourceID := mcp.ParseString(request, "datasource_id", "")
	sql := mcp.ParseString(request, "sql", "")
	sourceDialect := mcp.ParseString(request, "source_dialect", "") // Optional source dialect

	// The query service translates the SQL for validation when a source dialect is set.
	// Create a basic query request for validation
	req := &model.QueryRequest{
		DataSourceID:  datasourceID,
		SQL:           sql,
		SourceDialect: sourceDialect, // Pass the source dialect for reference
	}

	// Validate the query using the unified query service
	err := m.unifiedQueryService.ValidateQuery(ctx, callerFromContext(ctx), req)
	if err != nil {
		markMCPAuthorizationError(ctx, err)
		response := map[string]interface{}{
			"valid": false,
			"error": queryservice.SafeQueryErrorMessage(err),
		}

		jsonResp, err := json.Marshal(response)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal response: %w", err)
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{
				mcp.NewTextContent(string(jsonResp)),
			},
		}, nil
	}

	response := map[string]interface{}{
		"valid": true,
		"sql":   sql,
	}

	jsonResp, err := json.Marshal(response)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal response: %w", err)
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.NewTextContent(string(jsonResp)),
		},
	}, nil
}

func markMCPAuthorizationError(ctx context.Context, err error) {
	if errors.Is(err, security.ErrDataSourceAccessDenied) {
		auditlog.MarkDecision(ctx, auditlog.DecisionDeny, "datasource_access_denied")
	} else if errors.Is(err, security.ErrTableAccessDenied) {
		auditlog.MarkDecision(ctx, auditlog.DecisionDeny, "table_access_denied")
	} else if errors.Is(err, security.ErrTablePolicyUnavailable) {
		auditlog.MarkDecision(ctx, auditlog.DecisionError, "table_policy_unavailable")
	}
}

func isPrestoFamily(databaseType model.DatabaseType) bool {
	return databaseType == model.DatabaseTypeTrino || databaseType == model.DatabaseTypePresto || databaseType == model.DatabaseTypeOpenLooKeng
}

// handleListTables handles the list_tables tool call
func (m *MCPServer) handleListTables(ctx context.Context, request mcp.CallToolRequest) (out *mcp.CallToolResult, returnErr error) {
	// Extract parameters from the request
	datasourceID := mcp.ParseString(request, "datasource_id", "")

	// First, get the data source to determine its type
	dataSource, err := m.datasourceRepo.GetByID(ctx, datasourceID)
	caller := callerFromContext(ctx)
	if err != nil || !caller.CanRead(dataSource) {
		return mcp.NewToolResultError("data source not found or access denied"), nil
	}
	if dataSource.Status != model.DataSourceStatusActive {
		return mcp.NewToolResultError("data source is not active"), nil
	}
	ctx, check, err := m.tableAuthorizer.BindAccess(ctx, caller, dataSource)
	if err != nil {
		markMCPAuthorizationError(ctx, err)
		return mcp.NewToolResultError("table metadata is unavailable or access is denied"), nil
	}
	if check != nil {
		defer func() {
			if out != nil && !out.IsError && returnErr == nil {
				if denied := check.Confirm(ctx); denied != nil {
					markMCPAuthorizationError(ctx, denied)
					out = mcp.NewToolResultError("table metadata is unavailable or access is denied")
				}
			}
		}()
	}
	tablePolicyEnabled := m.tableAuthorizer != nil && m.tableAuthorizer.Enabled()
	csvObjectSource := dataSource.Type == model.DatabaseTypeMinIOCSV || dataSource.Type == model.DatabaseTypeS3CSV || dataSource.Type == model.DatabaseTypeGCSCSV
	// ClickHouse metadata is read through the configured metadata extractor.
	// Its system catalog is not user SQL and must not pass through the generic
	// query validator used by the legacy list-tables fallback.
	clickHouseSource := dataSource.Type == model.DatabaseTypeClickHouse
	if tablePolicyEnabled || csvObjectSource || clickHouseSource {
		lister, ok := m.tableDescriber.(TableLister)
		if !ok {
			return mcp.NewToolResultError("table metadata is unavailable or access is denied"), nil
		}
		identities, err := lister.ListTables(ctx, datasourceID)
		if err != nil {
			return mcp.NewToolResultError("table metadata is unavailable or access is denied"), nil
		}
		visible := identities
		if tablePolicyEnabled {
			references := make([]sqlanalysis.TableReference, 0, len(identities))
			for _, identity := range identities {
				if identity.Catalog == "" && isPrestoFamily(dataSource.Type) {
					identity.Catalog = dataSource.Config.Database
				}
				references = append(references, sqlanalysis.TableReference{
					Catalog: identity.Catalog, Schema: identity.Schema, Table: identity.Name, Unqualified: identity.Schema == "",
				})
			}
			allowed, err := m.tableAuthorizer.FilterReferences(ctx, caller, dataSource, references, security.TablePermissionMetadata)
			if err != nil {
				markMCPAuthorizationError(ctx, err)
				if errors.Is(err, security.ErrTablePolicyUnavailable) {
					return mcp.NewToolResultError("table policy is stale; retry after replica synchronization"), nil
				}
				return mcp.NewToolResultError("table metadata is unavailable or access is denied"), nil
			}
			allowedKeys := make(map[string]struct{}, len(allowed))
			for _, reference := range allowed {
				allowedKeys[reference.Catalog+"\x00"+reference.Schema+"\x00"+reference.Table] = struct{}{}
			}
			visible = make([]metadata.TableIdentity, 0, len(allowed))
			for _, identity := range identities {
				if identity.Catalog == "" && isPrestoFamily(dataSource.Type) {
					identity.Catalog = dataSource.Config.Database
				}
				schemaName := identity.Schema
				if schemaName == "" && !csvObjectSource {
					schemaName = dataSource.Config.Schema
					if schemaName == "" {
						switch dataSource.Type {
						case model.DatabaseTypeMySQL, model.DatabaseTypeMariaDB, model.DatabaseTypeTiDB, model.DatabaseTypeOceanBaseMySQL, model.DatabaseTypeTDSQL, model.DatabaseTypeGaussDBMySQL, model.DatabaseTypeGBase8s, model.DatabaseTypeGBase8t:
							schemaName = dataSource.Config.Database
						}
					}
				}
				if _, ok := allowedKeys[identity.Catalog+"\x00"+schemaName+"\x00"+identity.Name]; ok {
					identity.Schema = schemaName
					visible = append(visible, identity)
				}
			}
		}
		entries := make([]*[]interface{}, 0, len(visible))
		for _, identity := range visible {
			row := []interface{}{identity.Name}
			entries = append(entries, &row)
		}
		response := &model.FetchQueryResponse{
			Columns:    []model.ColumnInfo{{Name: "table_name", Type: model.TypeString}},
			Entries:    entries,
			TotalCount: len(visible),
		}
		// Preserve the original columns and entries for existing clients. The
		// identities are filtered by the same policy and are positional peers of
		// those entries, including for schema-less object tables.
		filteredIdentities := make([]metadata.TableIdentity, len(visible))
		copy(filteredIdentities, visible)
		// FetchQueryResponse has a custom MarshalJSON method; embedding the
		// original type would swallow the added identity field.
		type tableFetchResponse model.FetchQueryResponse
		jsonResp, err := json.Marshal(struct {
			*tableFetchResponse
			TableIdentities []metadata.TableIdentity `json:"table_identities"`
		}{tableFetchResponse: (*tableFetchResponse)(response), TableIdentities: filteredIdentities})
		if err != nil {
			return nil, fmt.Errorf("failed to marshal response: %w", err)
		}
		return &mcp.CallToolResult{Content: []mcp.Content{mcp.NewTextContent(string(jsonResp))}}, nil
	}

	// For now, we'll execute a query to list tables based on the database type
	// This is a simplified approach - in a real implementation, you'd want more robust table discovery
	var sql string
	var parameters []interface{}
	dbType := dataSource.Type
	switch dbType {
	case "mysql", "mariadb", "tidb", "oceanbase_mysql", "tdsql", "gbase_8t":
		sql = "SELECT table_name FROM information_schema.tables WHERE table_schema = DATABASE()"
	case "clickhouse":
		sql = "SELECT name AS table_name FROM system.tables WHERE database = currentDatabase()"
	case "postgres", "postgresql", "opengauss", "gaussdb_postgres", "kingbasees", "oscar":
		// PostgreSQL schema names are values, not SQL fragments. Keep the
		// historical public default when no source schema is configured.
		schema := dataSource.Config.Schema
		if schema == "" {
			schema = "public"
		}
		sql = "SELECT table_name FROM information_schema.tables WHERE table_schema = $1"
		parameters = []interface{}{schema}
	case "oracle":
		sql = "SELECT table_name FROM user_tables"
	case "sqlserver":
		sql = "SELECT TABLE_NAME FROM INFORMATION_SCHEMA.TABLES WHERE TABLE_TYPE = 'BASE TABLE'"
	default:
		// Generic approach - try to use information_schema which is common among many databases
		sql = "SELECT table_name FROM information_schema.tables WHERE table_schema NOT IN ('information_schema', 'pg_catalog', 'sys')"
	}

	req := &model.FetchQueryRequest{
		DataSourceID: datasourceID,
		SQL:          sql,
		Parameters:   parameters,
		BatchSize:    1000, // Limit the number of tables returned
		Timeout:      30,
	}

	// Attribute remote query history to the authenticated user; stdio stays in
	// the shared local "mcp" bucket.
	ctx = queryservice.WithQueryUser(ctx, queryUserFromContext(ctx))
	result, err := m.unifiedQueryService.FetchQuery(ctx, caller, req)
	if err != nil {
		return mcp.NewToolResultError(queryservice.SafeQueryErrorMessage(err)), nil
	}

	// Convert result to JSON for response
	jsonResp, err := json.Marshal(result)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal response: %w", err)
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.NewTextContent(string(jsonResp)),
		},
	}, nil
}

// handleDescribeTable handles the describe_table tool call. It returns the
// metadata of one table — column names, database types, and nullability —
// without ever returning table rows or data-source credentials (#184).
func (m *MCPServer) handleDescribeTable(ctx context.Context, request mcp.CallToolRequest) (out *mcp.CallToolResult, returnErr error) {
	datasourceID := mcp.ParseString(request, "datasource_id", "")
	tableName := mcp.ParseString(request, "table_name", "")
	requestedSchema := mcp.ParseString(request, "schema", "")

	if m.tableDescriber == nil {
		return mcp.NewToolResultError("table metadata is not available on this server"), nil
	}
	if tableName == "" {
		return mcp.NewToolResultError("table_name is required"), nil
	}

	// Keep missing and forbidden IDs indistinguishable to non-admin callers,
	// matching list_tables and get_data_source_info.
	dataSource, err := m.datasourceRepo.GetByID(ctx, datasourceID)
	caller := callerFromContext(ctx)
	if err != nil || !caller.CanRead(dataSource) {
		return mcp.NewToolResultError("data source not found or access denied"), nil
	}

	// Metadata extraction queries the source itself, so it follows the same
	// active-source policy as query execution (#118).
	if dataSource.Status != model.DataSourceStatusActive {
		return mcp.NewToolResultError(fmt.Sprintf("data source %s is not active", datasourceID)), nil
	}

	ctx, check, err := m.tableAuthorizer.BindAccess(ctx, caller, dataSource)
	if err != nil {
		markMCPAuthorizationError(ctx, err)
		return mcp.NewToolResultError("table not found or access denied"), nil
	}
	if check != nil {
		defer func() {
			if out != nil && !out.IsError && returnErr == nil {
				if denied := check.Confirm(ctx); denied != nil {
					markMCPAuthorizationError(ctx, denied)
					out = mcp.NewToolResultError("table not found or access denied")
				}
			}
		}()
	}
	var table *metadata.TableSchema
	tablePolicyEnabled := m.tableAuthorizer != nil && m.tableAuthorizer.Enabled()
	authorizedTable := sqlanalysis.TableReference{}
	if tablePolicyEnabled {
		reference := sqlanalysis.TableReference{Schema: requestedSchema, Table: tableName, Unqualified: requestedSchema == ""}
		references, authErr := m.tableAuthorizer.FilterReferences(ctx, caller, dataSource, []sqlanalysis.TableReference{reference}, security.TablePermissionMetadata)
		if authErr != nil {
			markMCPAuthorizationError(ctx, authErr)
			if errors.Is(authErr, security.ErrTablePolicyUnavailable) {
				return mcp.NewToolResultError("table policy is stale; retry after replica synchronization"), nil
			}
			return mcp.NewToolResultError("table not found or access denied"), nil
		}
		if len(references) != 1 {
			return mcp.NewToolResultError("table not found or access denied"), nil
		}
		authorizedTable = references[0]
		if qualified, ok := m.tableDescriber.(SchemaQualifiedTableDescriber); ok {
			table, err = qualified.ExtractTableSchemaInSchema(ctx, datasourceID, references[0].Schema, tableName)
		} else if references[0].Schema == "" {
			table, err = m.tableDescriber.ExtractTableSchema(ctx, datasourceID, tableName)
		} else {
			return mcp.NewToolResultError("table metadata is unavailable or access is denied"), nil
		}
	} else if requestedSchema == "" {
		table, err = m.tableDescriber.ExtractTableSchema(ctx, datasourceID, tableName)
	} else if qualified, ok := m.tableDescriber.(SchemaQualifiedTableDescriber); ok {
		// The same identity the enabled path enforces: an explicit schema
		// resolves the table there, never through unique-name fallback (#258).
		table, err = qualified.ExtractTableSchemaInSchema(ctx, datasourceID, requestedSchema, tableName)
	} else {
		return mcp.NewToolResultError("table metadata is unavailable or access is denied"), nil
	}
	if err != nil {
		switch {
		case errors.Is(err, metadata.ErrSchemaDiscoveryUnsupported):
			return mcp.NewToolResultError(fmt.Sprintf("schema discovery is not supported for data source type %s", dataSource.Type)), nil
		case errors.Is(err, metadata.ErrTableNotFound):
			return mcp.NewToolResultError(fmt.Sprintf("table %q not found in data source %s; call list_tables to see the available tables", tableName, datasourceID)), nil
		default:
			return mcp.NewToolResultError("failed to describe the table; check the data source connection and retry"), nil
		}
	}

	var readableColumns []string
	if tablePolicyEnabled && table != nil {
		columnNames := make([]string, 0, len(table.Columns))
		for _, column := range table.Columns {
			columnNames = append(columnNames, column.Name)
		}
		visibleColumns, restricted, filterErr := m.tableAuthorizer.FilterColumns(ctx, caller, dataSource, authorizedTable, columnNames, security.TablePermissionMetadata)
		if filterErr != nil {
			markMCPAuthorizationError(ctx, filterErr)
			if errors.Is(filterErr, security.ErrTablePolicyUnavailable) {
				return mcp.NewToolResultError("table policy is stale; retry after replica synchronization"), nil
			}
			return mcp.NewToolResultError("table not found or access denied"), nil
		}
		// Use only metadata-visible names as candidates. A read grant on a
		// hidden column must never cause that name to be disclosed here.
		readable, _, readErr := m.tableAuthorizer.FilterColumns(ctx, caller, dataSource, authorizedTable, visibleColumns, security.TablePermissionRead)
		if readErr != nil && !errors.Is(readErr, security.ErrTableAccessDenied) {
			markMCPAuthorizationError(ctx, readErr)
			if errors.Is(readErr, security.ErrTablePolicyUnavailable) {
				return mcp.NewToolResultError("table policy is stale; retry after replica synchronization"), nil
			}
			return mcp.NewToolResultError("table metadata is unavailable or access is denied"), nil
		}
		// Metadata-only callers get [] rather than a missing or null hint.
		readableColumns = []string{}
		if readErr == nil && len(readable) != 0 {
			readableColumns = readable
		}
		if restricted {
			// The describer may reuse its result for other subjects.
			scoped := *table
			table = &scoped
			visible := make(map[string]struct{}, len(visibleColumns))
			for _, name := range visibleColumns {
				visible[name] = struct{}{}
			}
			columns := make([]metadata.ColumnSchema, 0, len(visibleColumns))
			for _, column := range table.Columns {
				if _, ok := visible[column.Name]; ok {
					columns = append(columns, column)
				}
			}
			table.Columns = columns
			table.PrimaryKey = filterVisibleNames(table.PrimaryKey, visible)
			indexes := make([]metadata.IndexSchema, 0, len(table.Indexes))
			for _, index := range table.Indexes {
				if len(index.Columns) > 0 && allNamesVisible(index.Columns, visible) {
					index.Name = "" // Index names are arbitrary and may embed hidden column names.
					indexes = append(indexes, index)
				}
			}
			table.Indexes = indexes
			// Foreign keys include remote table and column names, which this
			// table's metadata grant cannot authorize. Arbitrary properties may
			// also encode hidden schema details, so omit both under column policy.
			table.ForeignKeys = nil
			table.Properties = nil
		}
	}

	// Identify the data source and table in the result so agents can tie the
	// columns back to a concrete source (#184 acceptance).
	response := map[string]interface{}{
		"datasource_id": datasourceID,
		"table":         table,
	}
	if readableColumns != nil {
		response["readable_columns"] = readableColumns
		if len(readableColumns) > 0 && m.tableAuthorizer.HasRowRules(ctx, datasourceID) {
			response["row_filter_enforced"] = true
		}
	}

	jsonResp, err := json.Marshal(response)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal response: %w", err)
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.NewTextContent(string(jsonResp)),
		},
	}, nil
}

func filterVisibleNames(names []string, visible map[string]struct{}) []string {
	filtered := make([]string, 0, len(names))
	for _, name := range names {
		if _, ok := visible[name]; ok {
			filtered = append(filtered, name)
		}
	}
	return filtered
}

func allNamesVisible(names []string, visible map[string]struct{}) bool {
	for _, name := range names {
		if _, ok := visible[name]; !ok {
			return false
		}
	}
	return true
}

// handleTranslateSQL handles the translate_sql tool call
func (m *MCPServer) handleTranslateSQL(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	// Extract parameters from the request
	sql := mcp.ParseString(request, "sql", "")
	sourceDialect := mcp.ParseString(request, "source_dialect", "")
	targetDialect := mcp.ParseString(request, "target_dialect", "")

	if sql == "" {
		return nil, fmt.Errorf("SQL parameter is required")
	}
	if sourceDialect == "" {
		return nil, fmt.Errorf("source_dialect parameter is required")
	}
	if targetDialect == "" {
		return nil, fmt.Errorf("target_dialect parameter is required")
	}
	if !m.sqlTranslator.Enabled() {
		return nil, sql_translator.ErrSQLTranslationDisabled
	}
	if !m.sqlTranslator.SupportsPublicDialect(sourceDialect) {
		return nil, fmt.Errorf("unsupported source dialect")
	}
	if !m.sqlTranslator.SupportsPublicDialect(targetDialect) {
		return nil, fmt.Errorf("unsupported target dialect")
	}

	// Translate the SQL
	translatedSQL, err := m.sqlTranslator.TranslateQueryContext(ctx, sql, sourceDialect, targetDialect)
	if err != nil {
		return nil, fmt.Errorf("failed to translate SQL: %w", err)
	}

	response := map[string]interface{}{
		"original_sql":   sql,
		"source_dialect": sourceDialect,
		"target_dialect": targetDialect,
		"translated_sql": translatedSQL,
	}

	jsonResp, err := json.Marshal(response)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal response: %w", err)
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.NewTextContent(string(jsonResp)),
		},
	}, nil
}

// handleListSupportedDialects handles the list_supported_dialects tool call
func (m *MCPServer) handleListSupportedDialects(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	// Get supported dialects
	supportedDialects := m.sqlTranslator.GetSupportedDialects()

	response := map[string]interface{}{
		"supported_dialects": supportedDialects,
		"count":              len(supportedDialects),
	}

	jsonResp, err := json.Marshal(response)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal response: %w", err)
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			mcp.NewTextContent(string(jsonResp)),
		},
	}, nil
}

// StartStdio starts the MCP server using stdio transport
func (m *MCPServer) StartStdio() error {
	return server.ServeStdio(m.server)
}

// Stop stops the MCP server
func (m *MCPServer) Stop() {
	// MCP server doesn't expose a stop method in the current API
	// This is a placeholder for future implementation
}
