package providers

type usageFormat uint8

const (
	usageResponses usageFormat = iota
	usageChat
	usageAnthropic
	usageGemini
)

func (request streamRequest) usageFormat() usageFormat {
	switch request.kind {
	case "openai":
		return usageResponses
	case "anthropic":
		return usageAnthropic
	case "gemini":
		return usageGemini
	default:
		return usageChat
	}
}

// Attempt traces, billing and conversation estimates all use the same token
// accounting. A missing cache count remains distinct from an explicit zero.
func readUsage(result *Result, data map[string]any, format usageFormat) {
	usage := asObject(data["usage"])
	switch format {
	case usageGemini:
		usage := asObject(data["usageMetadata"])
		readTokenCounts(result, usage["promptTokenCount"], usage["candidatesTokenCount"])
		result.OutputTokens += asInt(usage["thoughtsTokenCount"])
		result.CachedTokens = asInt(usage["cachedContentTokenCount"])
		result.CacheReadKnown = usage["cachedContentTokenCount"] != nil
	case usageChat:
		readTokenCounts(result, usage["prompt_tokens"], usage["completion_tokens"])
		readCompatibleCacheUsage(result, asObject(usage["prompt_tokens_details"]))
		if cost, ok := usage["cost"].(float64); ok {
			result.Cost = &cost
		}
	case usageAnthropic:
		readTokenCounts(result, usage["input_tokens"], usage["output_tokens"])
		result.CachedTokens = asInt(usage["cache_read_input_tokens"])
		result.CacheReadKnown = usage["cache_read_input_tokens"] != nil
		result.CacheWriteTokens = asInt(usage["cache_creation_input_tokens"])
		result.CacheWriteKnown = usage["cache_creation_input_tokens"] != nil
		result.CacheWriteLongTokens = asInt(asObject(usage["cache_creation"])["ephemeral_1h_input_tokens"])
		// Anthropic reports cached tokens outside input_tokens.
		result.InputTokens += result.CachedTokens + result.CacheWriteTokens
	case usageResponses:
		readTokenCounts(result, usage["input_tokens"], usage["output_tokens"])
		readCompatibleCacheUsage(result, asObject(usage["input_tokens_details"]))
	}
}

func readTokenCounts(result *Result, input, output any) {
	result.UsageKnown = input != nil && output != nil
	result.InputTokens = asInt(input)
	result.OutputTokens = asInt(output)
}

func readCompatibleCacheUsage(result *Result, details map[string]any) {
	result.CachedTokens = asInt(details["cached_tokens"])
	result.CacheReadKnown = details["cached_tokens"] != nil
	result.CacheWriteTokens = asInt(details["cache_write_tokens"])
	result.CacheWriteKnown = details["cache_write_tokens"] != nil
	result.CacheWriteLongTokens = asInt(asObject(details["cache_write_tokens_details"])["ttl_12h_tokens"])
}
