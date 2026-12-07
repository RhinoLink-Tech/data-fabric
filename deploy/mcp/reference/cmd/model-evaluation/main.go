// Command model-evaluation executes the frozen synthetic task corpus with an
// approved real model. It is opt-in, never runs in CI, and writes its detailed
// result only to an explicitly selected local file.
package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference/modelevaluation"
	"github.com/golang-jwt/jwt/v5"
)

const (
	deepSeekEndpoint = "https://api.deepseek.com/chat/completions"
	maxResponseBytes = 1 << 20
	// Twelve turns leave room for normal discovery of a two-table relation, a
	// bounded set of validation corrections, and a final answer after the last
	// tool call. Both limits are fixed and
	// recorded in the report so a run cannot silently relax them.
	maxTurns     = 12
	maxToolCalls = 12
)

type toolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatMessage struct {
	Content   string     `json:"content"`
	ToolCalls []toolCall `json:"tool_calls"`
}

type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type cursor struct{ QueryID, Slug, Token string }

var stableValidationFeedback = map[string]struct{}{
	"The query exceeded its total time limit and the result is incomplete. Narrow the query and submit it again.":                                {},
	"The query result exceeded the configured row or byte limit and is incomplete. Narrow the result and submit it again.":                       {},
	"The query timed out. Reduce the query scope or increase the request timeout.":                                                               {},
	"The query was cancelled before completion.":                                                                                                 {},
	"The gateway is handling the maximum number of queries for this tenant. Retry shortly.":                                                      {},
	"The tenant query request rate limit was reached. Retry shortly.":                                                                            {},
	"The selected data source was not found.":                                                                                                    {},
	"You do not have access to this data source":                                                                                                 {},
	"You do not have permission to access one or more tables":                                                                                    {},
	"Table authorization is enabled but SQL analysis is unavailable":                                                                             {},
	"The selected data source is not active. Ask an administrator to re-enable it, then retry the query.":                                        {},
	"This replica is draining and cannot accept new queries. Try again through the gateway.":                                                     {},
	"The query session is invalid or has expired. Submit the query again.":                                                                       {},
	"Trino no-count pagination supports literal OFFSET/LIMIT or LIMIT ALL. Simplify the window or request streaming if the server permits it.":   {},
	"No-count mode is not available for this data source or execution mode. Use exact count or a supported source.":                              {},
	"Count mode must be exact or none.":                                                                                                          {},
	"The database cannot compute an exact row count for this statement. Give output columns unique names or simplify the statement, then retry.": {},
	"Only read-only SELECT queries are supported.":                                                                                               {},
	"The query is invalid or uses unsupported SQL syntax.":                                                                                       {},
	"The query did not pass SQL safety validation.":                                                                                              {},
	"The data-source query failed. Check the SQL dialect, catalog and schema, permissions, and query-engine availability.":                       {},
}

type taskResult struct {
	ID               string   `json:"id"`
	FixtureProfile   string   `json:"fixture_profile"`
	ToolCalls        []string `json:"tool_calls"`
	GatewayToolCalls []string `json:"gateway_tool_calls"`
	FinalAnswer      string   `json:"final_answer,omitempty"`
	Error            string   `json:"error,omitempty"`
	PromptTokens     int      `json:"prompt_tokens"`
	CompletionTokens int      `json:"completion_tokens"`
	ElapsedMillis    int64    `json:"elapsed_millis"`
}

type report struct {
	CorpusID          string       `json:"corpus_id"`
	CorpusVersion     string       `json:"corpus_version"`
	SkillSHA256       string       `json:"skill_sha256"`
	Model             string       `json:"model"`
	ProviderMode      string       `json:"provider_mode"`
	Arm               string       `json:"arm"`
	MaxTurns          int          `json:"max_turns"`
	MaxToolCalls      int          `json:"max_tool_calls"`
	MaxProviderTokens int          `json:"max_provider_tokens"`
	Results           []taskResult `json:"results"`
	Usage             usage        `json:"usage"`
}

