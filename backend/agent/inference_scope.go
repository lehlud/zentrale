package agent

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lklehnert/zentrale/domain"
)

// Native wire formats and encrypted reasoning are not portable across accounts,
// providers or models. Project agents and reviewers resume from their bounded
// history views. Standalone chat agents rebuild a portable checkpoint if needed.
func (engine *Engine) ensureInferenceScope(
	ctx context.Context,
	agent domain.Agent,
	configuration inferenceConfig,
	history []domain.Message,
	offset int,
) (domain.Agent, int, error) {
	owner := nativeContextOwner(configuration)
	var scope domain.InferenceScope
	err := engine.Store.Load("inference_scope", agent.ID, &scope)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return agent, 0, err
	}
	if scope.Owner == owner {
		return agent, scope.WireStart, nil
	}
	if scope.Owner != "" {
		if agent.ChatOwnerID == "" || agent.Role == "approver" {
			// These messages were recorded before admission of the new model.
			// Their text and tool results are still available to the bounded view.
			scope.WireStart = offset + len(history)
			agent, err = engine.resetInferenceCheckpoint(agent, scope.WireStart)
		} else {
			agent, err = engine.rebuildInferenceCheckpoint(ctx, agent, configuration, history)
		}
		if err != nil {
			return agent, 0, err
		}
	}
	if scope.Owner == "" && agent.BranchParentID != "" && agent.ChatOwnerID == "" {
		// Older branches did not record the source conversation's wire boundary.
		scope.WireStart = offset + len(history)
	}
	scope.AgentID, scope.Owner = agent.ID, owner
	err = engine.Store.Save("inference_scope", agent.ID, agent.ID, scope)
	return agent, scope.WireStart, err
}

func (engine *Engine) resetInferenceCheckpoint(agent domain.Agent, historyLength int) (domain.Agent, error) {
	var checkpoint nativeContext
	err := engine.Store.LoadFields("native_context", agent.ID, &checkpoint, []string{"start"})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return agent, err
	}
	if err == nil {
		// A native checkpoint may have moved the boundary past the recent
		// text. Recover that text while honoring an explicit clear or rotation.
		floor, err := engine.contextFloor(agent.ID, historyLength)
		if err != nil {
			return agent, err
		}
		agent.ContextStart = floor
	}
	agent.ContextTokens = 0
	if err := engine.saveAgentContext(agent); err != nil {
		return agent, err
	}
	return agent, engine.Store.Remove("native_context", agent.ID)
}

func (engine *Engine) rebuildInferenceCheckpoint(ctx context.Context, agent domain.Agent, configuration inferenceConfig, history []domain.Message) (domain.Agent, error) {
	start := min(max(agent.ContextStart, 0), len(history))
	floor, err := engine.contextFloor(agent.ID, len(history))
	if err != nil {
		return agent, err
	}
	start = max(start, floor)
	checkpoints, err := engine.listAll("native_context", &agent.ID)
	if err != nil {
		return agent, err
	}
	if len(checkpoints) > 0 {
		start = floor
	}

	if len(history[start:]) > 0 || agent.Summary != "" {
		agent, err = engine.compactContext(ctx, agent, configuration, modelHistory(history[start:], configuration.Model.ContextWindow), len(history))
		if err != nil {
			return agent, err
		}
	}
	return agent, engine.Store.Remove("native_context", agent.ID)
}

func (engine *Engine) contextFloor(agentID string, historyLength int) (int, error) {
	start, err := engine.loadContextFloor(agentID)
	return min(start, historyLength), err
}

func (engine *Engine) loadContextFloor(agentID string) (int, error) {
	var boundary struct {
		Start int `json:"start"`
	}
	err := engine.Store.Load("context_boundary", agentID, &boundary)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return max(boundary.Start, 0), nil
}
