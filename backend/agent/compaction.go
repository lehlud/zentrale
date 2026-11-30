package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/lklehnert/zentrale/domain"
	"github.com/lklehnert/zentrale/providers"
)

const (
	summaryAttempts        = 3
	maxCompactionPageBytes = 64 * 1024
	minCompactionPageBytes = 128
	maxCompactionSummary   = 32_000
	summaryPromptReserve   = 128
)

const cumulativeSummaryPrefix = "Cumulative summary so far:\n"
const transcriptFragmentPrefix = "\nNext sequential transcript fragment (it may start or end within a record):\n"

// transcriptSummary describes how a cumulative summary is requested: the trace
// purpose, the cache key, the instructions and the output limit.
type transcriptSummary struct {
	purpose      string
	cacheKey     string
	system       string
	limit        int
	outputTokens int
}

// compactionReader reads the already scoped inference view in order. The
// caller owns the cursor so neither an omitted tool call nor a bad page
// number can silently skip evidence.
type compactionReader struct {
	unread  []domain.Message
	pending string
}

func (reader *compactionReader) readPage(limit int) string {
	var page strings.Builder
	for page.Len() < limit {
		if reader.pending == "" {
			if len(reader.unread) == 0 {
				break
			}
			var record strings.Builder
			writeCompactionMessage(&record, reader.unread[0])
			reader.pending = record.String()
			reader.unread = reader.unread[1:]
		}
		fragment, rest := splitTranscript(reader.pending, limit-page.Len())
		if fragment == "" {
			break // Finish this page before the next complete UTF-8 character.
		}
		page.WriteString(fragment)
		reader.pending = rest
	}
	return page.String()
}

func (engine *Engine) summarizeContext(
	ctx context.Context,
	agentRecord domain.Agent,
	configuration inferenceConfig,
	messages []domain.Message,
) (string, error) {
	window := configuration.Model.ContextWindow
	outputTokens := min(8192, window/4)
	const instructions = compactionInstructions + "\nUpdate the cumulative summary from this page. Keep user corrections and verified outcomes. Return only the summary, at most %d UTF-8 bytes."
	// The fixed English prompts use a conservative estimate, including room
	// for framing and repair feedback. Treat each byte of arbitrary thread
	// text as a token so dense code or Unicode cannot exhaust the budget.
	longestInstructions := fmt.Sprintf(instructions, maxCompactionSummary)
	fixedPrompt := (len(longestInstructions) + len(cumulativeSummaryPrefix) + len(transcriptFragmentPrefix) + 1) / 2
	inputBudget := window - outputTokens - fixedPrompt - summaryPromptReserve
	summaryLimit := min(maxCompactionSummary, window/2, inputBudget-minCompactionPageBytes)
	if summaryLimit < minCompactionPageBytes {
		return "", errors.New("model context window is too small for a bounded summary")
	}
	spec := transcriptSummary{
		purpose:      "summary",
		cacheKey:     agentRecord.ID + "-compact",
		system:       fmt.Sprintf(instructions, summaryLimit),
		limit:        summaryLimit,
		outputTokens: outputTokens,
	}

	reader := compactionReader{unread: messages}
	if agentRecord.Summary != "" {
		reader.pending = "Previous retained summary:\n" + agentRecord.Summary + "\n\n"
	}
	ctx = providers.WithResponsesTurn(ctx)
	defer providers.CloseResponsesTurn(ctx)
	summary := ""
	for pageNumber := 1; ; pageNumber++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		page := reader.readPage(min(maxCompactionPageBytes, inputBudget-len(summary)))
		if page == "" {
			return summary, nil
		}
		next, err := engine.summarizeFragment(ctx, agentRecord, configuration, spec, summary, page)
		if err != nil {
			return "", fmt.Errorf("transcript page %d: %w", pageNumber, err)
		}
		summary = next
	}
}

