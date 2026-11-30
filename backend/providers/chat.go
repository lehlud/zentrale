package providers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

func (client *HTTPClient) chat(ctx context.Context, request Request) (Result, error) {
	messages := make([]any, 0, len(request.Messages)+1)
	if request.System != "" {
		messages = append(messages, map[string]any{"role": "system", "content": request.System})
	}
	for _, message := range request.Messages {
		if message.Role == "tool" {
			messages = append(messages, map[string]any{
				"role":         "tool",
				"tool_call_id": message.CallID,
				"content":      message.Content,
			})
		} else if message.Wire != "" {
			var item any
			if json.Unmarshal([]byte(message.Wire), &item) == nil {
				messages = append(messages, item)
			}
		} else {
			messages = append(messages, map[string]any{
				"role":    conversationRole(message.Role),
				"content": imageContent(message, "chat"),
			})
		}
	}

	tools := []any{}
	for _, tool := range request.Tools {
		tools = append(tools, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        tool.Name,
				"description": tool.Description,
				"parameters":  tool.Schema,
			},
		})
	}

	body := map[string]any{"model": request.Model.ID, "messages": messages}
	if len(request.StopSequences) > 0 {
		body["stop"] = request.StopSequences
	}
	if request.MaxOutputTokens > 0 {
		key := "max_tokens"
		if request.Config.Kind == "featherless" {
			key = "max_completion_tokens"
		}
		body[key] = request.MaxOutputTokens
	}

	if request.OnText != nil {
		body["stream"] = true

		if request.Config.Kind != "mistral" {
			body["stream_options"] = map[string]any{"include_usage": true}
		}
	}

	if len(tools) > 0 {
		body["tools"] = tools
	}

	applyReasoning(body, request, "chat")
	var hints map[string]any
	if reusablePrompt(request) {
		switch request.Config.Kind {
		case "mistral":
			hints = map[string]any{"prompt_cache_key": request.CacheKey}
		case "openrouter":
			hints = map[string]any{"session_id": request.CacheKey}
			if strings.HasPrefix(strings.TrimPrefix(request.Model.ID, "~"), "anthropic/") {
				hints["cache_control"] = ephemeralCache()
			}
		}
	}
	data, err := client.postWithCacheHints(ctx, request, "/chat/completions", body, hints)
	if err != nil {
		return Result{}, err
	}

	choices := asArray(data["choices"])
	if len(choices) == 0 {
		return Result{}, errors.New("provider returned no choices")
	}

	choice := asObject(choices[0])
	message := asObject(choice["message"])
	result := Result{Text: chatVisibleText(message["content"]), Wire: encodeWire(message)}
	result.Truncated = choice["finish_reason"] == "length"
	result.Refused = choice["finish_reason"] == "content_filter" || asString(message["refusal"]) != ""
	if result.Text == "" {
		result.Text = asString(message["refusal"])
	}

	for _, item := range asArray(message["tool_calls"]) {
		item := asObject(item)
		f := asObject(item["function"])
		result.Calls = append(result.Calls, Call{
			asString(item["id"]),
			asString(f["name"]),
			parseToolArguments(f["arguments"]),
		})
	}

	usage := asObject(data["usage"])
	result.UsageKnown = usage["prompt_tokens"] != nil && usage["completion_tokens"] != nil
	result.InputTokens = asInt(usage["prompt_tokens"])
	result.OutputTokens = asInt(usage["completion_tokens"])
	details := asObject(usage["prompt_tokens_details"])
	result.CachedTokens = asInt(details["cached_tokens"])
	result.CacheReadKnown = details["cached_tokens"] != nil
	result.CacheWriteTokens = asInt(details["cache_write_tokens"])
	result.CacheWriteKnown = details["cache_write_tokens"] != nil
	result.CacheWriteLongTokens = asInt(asObject(details["cache_write_tokens_details"])["ttl_12h_tokens"])

	if cost, ok := usage["cost"].(float64); ok {
		result.Cost = &cost
	}

	return result, nil
}