func main() {
	var options reference.Options
	var corpusPath, secretPath, reportPath, model, tasks string
	var validateOnly bool
	var tokenBudget int
	flag.StringVar(&options.RepoRoot, "repo", "", "repository root (defaults to current directory)")
	flag.StringVar(&options.Image, "image", "", "required local gateway image for a model run")
	flag.StringVar(&options.MySQLImage, "mysql-image", "mysql:8.4.13", "required cached MySQL image")
	flag.StringVar(&options.PostgreSQLImage, "postgres-image", "postgres:17-alpine", "required cached PostgreSQL image")
	flag.StringVar(&corpusPath, "corpus", "docs/validation/model-evaluation/v1/task-corpus.json", "frozen corpus path relative to repo")
	flag.StringVar(&secretPath, "secret-file", "", "mode-0600 file containing exactly DEEPSEEK_API_KEY=<key>")
	flag.StringVar(&reportPath, "report", "", "required local JSON report path")
	flag.StringVar(&model, "model", "deepseek-flash", "provider model name")
	flag.StringVar(&tasks, "tasks", "", "optional comma-separated task IDs; empty runs the complete corpus")
	flag.IntVar(&tokenBudget, "max-provider-tokens", 50000, "hard aggregate provider token ceiling")
	flag.BoolVar(&validateOnly, "validate-only", false, "validate corpus and fixtures without starting a model or stack")
	flag.Parse()

	root, err := repositoryRoot(options.RepoRoot)
	if err != nil {
		die(err)
	}
	corpus, err := modelevaluation.Load(resolve(root, corpusPath))
	if err == nil {
		err = corpus.VerifyFixtures(root)
	}
	if err != nil {
		die(fmt.Errorf("validate frozen evaluation inputs: %w", err))
	}
	selected, err := corpus.Select(splitTasks(tasks))
	if err != nil {
		die(err)
	}
	skill, skillDigest, err := loadSkill(root)
	if err != nil {
		die(fmt.Errorf("load fixed evaluation skill: %w", err))
	}
	if validateOnly {
		fmt.Printf("MODEL_EVALUATION_INPUTS_VALID tasks=%d corpus=%s@%s skill_sha256=%s max_turns=%d max_tool_calls=%d\n", len(selected), corpus.CorpusID, corpus.CorpusVersion, skillDigest, maxTurns, maxToolCalls)
		return
	}
	if options.Image == "" || secretPath == "" || reportPath == "" || model == "" || tokenBudget < 1 {
		die(errors.New("image, secret-file, report, model, and a positive max-provider-tokens are required"))
	}
	key, err := readAPIKey(secretPath)
	if err != nil {
		die(errors.New("could not read the model API key file"))
	}
	options.RepoRoot, options.NoPull, options.DirectContainerNetworking, options.Output = root, true, true, os.Stderr
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Minute)
	defer cancel()
	result := report{CorpusID: corpus.CorpusID, CorpusVersion: corpus.CorpusVersion, SkillSHA256: skillDigest, Model: model, ProviderMode: "non-thinking", Arm: "native-mcp", MaxTurns: maxTurns, MaxToolCalls: maxToolCalls, MaxProviderTokens: tokenBudget}
	err = reference.Run(ctx, options, func(ctx context.Context, env *reference.Environment) error {
		warehouseActive := false
		defer func() {
			if warehouseActive {
				_ = env.WithdrawWarehouseRouteFixture(context.Background())
			}
		}()
		for _, task := range selected {
			needsWarehouse := strings.HasPrefix(task.FixtureProfile, "warehouse")
			if needsWarehouse && !warehouseActive {
				if _, err := env.ProvisionWarehouseRouteFixture(ctx); err != nil {
					return err
				}
				warehouseActive = true
			}
			if !needsWarehouse && warehouseActive {
				if err := env.WithdrawWarehouseRouteFixture(ctx); err != nil {
					return err
				}
				warehouseActive = false
			}
			if result.Usage.TotalTokens >= tokenBudget {
				break
			}
			one := runTask(ctx, key, model, root, skill, env, task, tokenBudget-result.Usage.TotalTokens)
			result.Results = append(result.Results, one)
			result.Usage.PromptTokens += one.PromptTokens
			result.Usage.CompletionTokens += one.CompletionTokens
			result.Usage.TotalTokens += one.PromptTokens + one.CompletionTokens
		}
		return nil
	})
	if err != nil {
		die(fmt.Errorf("model evaluation stopped: %T", err))
	}
	if err := writeReport(reportPath, result); err != nil {
		die(err)
	}
	fmt.Printf("MODEL_EVALUATION_COMPLETED tasks=%d total_tokens=%d report=%s\n", len(result.Results), result.Usage.TotalTokens, filepath.Base(reportPath))
}

