package agent

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/lehlud/zentrale/domain"
	"github.com/lehlud/zentrale/providers"
)

func TestConversationModelsChangeDuringAnActiveTurn(t *testing.T) {
	started, continueTurn := make(chan struct{}), make(chan struct{})
	var mainCalls atomic.Int32
	requests := make(chan domain.ModelChoice, 8)
	engine, record := restartTestEngine(t, nil)
	engine.Provider = providerFunction(func(ctx context.Context, request providers.Request) (providers.Result, error) {
		if strings.HasPrefix(request.System, compactionInstructions) {
			return providers.Result{Text: "Retained context", UsageKnown: true}, nil
		}
		select {
		case requests <- domain.ModelChoice{ProviderID: request.Config.ID, ModelID: request.Model.ID, ReasoningLevel: request.ReasoningLevel}:
		case <-ctx.Done():
			return providers.Result{}, ctx.Err()
		}
		if request.System == goalReviewInstructions {
			return goalVerdict("complete", "Finished", "Test output", "", ""), nil
		}
		if mainCalls.Add(1) == 1 {
			close(started)
			select {
			case <-ctx.Done():
				return providers.Result{}, ctx.Err()
			case <-continueTurn:
				return providers.Result{Text: "Working", Phase: "commentary", UsageKnown: true}, nil
			}
		}
		return providers.Result{Text: "Done", UsageKnown: true}, nil
	})
	child, err := engine.CreateWithModels(record.ProjectID, "Child", domain.ModelChoice{}, domain.ModelChoice{}, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	defaults, err := engine.ModelDefaults()
	if err != nil {
		t.Fatal(err)
	}
	main := domain.ModelChoice{ProviderID: "approver-provider", ModelID: "updated-main", ReasoningLevel: "high"}
	approver := domain.ModelChoice{ProviderID: "main-provider", ModelID: "updated-reviewer", ReasoningLevel: "low"}
	for _, choice := range []domain.ModelChoice{main, approver} {
		model := domain.LanguageModel{ID: choice.ModelID, ProviderID: choice.ProviderID, ContextWindow: 128000, ReasoningLevels: []string{"low", "medium", "high", "xhigh"}}
		if err := engine.Store.Save("model", modelResourceID(choice.ProviderID, choice.ModelID), choice.ProviderID, model); err != nil {
			t.Fatal(err)
		}
	}

	if err := engine.Prompt(record.ID, "Finish the current task"); err != nil {
		t.Fatal(err)
	}
	waitForRestartProvider(t, engine, record.ID, started)
	if err := engine.SetConversationModel(child.ID, "main", main); err != nil {
		t.Fatal(err)
	}
	if err := engine.SetConversationModel(record.ID, "approver", approver); err != nil {
		t.Fatal(err)
	}
	// A compaction finishing with an older snapshot only saves its context.
	record.Summary = "Saved context"
	if err := engine.saveAgentContext(record); err != nil {
		t.Fatal(err)
	}
	if choices, err := engine.ConversationModels(child.ID); err != nil || choices.Main != main || choices.Approver != approver {
		t.Fatal("expected the current main and shared approver settings", choices, err)
	}
	close(continueTurn)
	if final := waitForAgent(t, engine, record.ID); final.Status != "idle" || agentModelChoice(final) != main {
		t.Fatal(final)
	}
	if len(requests) != 3 {
		t.Fatalf("expected the original request, next main request and goal review, got %d", len(requests))
	}
	for _, want := range []domain.ModelChoice{defaults.Main, main, approver} {
		if got := <-requests; got != want {
			t.Fatalf("request used %+v, want %+v", got, want)
		}
	}
	if after, err := engine.ModelDefaults(); err != nil || after != defaults {
		t.Fatal("per-conversation update changed global defaults", after, err)
	}
	var savedChild domain.Agent
	if err := engine.Store.Load("agent", child.ID, &savedChild); err != nil || agentModelChoice(savedChild) != agentModelChoice(child) {
		t.Fatal("updating the main agent changed the subagent's model", savedChild, err)
	}
}

func TestConversationModelsChangeBetweenReviewRounds(t *testing.T) {
	reviews := []struct {
		name   string
		system string
		final  providers.Result
		run    func(context.Context, *Engine, domain.Agent) error
	}{
		{
			name:   "approval",
			system: approverInstructions,
			final:  providers.Result{Text: `{"allowed":true,"reason":"Verified","blanket":false}`, UsageKnown: true},
			run: func(ctx context.Context, engine *Engine, record domain.Agent) error {
				_, err := engine.approve(ctx, record, interaction{Action: "write_file"})
				return err
			},
		},
		{
			name:   "goal review",
			system: goalReviewInstructions,
			final:  goalVerdict("complete", "Verified", "Inspection evidence", "", ""),
			run: func(ctx context.Context, engine *Engine, record domain.Agent) error {
				_, _, err := engine.reviewGoal(ctx, record, domain.Goal{Objective: "Verify the result"}, domain.Message{Content: "Done"})
				return err
			},
		},
	}

	for _, review := range reviews {
		t.Run(review.name, func(t *testing.T) {
			engine, record := testEngine(t, nil)
			current, err := engine.ConversationModels(record.ID)
			if err != nil {
				t.Fatal(err)
			}
			next := domain.ModelChoice{ProviderID: "main-provider", ModelID: "new-reviewer", ReasoningLevel: "high"}
			model := domain.LanguageModel{ID: next.ModelID, ProviderID: next.ProviderID, ContextWindow: 128000, ReasoningLevels: []string{"low", "high"}}
			if err := engine.Store.Save("model", modelResourceID(next.ProviderID, next.ModelID), next.ProviderID, model); err != nil {
				t.Fatal(err)
			}

			approver, err := engine.familyApprover(record)
			if err != nil {
				t.Fatal(err)
			}
			const evidence = "review-inspection-evidence"
			if _, err := engine.note(approver, "note_save", map[string]any{"title": evidence, "content": "Verified"}); err != nil {
				t.Fatal(err)
			}
			var choices []domain.ModelChoice
			var compactionInputs []domain.ModelChoice
			engine.Provider = providerFunction(func(_ context.Context, request providers.Request) (providers.Result, error) {
				choice := domain.ModelChoice{ProviderID: request.Config.ID, ModelID: request.Model.ID, ReasoningLevel: request.ReasoningLevel}
				if strings.HasPrefix(request.System, compactionInstructions) {
					if !strings.Contains(JSON(request.Messages), evidence) {
						t.Fatal("review inspection result was missing from the transferred context")
					}
					compactionInputs = append(compactionInputs, choice)
					return providers.Result{Text: evidence, UsageKnown: true}, nil
				}
				if request.System != review.system {
					t.Fatal("unexpected inference", request.System)
				}
				choices = append(choices, choice)
				if len(choices) == 1 {
					if err := engine.SetConversationModel(record.ID, "approver", next); err != nil {
						return providers.Result{}, err
					}
					return providers.Result{
						Calls: []providers.Call{{ID: "inspect-notes", Name: "inspect", Arguments: map[string]any{
							"action": "note_list", "arguments": "{}",
						}}},
						Wire:       `[{"type":"function_call","call_id":"inspect-notes","name":"inspect","arguments":"{\"action\":\"note_list\",\"arguments\":\"{}\"}"}]`,
						UsageKnown: true,
					}, nil
				}
				if !strings.Contains(JSON(request.Messages), evidence) {
					t.Fatal("review continued without the inspection evidence")
				}
				return review.final, nil
			})

			if err := review.run(context.Background(), engine, record); err != nil {
				t.Fatal(err)
			}
			if len(choices) != 2 || choices[0] != current.Approver || choices[1] != next {
				t.Fatalf("review used %+v, want %+v then %+v", choices, current.Approver, next)
			}
			if len(compactionInputs) != 1 || compactionInputs[0].ProviderID != next.ProviderID || compactionInputs[0].ModelID != next.ModelID {
				t.Fatalf("context transfer used %+v, want the destination model %+v", compactionInputs, next)
			}
		})
	}
}

func TestConversationModelsRejectStalePreparedRequest(t *testing.T) {
	engine, record := testEngine(t, providerFunction(func(context.Context, providers.Request) (providers.Result, error) {
		t.Fatal("stale selection reached the provider")
		return providers.Result{}, nil
	}))
	ctx := withConversationModelSnapshot(context.Background(), record)
	configuration, err := engine.inferenceConfiguration(ctx, record)
	if err != nil {
		t.Fatal(err)
	}
	next := domain.ModelChoice{ProviderID: "approver-provider", ModelID: "test"}
	if err := engine.SetConversationModel(record.ID, "main", next); err != nil {
		t.Fatal(err)
	}
	request := providers.Request{Config: configuration.Provider, Model: configuration.Model, ReasoningLevel: configuration.ReasoningLevel}
	if _, _, err := engine.completeVisible(ctx, record.ID, request); !errors.Is(err, errConversationModelChanged) {
		t.Fatalf("stale prepared request returned %v", err)
	}
}
