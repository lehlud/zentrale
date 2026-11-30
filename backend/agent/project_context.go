package agent

import (
	"errors"

	"github.com/lehlud/zentrale/domain"
)

const (
	recentProjectMessageLimit  = 24
	recentProjectTokenLimit    = 12_000
	maximumRecentProjectTokens = 48_000
)

// Project agents see current state and a bounded live tail. Older observations
// remain addressable through thread_history and tool_output.
func recentProjectContext(
	agent domain.Agent,
	history []domain.Message,
	start int,
	snapshots []runtimeContext,
	nativeWire string,
	window, overhead int,
) ([]domain.Message, error) {
	state := []domain.Message{}
	if len(snapshots) > 0 {
		current := snapshots[len(snapshots)-1]
		state = append(state, domain.Message{ID: current.ID, Role: "context", Content: current.Content})
	}
	if agent.Summary != "" {
		state = append(state, domain.Message{
			Role: "context", Content: "Existing thread checkpoint (fallible summary):\n" + agent.Summary,
		})
	}
	var native []domain.Message
	if nativeWire != "" {
		native = []domain.Message{{Role: "context", Wire: nativeWire}}
	}

	budget := window*70/100 - overhead
	stateCost := estimatedMessageTokens(state) + estimatedMessageTokens(native)
	// Several tool results can each use thousands of tokens. On models with
	// room for them, keep more consecutive rounds before rotating the tail.
	recentBudget := min(max(recentProjectTokenLimit, window/8), maximumRecentProjectTokens, budget-stateCost)

	start = max(start, len(history)-recentProjectMessageLimit)
	tail := modelHistory(history[start:], window)
	for skip := range len(tail) + 1 {
		recent := restoreConversationBoundary(tail[skip:])
		recentCost := estimatedMessageTokens(recent)
		if recentCost > recentBudget {
			continue
		}

		// Keep authoritative input as whole records, even when a long tool
		// exchange has pushed the user's request outside the recent window.
		boundary := start + skip
		instructionBudget := min(window/5, recentProjectTokenLimit, budget-stateCost-recentCost)
		originals := retainedInstructions(history, agent.Role, boundary, instructionBudget)
		if agent.Role == "subagent" {
			// Parent assignments remain task data and keep their original role.
			for _, anchor := range contextAnchors(history, agent.Role, boundary) {
				if isAgentCoordination(anchor) {
					originals = append(originals, anchor)
				}
			}
		}
		if recentCost+estimatedMessageTokens(originals)+stateCost > budget {
			continue
		}
		messages := append(native, originals...)
		messages = append(messages, state...)
		return append(messages, recent...), nil
	}

	return nil, errors.New("current notes, instructions or checkpoint exceed the usable model context; use a larger-context model")
}