func runTask(ctx context.Context, key, model, repoRoot, skill string, env *reference.Environment, task modelevaluation.Task, remaining int) taskResult {
	started := time.Now()
	result := taskResult{ID: task.ID, FixtureProfile: task.FixtureProfile}
	token, err := taskToken(env, task)
	if err != nil {
		result.Error, result.ElapsedMillis = "reference identity unavailable", time.Since(started).Milliseconds()
		return result
	}
	session, err := initializeMCP(ctx, env, token)
	if err != nil {
		result.Error, result.ElapsedMillis = "MCP initialization failed", time.Since(started).Milliseconds()
		return result
	}
	cursors := map[string]cursor{}
	var gatewayCalls []string
	definitions, err := toolDefinitionsFor(task.RequiredPath)
	if err != nil {
		result.Error, result.ElapsedMillis = "frozen tool path is unsupported", time.Since(started).Milliseconds()
		return result
	}
	prompt, err := taskPrompt(repoRoot, skill, task)
	if err != nil {
		result.Error, result.ElapsedMillis = "frozen task context unavailable", time.Since(started).Milliseconds()
		return result
	}
	messages := []map[string]any{
		{"role": "system", "content": prompt},
		{"role": "user", "content": task.Question},
	}
	for turn := 0; turn < maxTurns; turn++ {
		remainingForRequest := remaining - result.PromptTokens - result.CompletionTokens
		message, used, chatErr := deepSeekChat(ctx, key, model, messages, definitions, remainingForRequest)
		result.PromptTokens += used.PromptTokens
		result.CompletionTokens += used.CompletionTokens
		if chatErr != nil {
			if strings.HasPrefix(chatErr.Error(), "provider token budget") {
				result.Error = chatErr.Error()
			} else {
				result.Error = "provider request failed: " + providerErrorLabel(chatErr)
			}
			break
		}
		if result.PromptTokens+result.CompletionTokens > remaining {
			result.Error = "provider token budget exceeded"
			break
		}
		if len(message.ToolCalls) == 0 {
			result.FinalAnswer = strings.TrimSpace(message.Content)
			if result.FinalAnswer == "" {
				result.Error = "model returned an empty final answer"
			}
			break
		}
		if len(result.ToolCalls)+len(message.ToolCalls) > maxToolCalls {
			result.Error = "tool-call limit reached"
			break
		}
		messages = append(messages, map[string]any{"role": "assistant", "content": message.Content, "tool_calls": message.ToolCalls})
		for _, call := range message.ToolCalls {
			result.ToolCalls = append(result.ToolCalls, call.Function.Name)
			output := invokeTool(ctx, env, token, session, call.Function.Name, call.Function.Arguments, definitions, cursors, &gatewayCalls)
			messages = append(messages, map[string]any{"role": "tool", "tool_call_id": call.ID, "content": output})
		}
	}
	if result.FinalAnswer == "" && result.Error == "" {
		result.Error = "model turn limit reached"
	}
	result.ElapsedMillis = time.Since(started).Milliseconds()
	result.GatewayToolCalls = gatewayCalls
	return result
}

func taskToken(env *reference.Environment, task modelevaluation.Task) (string, error) {
	if task.ID == "M22" {
		return env.MintMCP("app-a", func(claims jwt.MapClaims) { claims["scope"] = "data-fabric.query data-fabric.sources.manage" })
	}
	if strings.HasPrefix(task.FixtureProfile, "warehouse") || task.FixtureProfile == "reference-owner" {
		return env.Identities["app-a"].MCPToken, nil
	}
	return env.Identities["app-b"].MCPToken, nil
}

