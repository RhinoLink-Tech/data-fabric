package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference/modelevaluation"
)

func resultEnvelope(t *testing.T, payload map[string]any) json.RawMessage {
	t.Helper()
	text, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	value, err := json.Marshal(map[string]any{"content": []map[string]string{{"text": string(text)}}})
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestPublicPageHidesContinuationState(t *testing.T) {
	raw := resultEnvelope(t, map[string]any{
		"queryId": "internal-query", "slug": "internal-slug", "token": "internal-token", "nextUri": "/fetch/internal-token",
		"columns": []map[string]string{{"name": "id", "type": "integer"}}, "entries": [][]int{{1}, {2}}, "totalCount": 3,
	})
	result := publicPage(raw, map[string]cursor{})
	for _, forbidden := range []string{"internal-query", "internal-slug", "internal-token", "nextUri"} {
		if strings.Contains(result, forbidden) {
			t.Fatalf("public page leaked %q: %s", forbidden, result)
		}
	}
	if !strings.Contains(result, `"result_id":"result_1"`) || !strings.Contains(result, `"has_more":true`) {
		t.Fatalf("public page did not expose local continuation state: %s", result)
	}
}

func TestPublicSourcesStripsConnectionTopology(t *testing.T) {
	raw := resultEnvelope(t, map[string]any{
		"count": 1,
		"data_sources": []map[string]any{{
			"id": "source-1", "name": "orders", "type": "postgresql", "status": "active",
			"host": "private.example", "port": 5432, "username": "operator", "password": "must-not-leak",
		}},
	})
	result := publicSources(raw)
	for _, forbidden := range []string{"private.example", "5432", "operator", "must-not-leak", "host", "password", "shared_read_only", "owned_by_caller"} {
		if strings.Contains(result, forbidden) {
			t.Fatalf("public source list leaked %q: %s", forbidden, result)
		}
	}
	for _, expected := range []string{"source-1", "orders", "postgresql", "active"} {
		if !strings.Contains(result, expected) {
			t.Fatalf("public source list omitted %q: %s", expected, result)
		}
	}
}

func TestPublicValidationFailureRetainsOnlySafeGatewayFeedback(t *testing.T) {
	result := publicValidationFailure(map[string]any{
		"valid": false,
		"error": "The query is invalid or uses unsupported SQL syntax.",
		"sql":   "SELECT secret FROM private_orders",
		"host":  "internal.example",
	})
	for _, forbidden := range []string{"SELECT secret", "private_orders", "internal.example", "host"} {
		if strings.Contains(result, forbidden) {
			t.Fatalf("validation feedback leaked %q: %s", forbidden, result)
		}
	}
	for _, expected := range []string{`"valid":false`, `"executed":false`, `"reason":"The query is invalid or uses unsupported SQL syntax."`} {
		if !strings.Contains(result, expected) {
			t.Fatalf("validation feedback omitted %q: %s", expected, result)
		}
	}
}

func TestPublicValidationFailureDoesNotTrustArbitraryGatewayError(t *testing.T) {
	result := publicValidationFailure(map[string]any{
		"valid": false,
		"error": "dial tcp private.example: password=secret",
	})
	for _, forbidden := range []string{"private.example", "password", "secret", `"reason"`} {
		if strings.Contains(result, forbidden) {
			t.Fatalf("validation feedback trusted arbitrary gateway text %q: %s", forbidden, result)
		}
	}
}

func TestEvaluationToolSetExcludesMutations(t *testing.T) {
	for _, name := range []string{"rename_data_source", "set_data_source_status", "delete_data_source", "create_data_source"} {
		if allowedTool(name) {
			t.Fatalf("evaluation unexpectedly permits mutation tool %q", name)
		}
	}
	if !allowedTool("test_data_source_connection") {
		t.Fatal("evaluation must include the non-mutating management probe")
	}
}

func TestToolSchemaUsesEmptyRequiredArray(t *testing.T) {
	definition := tool("metadata", map[string]any{})
	parameters := definition["function"].(map[string]any)["parameters"].(map[string]any)
	required, ok := parameters["required"].([]string)
	if !ok || len(required) != 0 {
		t.Fatalf("zero-required schema must serialize as an empty array, got %#v", parameters["required"])
	}
}

func TestToolDefinitionsForTaskExposesOnlyFrozenPath(t *testing.T) {
	tools, err := toolDefinitionsFor([]string{"list_data_sources"})
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != 1 || tools["list_data_sources"] == nil {
		t.Fatalf("unexpected task tool set: %#v", tools)
	}
	if _, err := toolDefinitionsFor([]string{"rename_data_source"}); err == nil {
		t.Fatal("mutation tool must not be admitted to frozen evaluation tasks")
	}
}

func TestToolDefinitionsForExecuteHidesDuplicateValidator(t *testing.T) {
	tools, err := toolDefinitionsFor([]string{"list_data_sources", "validate_sql_query", "execute_sql_query"})
	if err != nil {
		t.Fatal(err)
	}
	if tools["execute_sql_query"] == nil || tools["list_data_sources"] == nil {
		t.Fatalf("missing required model-facing tools: %#v", tools)
	}
	if tools["validate_sql_query"] != nil {
		t.Fatal("execute bridge must own its immediate validation call")
	}
}

func TestReportPinsNonThinkingProviderMode(t *testing.T) {
	value, err := json.Marshal(report{ProviderMode: "non-thinking", MaxTurns: maxTurns, MaxToolCalls: maxToolCalls, MaxProviderTokens: 600000})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(value), `"provider_mode":"non-thinking"`) {
		t.Fatalf("evaluation report lost its provider mode: %s", value)
	}
	for _, expected := range []string{`"max_turns":12`, `"max_tool_calls":12`, `"max_provider_tokens":600000`} {
		if !strings.Contains(string(value), expected) {
			t.Fatalf("evaluation report lost fixed run limit %q: %s", expected, value)
		}
	}
}

func TestTaskPromptRequiresClientPagination(t *testing.T) {
	prompt, err := taskPrompt("../..", "fixed skill", modelevaluation.Task{ID: "M18", FixtureProfile: "reference-reader"})
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"without LIMIT, OFFSET, or a keyset predicate", "fetch_next_batch"} {
		if !strings.Contains(prompt, expected) {
			t.Fatalf("M18 prompt is missing %q: %s", expected, prompt)
		}
	}
}

func TestLoadSkillReturnsContentAndDigest(t *testing.T) {
	skill, digest, err := loadSkill("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(skill, "Data Fabric") || !strings.Contains(skill, "described non-null key (for example `COUNT(id)`)") || len(digest) != 64 {
		t.Fatalf("unexpected fixed skill identity: content=%d digest=%q", len(skill), digest)
	}
}
