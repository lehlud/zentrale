package agent

import (
	"context"
	"database/sql"
	"errors"

	"github.com/lehlud/zentrale/domain"
)

// Native wire formats and encrypted reasoning are not portable across accounts,
// providers or models. Project agents can resume from their bounded transcript
// view. Chats and reviewers rebuild a portable checkpoint when needed.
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
		if agent.ChatOwnerID == "" && agent.Role != "approver" {
			// These messages were recorded before admission of the new model.
			// Their text and tool results are still available to the bounded view.
			scope.WireStart = len(history)
			agent, err = engine.resetProjectInferenceCheckpoint(agent, len(history))
		} else {
			agent, err = engine.rebuildInferenceCheckpoint(ctx, agent, configuration, history, offset)
		}
		if err != nil {
			return agent, 0, err
		}
	}
	if scope.Owner == "" && agent.BranchParentID != "" && agent.ChatOwnerID == "" {
		// Older branches did not record the source conversation's wire boundary.
		scope.WireStart = len(history)
	}
	scope.AgentID, scope.Owner = agent.ID, owner
	err = engine.Store.Save("inference_scope", agent.ID, agent.ID, scope)
	return agent, scope.WireStart, err
}

func (engine *Engine) resetProjectInferenceCheckpoint(agent domain.Agent, historyLength int) (domain.Agent, error) {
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

func (engine *Engine) rebuildInferenceCheckpoint(ctx context.Context, agent domain.Agent, configuration inferenceConfig, history []domain.Message, offset int) (domain.Agent, error) {
	if offset > 0 {
		var err error
		history, err = engine.Store.MessageHistory(ctx, agent.ID)
		if err != nil {
			return agent, err
		}
	}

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
	rows, err := engine.listAll("context_boundary", &agentID)
	if err != nil || len(rows) == 0 {
		return 0, err
	}

	var boundary struct {
		Start int `json:"start"`
	}
	if err := decode(JSON(rows[0]), &boundary); err != nil {
		return 0, err
	}

	return min(max(boundary.Start, 0), historyLength), nil
}