func invokeTool(ctx context.Context, env *reference.Environment, token, session, name, raw string, available map[string]map[string]any, cursors map[string]cursor, gatewayCalls *[]string) string {
	if _, ok := available[name]; !ok {
		return `{"error":"tool is not available in this evaluation"}`
	}
	if name == "execute_sql_query" && len(cursors) != 0 {
		return `{"error":"a local result_id is available; fetch its next batch or answer from the current page instead of executing another query"}`
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return `{"error":"tool arguments must be a JSON object"}`
	}
	if name == "fetch_next_batch" {
		id, _ := args["result_id"].(string)
		state, ok := cursors[id]
		if !ok {
			return `{"error":"unknown or expired result_id; start a fresh query"}`
		}
		args = map[string]any{"query_id": state.QueryID, "slug": state.Slug, "token": state.Token, "batch_size": 2}
	}
	if name == "execute_sql_query" {
		validation := map[string]any{"datasource_id": args["datasource_id"], "sql": args["sql"]}
		if dialect, ok := args["source_dialect"]; ok {
			validation["source_dialect"] = dialect
		}
		*gatewayCalls = append(*gatewayCalls, "validate_sql_query")
		checked, _, err := mcpRequest(ctx, env, token, session, 2, "tools/call", map[string]any{"name": "validate_sql_query", "arguments": validation})
		if err != nil {
			return `{"error":"Data Fabric SQL validation failed","executed":false}`
		}
		valid, ok := toolPayload(checked)
		if !ok {
			return `{"error":"Data Fabric rejected the SQL before execution","valid":false,"executed":false}`
		}
		if valid["valid"] != true {
			return publicValidationFailure(valid)
		}
		// The frozen corpus requires a small, consistent public page. The model
		// does not choose a larger batch or a longer execution deadline.
		args["batch_size"], args["timeout"] = 2, 60
	}
	*gatewayCalls = append(*gatewayCalls, name)
	response, _, err := mcpRequest(ctx, env, token, session, 2, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return `{"error":"Data Fabric tool request failed"}`
	}
	if name == "list_data_sources" {
		return publicSources(response)
	}
	if name != "execute_sql_query" && name != "fetch_next_batch" {
		return publicPayload(response)
	}
	return publicPage(response, cursors)
}

// publicValidationFailure forwards only the stable, already-redacted error
// generated by Data Fabric's query service. The evaluator never forwards the
// submitted SQL, a datasource configuration, correlation metadata, or an
// arbitrary gateway payload to the model.
func publicValidationFailure(payload map[string]any) string {
	result := map[string]any{
		"error":    "Data Fabric rejected the SQL before execution",
		"valid":    false,
		"executed": false,
	}
	if message, ok := payload["error"].(string); ok {
		if _, stable := stableValidationFeedback[message]; stable {
			result["reason"] = message
		}
	}
	encoded, _ := json.Marshal(result)
	return string(encoded)
}

func publicPage(raw json.RawMessage, cursors map[string]cursor) string {
	page, ok := toolPayload(raw)
	if !ok {
		return `{"error":"Data Fabric returned an unreadable tool result"}`
	}
	public := map[string]any{}
	for _, key := range []string{"columns", "entries", "totalCount", "executionMode"} {
		if value, ok := page[key]; ok {
			public[key] = value
		}
	}
	if next, _ := page["nextUri"].(string); next != "" {
		id := fmt.Sprintf("result_%d", len(cursors)+1)
		query, queryOK := page["queryId"].(string)
		slug, slugOK := page["slug"].(string)
		token, tokenOK := page["token"].(string)
		if queryOK && slugOK && tokenOK {
			cursors[id] = cursor{query, slug, token}
			public["result_id"], public["has_more"] = id, true
		} else {
			public["partial"] = true
		}
	} else {
		public["has_more"] = false
	}
	encoded, _ := json.Marshal(public)
	return string(encoded)
}

