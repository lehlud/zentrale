package agent

import (
	"context"
	"log/slog"

	"github.com/lklehnert/zentrale/domain"
)

// policyHandoverSetting is the installation-wide choice for the model that
// writes the handover. The attempt ledger uses its own resource kind.
const policyHandoverSetting = "policy_handover"

// PolicyHandoverSettings returns the configured handover model. An empty choice
// keeps the shared reviewer model of the affected conversation.
func (engine *Engine) PolicyHandoverSettings() (domain.PolicyHandoverSettings, error) {
	var settings domain.PolicyHandoverSettings

	encoded, err := engine.Store.Setting(policyHandoverSetting)
	if err == nil && encoded != "" {
		err = decode(encoded, &settings)
	}

	return settings, err
}

func (engine *Engine) SavePolicyHandover(settings domain.PolicyHandoverSettings) error {
	engine.configMu.Lock()
	defer engine.configMu.Unlock()

	// The handover writes a summary with its own reasoning level; only the
	// destination is a choice here.
	settings.Model.ReasoningLevel = ""
	if settings.Model.ProviderID == "" && settings.Model.ModelID == "" {
		settings.Model = domain.ModelChoice{}
	} else {
		if err := engine.requireProviderScope(settings.Model.ProviderID, ""); err != nil {
			return err
		}
		if _, err := engine.validateModelChoice(settings.Model); err != nil {
			return err
		}
	}

	if err := engine.Store.SetSetting(policyHandoverSetting, JSON(settings)); err != nil {
		return err
	}

	engine.Emit("policy_handover", "", settings)

	return nil
}

// policyHandoverDestination resolves where a rejected conversation is condensed.
// The installation-wide setting wins; without a usable choice the shared
// reviewer model keeps the handover inside the conversation's own scope.
func (engine *Engine) policyHandoverDestination(ctx context.Context, record domain.Agent) (domain.Agent, inferenceConfig, error) {
	approver, err := engine.familyApprover(record)
	if err != nil {
		return approver, inferenceConfig{}, err
	}

	settings, err := engine.PolicyHandoverSettings()
	if err != nil {
		return approver, inferenceConfig{}, err
	}

	if settings.Model.ModelID == "" {
		configuration, err := engine.inferenceConfiguration(ctx, approver)
		return approver, configuration, err
	}

	configuration, err := engine.configuredInference(ctx, settings.Model)
	if err != nil {
		// A removed provider or retired model must not disable recovery.
		slog.Warn("policy handover model unavailable; using the reviewer model",
			"agent", record.ID, "error", err)

		configuration, err = engine.inferenceConfiguration(ctx, approver)
	}

	return approver, configuration, err
}

// configuredInference builds a request destination from an explicit choice
// instead of a conversation's selected model.
func (engine *Engine) configuredInference(ctx context.Context, choice domain.ModelChoice) (inferenceConfig, error) {
	provider, err := engine.providerWithCredentials(ctx, choice.ProviderID)
	if err != nil {
		return inferenceConfig{}, err
	}

	model, err := engine.validateModelChoice(choice)

	return inferenceConfig{Provider: provider, Model: model, ReasoningLevel: choice.ReasoningLevel}, err
}
