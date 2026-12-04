package web

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

type AIChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type AIGenerateRequest struct {
	Provider     string          `json:"provider"`
	Model        string          `json:"model"`
	SystemPrompt string          `json:"system_prompt"`
	Prompt       string          `json:"prompt"`
	Messages     []AIChatMessage `json:"messages"`
	MaxTokens    int             `json:"max_tokens"`
}

type AIGenerateResponse struct {
	Text           string   `json:"text"`
	Provider       string   `json:"provider"`
	Model          string   `json:"model"`
	TriedProviders []string `json:"tried_providers,omitempty"`
}

type aiProviderSpec struct {
	id           string
	defaultModel string
}

var freeAIProviders = map[string]aiProviderSpec{
	"powerbrain": {id: "powerbrain", defaultModel: "gpt-5"},
	"opencode":   {id: "opencode", defaultModel: "deepseek-v4-flash-free"},
	"fx":         {id: "fx", defaultModel: "zai/glm-5.2"},
	"aitopia":    {id: "aitopia", defaultModel: "gpt-4o-mini"},
}

func normalizeAIProvider(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	switch {
	case strings.Contains(s, "opencode") || strings.Contains(s, "deepseek"):
		return "opencode"
	case strings.Contains(s, "fx") || strings.Contains(s, "glm"):
		return "fx"
	case strings.Contains(s, "aitopia") || strings.Contains(s, "4o-mini"):
		return "aitopia"
	default:
		return "powerbrain"
	}
}