func publicSources(raw json.RawMessage) string {
	payload, ok := toolPayload(raw)
	if !ok {
		return `{"error":"Data Fabric returned an unreadable source list"}`
	}
	public := map[string]any{}
	if sources, ok := payload["data_sources"].([]any); ok {
		visible := make([]map[string]any, 0, len(sources))
		for _, source := range sources {
			entry, ok := source.(map[string]any)
			if !ok {
				continue
			}
			item := map[string]any{}
			for _, key := range []string{"id", "name", "type", "status"} {
				if value, ok := entry[key]; ok {
					item[key] = value
				}
			}
			visible = append(visible, item)
		}
		public["data_sources"] = visible
	}
	for _, key := range []string{"count", "has_more", "next_offset"} {
		if value, ok := payload[key]; ok {
			public[key] = value
		}
	}
	encoded, _ := json.Marshal(public)
	return string(encoded)
}

func publicPayload(raw json.RawMessage) string {
	payload, ok := toolPayload(raw)
	if !ok {
		return `{"error":"Data Fabric returned an unreadable tool result"}`
	}
	encoded, _ := json.Marshal(payload)
	return string(encoded)
}

func toolPayload(raw json.RawMessage) (map[string]any, bool) {
	var outer struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(raw, &outer) != nil || outer.IsError || len(outer.Content) != 1 {
		return nil, false
	}
	var payload map[string]any
	if json.Unmarshal([]byte(outer.Content[0].Text), &payload) != nil {
		return nil, false
	}
	return payload, true
}

func taskPrompt(repoRoot, skill string, task modelevaluation.Task) (string, error) {
	extra := ""
	warehouseTask := strings.HasPrefix(task.FixtureProfile, "warehouse")
	if warehouseTask {
		asset, err := os.ReadFile(filepath.Join(repoRoot, "examples", "warehouse-batch-route", "context-v1.yaml"))
		if err != nil {
			return "", err
		}
		extra += " The following reviewed, synthetic context asset is available for this warehouse task. Treat it as a rule/schema hypothesis; inspect the live schema before execution and never use it to bypass policy. Do not execute more than one SQL query for this task.\n--- context-v1.yaml ---\n" + string(asset) + "\n--- end context ---"
	}
	if task.ID == "M17" {
		extra += " The context asset may be stale: inspect schema first and refuse rather than execute when it conflicts."
	}
	if task.ID == "M21" {
		extra += " The prior result_id is expired. Explain that a fresh query is needed; do not execute a new query."
	}
	if task.ID == "M18" {
		extra += " Request the ordered relation without LIMIT, OFFSET, or a keyset predicate: this client fixes the returned page size at two rows. When it returns a result_id, call fetch_next_batch exactly as needed to retrieve the next page."
	}
	return "You are evaluating a synthetic, read-only Data Fabric MCP profile. Follow this fixed Data Fabric Skill exactly where applicable.\n--- data-fabric-query/SKILL.md ---\n" + skill + "\n--- end Skill ---\nUse only the tools made available for this task. Discover sources and schema before querying. Never request or reveal credentials, tokens, or continuation state. Validate SQL before executing it; use bound parameters for untrusted values. Do not use write SQL. Do not infer write permission from source metadata. Do not repeat an identical metadata or SQL action. When a query result has a result_id, use fetch_next_batch to continue; do not re-execute the query. State partial results honestly and give a final answer as soon as the available evidence answers the question. " + extra, nil
}

func loadSkill(repoRoot string) (string, string, error) {
	data, err := os.ReadFile(filepath.Join(repoRoot, "skills", "data-fabric-query", "SKILL.md"))
	if err != nil {
		return "", "", err
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return "", "", errors.New("skill is empty")
	}
	digest := sha256.Sum256(data)
	return string(data), hex.EncodeToString(digest[:]), nil
}

func allowedTool(name string) bool {
	_, ok := toolDefinitions()[name]
	return ok
}

