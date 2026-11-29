package agent

import (
	"context"
	"errors"

	"github.com/lehlud/zentrale/domain"
	"github.com/lehlud/zentrale/providers"
)

var errConversationModelChanged = errors.New("conversation model changed during request preparation")

type conversationModelSnapshotKey struct{}

type conversationModelSnapshot struct {
	agentID string
	choice  domain.ModelChoice
}

func withConversationModelSnapshot(ctx context.Context, record domain.Agent) context.Context {
	return context.WithValue(ctx, conversationModelSnapshotKey{}, conversationModelSnapshot{
		agentID: record.ID,
		choice:  agentModelChoice(record),
	})
}

type reviewInference struct {
	turn          context.Context
	choice        domain.ModelChoice
	configuration inferenceConfig
}

func (review *reviewInference) prepare(ctx context.Context, engine *Engine, record domain.Agent) (context.Context, inferenceConfig, error) {
	choice := agentModelChoice(record)
	if review.turn == nil || review.choice != choice {
		configuration, err := engine.inferenceConfiguration(ctx, record)
		if err != nil {
			return nil, inferenceConfig{}, err
		}

		review.close()
		review.turn = providers.WithResponsesTurn(ctx)
		review.choice, review.configuration = choice, configuration
	}

	return withConversationModelSnapshot(review.turn, record), review.configuration, nil
}

func (review *reviewInference) close() {
	providers.CloseResponsesTurn(review.turn)
}

func (engine *Engine) conversationModelTargets(agentID string) (domain.Agent, domain.Agent, error) {
	var record domain.Agent
	if err := engine.Store.Load("agent", agentID, &record); err != nil {
		return record, domain.Agent{}, err
	}
	root, err := engine.approvalRoot(record)
	if err != nil {
		return root, domain.Agent{}, err
	}
	approver, err := engine.familyApprover(root)
	return root, approver, err
}

func (engine *Engine) ConversationModels(agentID string) (domain.ModelDefaults, error) {
	main, approver, err := engine.conversationModelTargets(agentID)
	if err != nil {
		return domain.ModelDefaults{}, err
	}
	current := func(record domain.Agent) domain.ModelChoice {
		choice := agentModelChoice(record)
		if resolved, err := engine.recordModelChoice(record); err == nil {
			return resolved
		}
		// Keep the old selection visible so a removed or disconnected model
		// can be replaced, even when it cannot currently be used for inference.
		return choice
	}
	return domain.ModelDefaults{Main: current(main), Approver: current(approver)}, nil
}

func (engine *Engine) SetConversationModel(agentID, role string, choice domain.ModelChoice) error {
	if role != "main" && role != "approver" {
		return errors.New("select the main agent or the auto-approver")
	}
	engine.configMu.Lock()
	defer engine.configMu.Unlock()
	main, approver, err := engine.conversationModelTargets(agentID)
	if err != nil {
		return err
	}
	target := main
	if role == "approver" {
		if main.ChatOwnerID != "" {
			return errors.New("the short-chat safety reviewer is configured by an administrator")
		}
		target = approver
	}
	if engine.agentRemoving(agentID) || engine.agentRemoving(target.ID) {
		return errAgentRemoving
	}
	if choice.ProviderID == "" || choice.ModelID == "" {
		return errors.New("select a model")
	}
	owner, err := engine.modelChoiceOwner(target, choice.ProviderID)
	if err != nil {
		return err
	}
	choice, err = engine.resolveScopedChoice(modelScope(target), owner, choice, role)
	if err != nil {
		return err
	}
	return engine.patchAgent(target.ID, map[string]any{
		"providerId": choice.ProviderID, "modelId": choice.ModelID, "reasoningLevel": choice.ReasoningLevel,
	})
}
