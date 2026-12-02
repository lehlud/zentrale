package agent

import (
	"context"
	"errors"
	"time"

	"github.com/lklehnert/zentrale/domain"
	"github.com/lklehnert/zentrale/providers"
)

type reviewPurpose string

const (
	actionReview reviewPurpose = "approval"
	goalReview   reviewPurpose = "goal_review"

	maximumInspectionTurns = 20
)

type reviewInference struct {
	approverID string
	phase      string
	turn       context.Context
}

// The caller holds the shared reviewer gate through recording its decision.
// This loop handles the model exchange and read-only inspections for both uses.
func (review *reviewInference) run(ctx context.Context, engine *Engine, requester domain.Agent, approverID string, purpose reviewPurpose, evidence map[string]any) (string, string, error) {
	event := domain.Message{
		ID: NewID(), AgentID: approverID, Role: "event", Content: JSON(evidence), CreatedAt: time.Now().UTC(),
	}
	if err := engine.persistMessage(event, nil, nil); err != nil {
		return "", "", err
	}
	if err := engine.beginAgentRun(approverID); err != nil {
		return "", "", err
	}
	review.approverID = approverID

	system := approverInstructions
	if purpose == goalReview {
		system = goalReviewInstructions
		engine.setRunState(requester.ID, string(purpose), nil)
	}
	tools := []providers.Tool{inspectTool()}
	overhead := estimatedPromptTokens(system, tools)
	var choice domain.ModelChoice
	var configuration inferenceConfig

	for inspections := 0; inspections < maximumInspectionTurns; {
		review.phase = "review preparation"
		if err := ctx.Err(); err != nil {
			return "", event.ID, err
		}
		var approver domain.Agent
		if err := engine.Store.Load("agent", approverID, &approver); err != nil {
			return "", event.ID, err
		}
		currentChoice := agentModelChoice(approver)
		if review.turn == nil || choice != currentChoice {
			resolved, err := engine.inferenceConfiguration(ctx, approver)
			if err != nil {
				return "", event.ID, err
			}

			providers.CloseResponsesTurn(review.turn)
			if purpose == actionReview {
				review.turn = providers.WithReviewResponsesTurn(ctx)
			} else {
				review.turn = providers.WithResponsesTurn(ctx)
			}
			choice, configuration = currentChoice, resolved
		}
		roundContext := withConversationModelSnapshot(review.turn, approver)
		approver, messages, err := engine.prepareContext(roundContext, approver, configuration, false, overhead)
		if errors.Is(err, errConversationModelChanged) {
			continue
		}
		if err != nil {
			return "", event.ID, err
		}
		if err := ctx.Err(); err != nil {
			return "", event.ID, err
		}

		request := providers.Request{
			Config: configuration.Provider, Model: configuration.Model, ReasoningLevel: configuration.ReasoningLevel,
			System: system, Messages: messages, Tools: tools, CacheKey: approverID,
		}
		if purpose == actionReview && configuration.Provider.Kind == "openai" && configuration.Model.ID == "codex-auto-review" {
			// Use Zentrale's decision contract for Codex's structured final output.
			request.OutputSchema = map[string]any{
				"type": "object", "additionalProperties": false,
				"properties": map[string]any{
					"allowed": map[string]any{"type": "boolean"},
					"reason":  map[string]any{"type": "string"},
					"blanket": map[string]any{"type": "boolean"},
				},
				"required": []string{"allowed", "reason", "blanket"},
			}
		}

		review.phase = "review model"
		result, err := engine.completeModel(roundContext, approverID, string(purpose), request)
		if errors.Is(err, errConversationModelChanged) {
			continue
		}
		if err != nil {
			return "", event.ID, err
		}
		if err := engine.recordUsage(approver, configuration, result, messages, overhead); err != nil {
			return "", event.ID, err
		}
		if err := engine.appendMessage(approverID, "assistant", result.Text, result.Wire, "", ""); err != nil {
			return "", event.ID, err
		}
		if len(result.Calls) == 0 {
			return result.Text, event.ID, nil
		}

		review.phase = "review inspection"
		if err := engine.inspectForApprover(ctx, requester, approver, result.Calls); err != nil {
			return "", event.ID, err
		}
		inspections++
	}

	if purpose == actionReview {
		return "", event.ID, errors.New("auto-approver inspection limit reached; action denied")
	}
	return "", event.ID, errors.New("goal completion audit inspection limit reached")
}

func (review *reviewInference) finish(engine *Engine) {
	if review.approverID != "" {
		engine.finishAgent(review.approverID, nil)
	}
	providers.CloseResponsesTurn(review.turn)
}