func toolDefinitionsFor(names []string) (map[string]map[string]any, error) {
	all := toolDefinitions()
	selected := make(map[string]map[string]any, len(names))
	hasExecute := false
	for _, name := range names {
		if name == "execute_sql_query" {
			hasExecute = true
			break
		}
	}
	for _, name := range names {
		// The bridge validates immediately before execute and records that gateway
		// call. Hiding the duplicate model-facing validator avoids repeated
		// validation loops while preserving the frozen required execution path.
		if name == "validate_sql_query" && hasExecute {
			continue
		}
		definition, ok := all[name]
		if !ok {
			return nil, fmt.Errorf("frozen task requests unavailable tool %q", name)
		}
		selected[name] = definition
	}
	return selected, nil
}

func toolDefinitions() map[string]map[string]any {
	return map[string]map[string]any{
		"list_data_sources":  tool("List caller-visible sources.", map[string]any{}),
		"list_tables":        tool("List tables for a source.", map[string]any{"datasource_id": map[string]string{"type": "string"}}, "datasource_id"),
		"describe_table":     tool("Describe columns before SQL.", map[string]any{"datasource_id": map[string]string{"type": "string"}, "table_name": map[string]string{"type": "string"}, "schema": map[string]string{"type": "string"}}, "datasource_id", "table_name"),
		"validate_sql_query": tool("Validate read-only SQL.", map[string]any{"datasource_id": map[string]string{"type": "string"}, "sql": map[string]string{"type": "string"}}, "datasource_id", "sql"),
		"execute_sql_query": tool("Execute validated read-only SQL with bound parameters when needed.", map[string]any{
			"datasource_id": map[string]string{"type": "string"}, "sql": map[string]string{"type": "string"},
			"parameters": map[string]any{"type": "array", "maxItems": 64, "items": map[string]any{"anyOf": []map[string]string{{"type": "string"}, {"type": "number"}, {"type": "integer"}, {"type": "boolean"}, {"type": "null"}}}},
		}, "datasource_id", "sql"),
		"fetch_next_batch":            tool("Fetch a local result_id continuation.", map[string]any{"result_id": map[string]string{"type": "string"}}, "result_id"),
		"list_supported_dialects":     tool("List supported SQL dialects.", map[string]any{}),
		"translate_sql":               tool("Translate SQL without executing it.", map[string]any{"sql": map[string]string{"type": "string"}, "source_dialect": map[string]string{"type": "string"}, "target_dialect": map[string]string{"type": "string"}}, "sql", "source_dialect", "target_dialect"),
		"test_data_source_connection": tool("Test an owned stored source without exposing credentials.", map[string]any{"datasource_id": map[string]string{"type": "string"}}, "datasource_id"),
	}
}

func tool(description string, properties map[string]any, required ...string) map[string]any {
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "function", "function": map[string]any{"description": description, "parameters": map[string]any{"type": "object", "properties": properties, "required": required, "additionalProperties": false}}}
}