// Summarize sequential fragments cumulatively. Instructions and structured
// calls can still exceed one summary request even after tool output is bounded.
// Preserve the original persisted history until every fragment has succeeded.
func (engine *Engine) summarizeTranscript(
	ctx context.Context,
	agentRecord domain.Agent,
	configuration inferenceConfig,
	transcript string,
	spec transcriptSummary,
) (string, error) {
	ctx = providers.WithResponsesTurn(ctx)
	defer providers.CloseResponsesTurn(ctx)
	remaining := transcript
	summary := ""

	for fragmentNumber := 1; remaining != ""; fragmentNumber++ {
		// ContextWindow is measured in tokens; fragment lengths are UTF-8 bytes.
		// Reserve space for the cumulative summary, instructions and the response.
		// Leave room for feedback if the model needs to repair its summary.
		inputLimit := max(256, configuration.Model.ContextWindow*3-len(summary)-len(spec.system)-1024)
		fragment, rest := splitTranscript(remaining, inputLimit)

		next, err := engine.summarizeFragment(ctx, agentRecord, configuration, spec, summary, fragment)
		if err != nil {
			return "", fmt.Errorf("transcript fragment %d: %w", fragmentNumber, err)
		}

		summary = next
		remaining = rest
	}

	return summary, nil
}

// Repair invalid summaries from the same original fragment. Never truncate a
// summary or advance to the next fragment until the replacement is usable.
func (engine *Engine) summarizeFragment(
	ctx context.Context,
	agentRecord domain.Agent,
	configuration inferenceConfig,
	spec transcriptSummary,
	previous, fragment string,
) (string, error) {
	content := cumulativeSummaryPrefix + previous + transcriptFragmentPrefix + fragment
	feedback, problem := "", ""
	reasoning := configuration.ReasoningLevel

	// Summarization does not need the main task's highest reasoning effort.
	// Retain explicit settings for models with unknown capabilities.
	if len(domain.ReasoningLevels(configuration.Provider.Kind, configuration.Model.ID)) > 0 {
		reasoning = domain.ResolveReasoningLevel(configuration.Provider.Kind, configuration.Model.ID, "medium", "main")
	}
	// These adapters may send a fixed thinking budget. With a smaller output
	// cap, let the provider select reasoning that fits in the request.
	if spec.outputTokens > 0 && (configuration.Provider.Kind == "gemini" ||
		(configuration.Provider.Kind == "anthropic" && spec.outputTokens <= 4096)) {
		reasoning = "default"
	}

	for attempt := range summaryAttempts {
		if err := ctx.Err(); err != nil {
			return "", err
		}

		request := providers.Request{
			Config:          configuration.Provider,
			Model:           configuration.Model,
			ReasoningLevel:  reasoning,
			MaxOutputTokens: spec.outputTokens,
			System:          spec.system,
			Messages:        []domain.Message{{Role: "user", Content: content + feedback}},
			CacheKey:        spec.cacheKey,
		}

		result, err := engine.completeModel(ctx, agentRecord.ID, spec.purpose, request)
		if err != nil {
			return "", err
		}

		if err := engine.recordAuxiliaryUsage(agentRecord, configuration, result, request.Messages, estimatedPromptTokens(spec.system, nil)); err != nil {
			return "", err
		}

		text := strings.TrimSpace(result.Text)
		if spec.outputTokens > 0 && result.Refused {
			return "", errors.New("provider declined to summarize the transcript page")
		}
		switch {
		case len(result.Calls) > 0:
			problem = "the model returned tool calls instead of a summary"
		case spec.outputTokens > 0 && result.Truncated:
			problem = "the model stopped before completing the summary"
		case text == "":
			problem = "the model returned an empty summary"
		case len(text) > spec.limit:
			problem = fmt.Sprintf("the summary contains %d UTF-8 bytes (limit %d)", len(text), spec.limit)
		default:
			return text, nil
		}

		slog.Warn("invalid context summary", "agent", agentRecord.ID,
			"attempt", attempt+1, "max_attempts", summaryAttempts,
			"bytes", len(text), "limit_bytes", spec.limit, "reason", problem)

		feedback = fmt.Sprintf(
			"\n\nHarness validation: %s. Regenerate the summary from the same original data above. "+
				"Return only a nonempty summary of at most %d UTF-8 bytes. "+
				"Consolidate repeated details; preserve instructions, decisions, denials and pending work. Do not call tools.",
			problem, max(64, spec.limit/(2<<attempt)),
		)
	}

	return "", fmt.Errorf("context summarization failed after %d attempts: %s; original history retained", summaryAttempts, problem)
}

func splitTranscript(transcript string, limit int) (string, string) {
	if len(transcript) <= limit {
		return transcript, ""
	}

	boundary := limit

	for boundary > 0 && !utf8.RuneStart(transcript[boundary]) {
		boundary--
	}

	return transcript[:boundary], transcript[boundary:]
}
