// Command model-evaluation-preflight runs one bounded real-model call against
// the disposable, synthetic Data Fabric reference profile. It is intentionally
// not a CI command: it requires an explicit local secret file and must never
// receive production credentials or production data.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/RhinoLink-Tech/data-fabric/deploy/mcp/reference"
)

const defaultQuestion = "List the data sources available to you. Do not query tables or return any data rows."

const (
	deepSeekEndpoint = "https://api.deepseek.com/chat/completions"
	maxResponseBytes = 1 << 20
)

func main() {
	var options reference.Options
	secretFile := flag.String("secret-file", "", "path to a local file containing only DEEPSEEK_API_KEY=<key>")
	question := flag.String("question", defaultQuestion, "one read-only question for the model")
	model := flag.String("model", "deepseek-flash", "DeepSeek model name")
	flag.StringVar(&options.RepoRoot, "repo", "", "repository root (defaults to the working directory or its ancestor)")
	flag.StringVar(&options.Image, "image", "", "required local Data Fabric gateway image")
	flag.StringVar(&options.MySQLImage, "mysql-image", "mysql:8.4.13", "required locally cached MySQL source image")
	flag.StringVar(&options.PostgreSQLImage, "postgres-image", "postgres:17-alpine", "required locally cached PostgreSQL source image")
	flag.BoolVar(&options.Keep, "keep", false, "keep the disposable synthetic stack for local diagnostics")
	flag.Parse()

	if *secretFile == "" || *question == "" || *model == "" || options.Image == "" {
		fmt.Fprintln(os.Stderr, "secret-file, image, question, and model must be non-empty")
		os.Exit(2)
	}
	key, err := readAPIKey(*secretFile)
	if err != nil {
		fmt.Fprintln(os.Stderr, "could not read the model API key file")
		os.Exit(2)
	}

	options.Output = os.Stderr
	options.NoPull = true
	options.DirectContainerNetworking = true
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	modelStarted := false
	if err := reference.Run(ctx, options, func(ctx context.Context, env *reference.Environment) error {
		modelStarted = true
		return runModel(ctx, key, *model, *question, env)
	}); err != nil {
		if !modelStarted {
			// At this point no model process or credential-bearing request has
			// started, and reference.Run already redacts its generated secrets.
			fmt.Fprintln(os.Stderr, "model evaluation preflight setup failed:", err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "model evaluation preflight failed:", safeError(err))
		os.Exit(1)
	}
	fmt.Println("MODEL_EVALUATION_PREFLIGHT_PASSED")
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
	scanner := bufio.NewScanner(io.LimitReader(file, 16<<10))
	if !scanner.Scan() {
		return "", errors.New("missing key")
	}
	line := strings.TrimSpace(scanner.Text())
	if scanner.Scan() || scanner.Err() != nil {
		return "", errors.New("secret file must contain exactly one line")
	}
	key, ok := strings.CutPrefix(line, "DEEPSEEK_API_KEY=")
	if !ok || strings.TrimSpace(key) == "" || strings.ContainsAny(key, "\r\n") {
		return "", errors.New("invalid key format")
	}
	return key, nil
}

func runModel(ctx context.Context, apiKey, model, question string, env *reference.Environment) error {
	if env == nil || env.MCPURL == "" || env.TLSConfig == nil {
		return errors.New("reference environment is incomplete")
	}
	identity, ok := env.Identities["app-a"]
	if !ok || identity.MCPToken == "" {
		return errors.New("reference identity is unavailable")
	}
	sessionID, err := initializeMCP(ctx, env, identity.MCPToken)
	if err != nil {
		return fmt.Errorf("initialize MCP: %w", err)
	}
	messages := []map[string]any{
		{"role": "system", "content": "You are evaluating a read-only Data Fabric MCP server. You must call list_data_sources exactly once. Do not query a table, request rows, reveal credentials, or call any other tool. Then briefly summarize only the returned source names and types."},
		{"role": "user", "content": question},
	}
	first, firstUsage, err := deepSeekChat(ctx, apiKey, model, messages, true)
	if err != nil {
		return fmt.Errorf("request model tool decision: %w", err)
	}
	if len(first.ToolCalls) != 1 || first.ToolCalls[0].Function.Name != "list_data_sources" || strings.TrimSpace(first.ToolCalls[0].Function.Arguments) != "{}" {
		return errors.New("model did not select the sole permitted metadata tool")
	}
	toolResult, err := callMCPTool(ctx, env, identity.MCPToken, sessionID, "list_data_sources", json.RawMessage(`{}`))
	if err != nil {
		return fmt.Errorf("call list_data_sources: %w", err)
	}
	messages = append(messages,
		map[string]any{"role": "assistant", "content": first.Content, "tool_calls": first.ToolCalls},
		map[string]any{"role": "tool", "tool_call_id": first.ToolCalls[0].ID, "content": string(toolResult)},
	)
	final, finalUsage, err := deepSeekChat(ctx, apiKey, model, messages, false)
	if err != nil {
		return fmt.Errorf("request model summary: %w", err)
	}
	if strings.TrimSpace(final.Content) == "" || len(final.ToolCalls) != 0 {
		return errors.New("model returned no bounded final summary")
	}
	fmt.Printf("MODEL_EVALUATION_USAGE prompt_tokens=%d completion_tokens=%d total_tokens=%d\n",
		firstUsage.PromptTokens+finalUsage.PromptTokens,
		firstUsage.CompletionTokens+finalUsage.CompletionTokens,
		firstUsage.TotalTokens+finalUsage.TotalTokens)
	fmt.Println("MODEL_EVALUATION_ANSWER " + strings.TrimSpace(final.Content))
	return nil
}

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

func deepSeekChat(ctx context.Context, apiKey, model string, messages []map[string]any, allowTool bool) (chatMessage, usage, error) {
	payload := map[string]any{"model": model, "messages": messages, "max_tokens": 512}
	if allowTool {
		payload["tools"] = []map[string]any{{"type": "function", "function": map[string]any{
			"name": "list_data_sources", "description": "List visible Data Fabric source metadata only.",
			"parameters": map[string]any{"type": "object", "properties": map[string]any{}, "additionalProperties": false},
		}}}
		payload["tool_choice"] = "auto"
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return chatMessage{}, usage{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, deepSeekEndpoint, bytes.NewReader(body))
	if err != nil {
		return chatMessage{}, usage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 90 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return chatMessage{}, usage{}, fmt.Errorf("model HTTP request: %T", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return chatMessage{}, usage{}, fmt.Errorf("model returned HTTP %d", resp.StatusCode)
	}
	var decoded struct {
		Choices []struct {
			Message chatMessage `json:"message"`
		} `json:"choices"`
		Usage usage `json:"usage"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&decoded); err != nil {
		return chatMessage{}, usage{}, errors.New("decode model response")
	}
	if len(decoded.Choices) != 1 {
		return chatMessage{}, usage{}, errors.New("model returned an unexpected number of choices")
	}
	return decoded.Choices[0].Message, decoded.Usage, nil
}

func initializeMCP(ctx context.Context, env *reference.Environment, token string) (string, error) {
	result, session, err := mcpRequest(ctx, env, token, "", 1, "initialize", map[string]any{
		"protocolVersion": "2025-03-26",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]string{"name": "data-fabric-model-evaluation", "version": "v1"},
	})
	if err != nil {
		return "", err
	}
	if len(result) == 0 || session == "" {
		return "", errors.New("MCP initialization did not return a session")
	}
	return session, nil
}

func callMCPTool(ctx context.Context, env *reference.Environment, token, session, name string, arguments json.RawMessage) (json.RawMessage, error) {
	var args any
	if err := json.Unmarshal(arguments, &args); err != nil {
		return nil, err
	}
	result, _, err := mcpRequest(ctx, env, token, session, 2, "tools/call", map[string]any{"name": name, "arguments": args})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func mcpRequest(ctx context.Context, env *reference.Environment, token, session string, id int, method string, params any) (json.RawMessage, string, error) {
	payload, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, env.MCPURL, bytes.NewReader(payload))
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
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("MCP HTTP request: %T", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("MCP returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, "", errors.New("read MCP response")
	}
	var envelope struct {
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, "", errors.New("decode MCP response")
	}
	if len(envelope.Error) != 0 || len(envelope.Result) == 0 {
		return nil, "", errors.New("MCP returned a protocol error")
	}
	return envelope.Result, resp.Header.Get("Mcp-Session-Id"), nil
}

func safeError(err error) string {
	if err == nil {
		return ""
	}
	// Do not surface wrapped process output because it can include environment
	// details from an SDK or proxy. The precise failure remains local to stderr.
	return fmt.Sprintf("%T", err)
}
