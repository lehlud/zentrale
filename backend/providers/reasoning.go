package providers

import (
	"regexp"
	"strings"

	"github.com/lklehnert/zentrale/domain"
)

var adaptiveClaude = regexp.MustCompile(`(?:^|/)claude-(?:(?:opus|sonnet)-4[.-][678]|(?:opus|sonnet|haiku|fable|mythos)-5)(?:[.-]|$)`)

// applyReasoning runs after building a request and before either streaming or
// non-streaming transport, so effort survives tool loops and context reviews.
func applyReasoning(body map[string]any, request Request, protocol inferenceProtocol) {
	if request.ReasoningLevel == "" || request.ReasoningLevel == "default" {
		return
	}
	level := domain.ResolveModelReasoningLevel(request.Config.Kind, request.Model, request.ReasoningLevel, "main")
	if level == "default" {
		return
	}
	switch protocol {
	case protocolResponses:
		body["reasoning"] = map[string]any{"effort": level}
	case protocolChatCompletions:
		if request.Config.Kind == "openrouter" {
			body["reasoning"] = map[string]any{"effort": level}
		} else {
			body["reasoning_effort"] = level
		}
	case protocolMessages:
		if adaptiveClaude.MatchString(request.Model.ID) {
			body["thinking"] = map[string]any{"type": "adaptive"}
			body["output_config"] = map[string]any{"effort": level}
		} else {
			budget := map[string]int{"minimal": 1024, "low": 1024, "medium": 4096, "high": 6144, "xhigh": 6144}[level]
			body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
		}
	case protocolGenerateContent:
		thinking := map[string]any{}
		if strings.Contains(request.Model.ID, "gemini-3") {
			thinking["thinkingLevel"] = level
		} else {
			thinking["thinkingBudget"] = map[string]int{"minimal": 1024, "low": 1024, "medium": 8192, "high": 24576, "xhigh": 24576}[level]
		}
		body["generationConfig"] = map[string]any{"thinkingConfig": thinking}
	}
}