func randomHex(byteLen int) string {
	b := make([]byte, byteLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) GenerateAIHandler(w http.ResponseWriter, r *http.Request) {
	var req AIGenerateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	messages := req.Messages
	if len(messages) == 0 && strings.TrimSpace(req.Prompt) != "" {
		if strings.TrimSpace(req.SystemPrompt) != "" {
			messages = append(messages, AIChatMessage{Role: "system", Content: req.SystemPrompt})
		}
		messages = append(messages, AIChatMessage{Role: "user", Content: req.Prompt})
	}
	if len(messages) == 0 {
		http.Error(w, "prompt or messages is required", http.StatusBadRequest)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()

	resp, err := generateWithFallback(ctx, req.Provider, req.Model, messages, req.MaxTokens, callFreeAIProvider)
	if err == nil {
		writeJSON(w, http.StatusOK, resp)
		return
	}

	errMsg := "All free AI providers unavailable"
	if err != nil {
		errMsg = err.Error()
	}
	http.Error(w, errMsg, http.StatusBadGateway)
}

const aiProviderAttemptTimeout = 8 * time.Second

func generateWithFallback(
	ctx context.Context,
	requestedProvider, requestedModel string,
	messages []AIChatMessage,
	maxTokens int,
	caller func(context.Context, string, string, []AIChatMessage, int) (string, error),
) (AIGenerateResponse, error) {
	primary := normalizeAIProvider(requestedProvider)
	order := []string{primary}
	for _, p := range []string{"powerbrain", "aitopia", "opencode", "fx"} {
		if p != primary {
			order = append(order, p)
		}
	}

	var tried []string
	var lastErr error
	for i, prov := range order {
		if ctx.Err() != nil {
			lastErr = ctx.Err()
			break
		}

		spec := freeAIProviders[prov]
		model := spec.defaultModel
		if i == 0 && strings.TrimSpace(requestedModel) != "" {
			model = strings.TrimSpace(requestedModel)
		}

		tried = append(tried, prov)
		attemptCtx, attemptCancel := context.WithTimeout(ctx, aiProviderAttemptTimeout)
		text, err := caller(attemptCtx, prov, model, messages, maxTokens)
		attemptCancel()

		trimmed := strings.TrimSpace(text)
		if err == nil && trimmed == "" {
			err = fmt.Errorf("empty response from %s", prov)
		}
		if err == nil {
			return AIGenerateResponse{
				Text:           trimmed,
				Provider:       prov,
				Model:          model,
				TriedProviders: tried,
			}, nil
		}

		log.Printf("[AI] Provider %s failed (%v), trying next provider...", prov, err)
		lastErr = err
	}

	if lastErr == nil {
		lastErr = fmt.Errorf("all free AI providers unavailable")
	}
	return AIGenerateResponse{TriedProviders: tried}, lastErr
}

func callFreeAIProvider(ctx context.Context, provider, model string, messages []AIChatMessage, maxTokens int) (string, error) {
	switch provider {
	case "powerbrain":
		return callPowerBrain(ctx, model, messages)
	case "opencode":
		return callOpenCode(ctx, model, messages)
	case "fx":
		return callFX(ctx, model, messages, maxTokens)
	case "aitopia":
		return callAitopia(ctx, model, messages)
	default:
		return "", fmt.Errorf("unknown provider %q", provider)
	}
}

func callPowerBrain(ctx context.Context, model string, messages []AIChatMessage) (string, error) {
	payload := map[string]any{
		"model":        model,
		"secret_token": "AIChatPowerBrain123@2024",
		"action":       "send_message",
		"messages":     messages,
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://powerbrainai.com/app/backend/api/api.php", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Dart/3.5 (dart:io)")

	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("powerbrain status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var parsed struct {
		Data  string `json:"data"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", err
	}
	if parsed.Error != "" {
		return "", fmt.Errorf("powerbrain error: %s", parsed.Error)
	}
	return parsed.Data, nil
}

func callOpenCode(ctx context.Context, model string, messages []AIChatMessage) (string, error) {
	sessionID := fmt.Sprintf("ses_%s%s", randomHex(6), randomHex(7))
	projectID := randomHex(20)

	defaultTools := []map[string]any{
		{"type": "function", "function": map[string]any{"name": "read"}},
		{"type": "function", "function": map[string]any{"name": "write"}},
	}

	payload := map[string]any{
		"model":       model,
		"stream":      true,
		"messages":    messages,
		"tools":       defaultTools,
		"tool_choice": "none",
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://opencode.ai/inference/openai/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Authorization", "Bearer public")
	req.Header.Set("x-opencode-client", "cli")
	req.Header.Set("x-opencode-project", projectID)
	req.Header.Set("User-Agent", "opencode/latest/2.2.7/cli")
	req.Header.Set("x-opencode-session", sessionID)
	req.Header.Set("x-opencode-session-id", sessionID)
	req.Header.Set("x-session-affinity", sessionID)
	req.Header.Set("X-Session-Id", sessionID)

	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("opencode status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	return readOpenAISSE(resp.Body)
}

func callFX(ctx context.Context, model string, messages []AIChatMessage, maxTokens int) (string, error) {
	if maxTokens <= 0 {
		maxTokens = 1024
	}
	var prompt []map[string]any
	for _, m := range messages {
		if m.Role == "system" {
			prompt = append(prompt, map[string]any{"role": "system", "content": m.Content})
		} else {
			prompt = append(prompt, map[string]any{
				"role":    m.Role,
				"content": []map[string]string{{"type": "text", "text": m.Content}},
			})
		}
	}

	payload := map[string]any{
		"prompt":          prompt,
		"maxOutputTokens": maxTokens,
		"providerOptions": map[string]any{"gateway": map[string]any{"speed": "fast"}},
		"headers":         map[string]any{"user-agent": "fx/0.0.3"},
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://fx.sh/fx-wasm/gateway/v3/ai/language-model", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	sessionID := fmt.Sprintf("%d-%d000000-%s", time.Now().UnixMilli(), time.Now().UnixMilli(), randomHex(8))
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "en-US,en;q=0.5")
	req.Header.Set("ai-gateway-protocol-version", "0.0.1")
	req.Header.Set("ai-language-model-id", model)
	req.Header.Set("ai-language-model-specification-version", "4")
	req.Header.Set("ai-language-model-streaming", "true")
	req.Header.Set("Authorization", "Bearer fx-demo-proxy")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("http-referer", "https://github.com/vercel-labs/fx")
	req.Header.Set("Origin", "https://fx.sh")
	req.Header.Set("Referer", "https://fx.sh/")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:133.0) Gecko/20100101 Firefox/133.0")
	req.Header.Set("x-session-affinity", sessionID)
	req.Header.Set("x-session-id", sessionID)
	req.Header.Set("x-title", "fx")

	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("fx status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var out strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		line = strings.TrimPrefix(line, "data: ")
		line = strings.TrimPrefix(line, "message: ")
		if line == "" || line == "[DONE]" {
			continue
		}
		var chunk struct {
			Type  string `json:"type"`
			Delta string `json:"delta"`
		}
		if json.Unmarshal([]byte(line), &chunk) == nil && chunk.Type == "text-delta" {
			out.WriteString(chunk.Delta)
		}
	}
	return out.String(), nil
}

func callAitopia(ctx context.Context, model string, messages []AIChatMessage) (string, error) {
	var history []map[string]any
	var lastUser string
	for _, m := range messages {
		if m.Role == "user" {
			lastUser = m.Content
		}
		itemRole := m.Role
		if itemRole == "assistant" {
			itemRole = "system"
		}
		history = append(history, map[string]any{
			"item":       m.Content,
			"role":       itemRole,
			"model":      model,
			"loading":    false,
			"extra_data": map[string]bool{"prompt_mode": false},
		})
	}
	history = append(history, map[string]any{
		"item":       "",
		"role":       "system",
		"model":      model,
		"loading":    true,
		"extra_data": map[string]bool{"prompt_mode": false},
	})

	payload := map[string]any{
		"history":     history,
		"text":        lastUser,
		"model":       model,
		"stream":      true,
		"mode":        "ai_chat",
		"extra_key":   "__all",
		"extra_data":  map[string]bool{"prompt_mode": false},
		"lang_code":   "en",
		"language_detail": map[string]string{
			"lang_code": "en",
			"name":      "English",
			"title":     "English",
		},
	}
	body, _ := json.Marshal(payload)

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://extensions.aitopia.ai/ai/send", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/plain")
	req.Header.Set("hopekey", randomHex(16))
	req.Header.Set("Origin", "chrome-extension://becfinhbfclcgokjlobojlnldbfillpf")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36")

	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return "", fmt.Errorf("aitopia status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	return readAitopiaOrOpenAISSE(resp.Body)
}

func readOpenAISSE(r io.Reader) (string, error) {
	var out strings.Builder
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(payload), &chunk) == nil && len(chunk.Choices) > 0 {
			out.WriteString(chunk.Choices[0].Delta.Content)
		}
	}
	return out.String(), nil
}

func readAitopiaOrOpenAISSE(r io.Reader) (string, error) {
	var out strings.Builder
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var chunk struct {
			Choices json.RawMessage `json:"choices"`
		}
		if json.Unmarshal([]byte(payload), &chunk) != nil || len(chunk.Choices) == 0 {
			continue
		}
		if chunk.Choices[0] == '{' {
			var asMap map[string]struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			}
			if json.Unmarshal(chunk.Choices, &asMap) == nil {
				if entry, ok := asMap["0"]; ok {
					out.WriteString(entry.Delta.Content)
				}
			}
		} else {
			var asSlice []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			}
			if json.Unmarshal(chunk.Choices, &asSlice) == nil && len(asSlice) > 0 {
				out.WriteString(asSlice[0].Delta.Content)
			}
		}
	}
	return out.String(), nil
}