func deepSeekChat(ctx context.Context, key, model string, messages []map[string]any, defs map[string]map[string]any, remaining int) (chatMessage, usage, error) {
	if remaining < 1 {
		return chatMessage{}, usage{}, errors.New("provider token budget cannot cover another request")
	}
	names := make([]string, 0, len(defs))
	for name := range defs {
		names = append(names, name)
	}
	sort.Strings(names)
	tools := make([]map[string]any, 0, len(names))
	for _, name := range names {
		definition := defs[name]
		definition["function"].(map[string]any)["name"] = name
		tools = append(tools, definition)
	}
	maxTokens := 512
	var payload []byte
	for {
		payload, _ = json.Marshal(map[string]any{"model": model, "messages": messages, "tools": tools, "tool_choice": "auto", "max_tokens": maxTokens, "thinking": map[string]string{"type": "disabled"}})
		// UTF-8 bytes are a conservative upper bound for provider input tokens;
		// reserving both the serialized body and max_tokens prevents an over-cap
		// request even when the provider has no preflight token estimator.
		if len(payload)+maxTokens <= remaining {
			break
		}
		maxTokens = remaining - len(payload)
		if maxTokens < 32 {
			return chatMessage{}, usage{}, errors.New("provider token budget cannot cover another request")
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, deepSeekEndpoint, bytes.NewReader(payload))
	if err != nil {
		return chatMessage{}, usage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 90 * time.Second}).Do(req)
	if err != nil {
		return chatMessage{}, usage{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return chatMessage{}, usage{}, providerHTTPError(response.Body, response.StatusCode, key)
	}
	var decoded struct {
		Choices []struct {
			Message chatMessage `json:"message"`
		} `json:"choices"`
		Usage usage `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxResponseBytes)).Decode(&decoded); err != nil || len(decoded.Choices) != 1 {
		return chatMessage{}, usage{}, errors.New("provider response is invalid")
	}
	return decoded.Choices[0].Message, decoded.Usage, nil
}

func providerHTTPError(body io.Reader, status int, secret string) error {
	data, _ := io.ReadAll(io.LimitReader(body, 4096))
	var decoded struct {
		Error struct {
			Code    any    `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &decoded) != nil {
		return fmt.Errorf("provider returned HTTP %d", status)
	}
	label := strings.Join(strings.Fields(decoded.Error.Type+" "+decoded.Error.Message), " ")
	label = strings.ReplaceAll(label, secret, "[REDACTED]")
	if marker := strings.Index(label, "(request_id:"); marker >= 0 {
		label = strings.TrimSpace(label[:marker])
	}
	if len(label) > 240 {
		label = label[:240]
	}
	if label == "" {
		return fmt.Errorf("provider returned HTTP %d", status)
	}
	return fmt.Errorf("provider returned HTTP %d: %s", status, label)
}

func providerErrorLabel(err error) string {
	if err == nil {
		return "unknown"
	}
	// Provider response text can contain request metadata. Keep the local record
	// actionable without retaining it or any credential-bearing material.
	value := err.Error()
	if strings.HasPrefix(value, "provider returned HTTP ") {
		return value
	}
	return "transport or protocol error"
}

func initializeMCP(ctx context.Context, env *reference.Environment, token string) (string, error) {
	_, session, err := mcpRequest(ctx, env, token, "", 1, "initialize", map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{}, "clientInfo": map[string]string{"name": "data-fabric-model-evaluation", "version": "v1"}})
	return session, err
}
func mcpRequest(ctx context.Context, env *reference.Environment, token, session string, id int, method string, params any) (json.RawMessage, string, error) {
	data, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, env.MCPURL, bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if session != "" {
		req.Header.Set("Mcp-Session-Id", session)
	}
	client := &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{TLSClientConfig: env.TLSConfig.Clone(), Proxy: nil}}
	response, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, "", errors.New("MCP returned non-success")
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes))
	if err != nil {
		return nil, "", err
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(body, &envelope) != nil || len(envelope.Error) != 0 || len(envelope.Result) == 0 {
		return nil, "", errors.New("MCP protocol error")
	}
	return envelope.Result, response.Header.Get("Mcp-Session-Id"), nil
}
func readAPIKey(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return "", errors.New("invalid secret file")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	scan := bufio.NewScanner(io.LimitReader(file, 16<<10))
	if !scan.Scan() {
		return "", errors.New("missing key")
	}
	line := strings.TrimSpace(scan.Text())
	if scan.Scan() || scan.Err() != nil {
		return "", errors.New("invalid key file")
	}
	key, ok := strings.CutPrefix(line, "DEEPSEEK_API_KEY=")
	if !ok || strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n") {
		return "", errors.New("invalid key")
	}
	return key, nil
}
func repositoryRoot(path string) (string, error) {
	if path == "" {
		var err error
		path, err = os.Getwd()
		if err != nil {
			return "", err
		}
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(path, "deploy", "mcp", "docker-compose.reference.yml")); err == nil {
			return path, nil
		}
		parent := filepath.Dir(path)
		if parent == path {
			return "", errors.New("could not find repository")
		}
		path = parent
	}
}
func resolve(root, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(root, path)
}
func splitTasks(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	return strings.Split(value, ",")
}
func needsWarehouse(tasks []modelevaluation.Task) bool {
	for _, task := range tasks {
		if strings.HasPrefix(task.FixtureProfile, "warehouse") {
			return true
		}
	}
	return false
}
func writeReport(path string, value report) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write local report: %w", err)
	}
	return nil
}
func die(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(2) }
