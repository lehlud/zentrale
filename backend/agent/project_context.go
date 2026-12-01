package agent

import (
	"context"
	"errors"

	"github.com/lklehnert/zentrale/domain"
)

const (
	recentProjectMessageLimit  = 24
	recentProjectTokenLimit    = 12_000
	maximumRecentProjectTokens = 48_000
)

type projectPromptKey struct{}

type projectPrompt struct {
	start int
	limit int // Smaller input budget after an explicit context-limit rejection.
}

func (engine *Engine) prepareProjectContext(ctx context.Context, agent domain.Agent, configuration inferenceConfig, overhead int) (domain.Agent, []domain.Message, error) {
	floor, err := engine.loadContextFloor(agent.ID)
	if err != nil {
		return agent, nil, err
	}
	transcript, err := engine.Store.ProjectHistory(ctx, agent.ID, floor, recentProjectMessageLimit, agent.Role == "subagent")
	if err != nil {
		return agent, nil, err
	}
	recentOffset := transcript.Total - len(transcript.Recent)
	agent, wireStart, err := engine.ensureInferenceScope(ctx, agent, configuration, transcript.Recent, recentOffset)
	if err != nil {
		return agent, nil, err
	}
	for index := range min(max(0, wireStart-recentOffset), len(transcript.Recent)) {
		transcript.Recent[index].Wire = ""
	}
	nativeWire, err := engine.loadNativeContext(&agent, configuration)
	if err != nil {
		return agent, nil, err
	}
	snapshots, err := engine.captureRuntimeContext(ctx, agent, transcript.Recent)
	if err != nil {
		return agent, nil, err
	}

	recent := transcript.Recent[min(max(0, floor-recentOffset), len(transcript.Recent)):]
	history := append(transcript.EarlierInstructions, recent...)
	offset := transcript.Total - len(history)
	start := min(max(len(transcript.EarlierInstructions), agent.ContextStart-offset), len(history))
	prompt, _ := ctx.Value(projectPromptKey{}).(*projectPrompt)
	messages, err := recentProjectContext(agent, history, start, snapshots, nativeWire, configuration.Model.ContextWindow, overhead, offset, prompt)
	return agent, messages, err
}

// Project agents see current state and a bounded live tail. Older observations
// remain addressable through thread_history and tool_output.
func recentProjectContext(
	agent domain.Agent,
	history []domain.Message,
	start int,
	snapshots []domain.RuntimeContext,
	nativeWire string,
	window, overhead, offset int,
	prompt *projectPrompt,
) ([]domain.Message, error) {
	var checkpoint []domain.Message
	if nativeWire != "" {
		checkpoint = append(checkpoint, domain.Message{Role: "context", Wire: nativeWire})
	}
	if agent.Summary != "" {
		checkpoint = append(checkpoint, domain.Message{
			Role: "context", Content: "Existing thread checkpoint (fallible summary):\n" + agent.Summary,
		})
	}

	budget := window*70/100 - overhead
	if prompt != nil && prompt.limit > 0 {
		budget = min(budget, prompt.limit)
	}
	budget -= estimatedMessageTokens(checkpoint)
	recentBudget := min(max(recentProjectTokenLimit, window/8), maximumRecentProjectTokens)
	initialMessages := recentProjectMessageLimit
	if prompt != nil {
		// Leave room for appending new rounds within the same message cap.
		initialMessages = recentProjectMessageLimit * 2 / 3
	}
	first := max(start, len(history)-initialMessages)
	reusing := prompt != nil && prompt.start >= offset+start && prompt.start <= offset+len(history) &&
		len(history)+offset-prompt.start <= recentProjectMessageLimit
	if reusing {
		first = prompt.start - offset
	}

	advance := 1
	for boundary := first; boundary <= len(history); boundary += advance {
		advance = 1
		if reusing && boundary == first {
			// Leave room for several append-only rounds after rotation.
			advance = max(1, (len(history)-boundary)/3)
		}
		recent := modelHistory(history[boundary:], window)
		if estimatedMessageTokens(recent) > recentBudget {
			continue
		}
		view := restoreConversationBoundary(runtimeContextView(history, recent, boundary, snapshots))
		cost := estimatedMessageTokens(view)
		if cost > budget {
			continue
		}

		// Keep authoritative input as whole records, even when a long tool
		// exchange has pushed the user's request outside the recent window.
		instructionBudget := min(window/5, recentProjectTokenLimit, budget-cost)
		originals := retainedInstructions(history, agent.Role, boundary, instructionBudget)
		if agent.Role == "subagent" {
			// Parent assignments remain task data and keep their original role.
			for _, anchor := range contextAnchors(history, agent.Role, boundary) {
				if isAgentCoordination(anchor) {
					originals = append(originals, anchor)
				}
			}
		}
		if cost+estimatedMessageTokens(originals) > budget {
			continue
		}
		if prompt != nil {
			prompt.start = offset + boundary
		}
		return append(append(checkpoint, originals...), view...), nil
	}

	return nil, errors.New("current notes, instructions or checkpoint exceed the usable model context; use a larger-context model")
}
