package agent

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/lehlud/zentrale/domain"
	"github.com/lehlud/zentrale/providers"
)

func TestProjectContextUsesCurrentRuntimeStateAndPreservesAuditHistory(t *testing.T) {
	engine, agent := testEngine(t, providerFunction(func(context.Context, providers.Request) (providers.Result, error) {
		t.Fatal("context preparation unexpectedly called a model")
		return providers.Result{}, nil
	}))

	_ = engine.appendMessage(agent.ID, "user", "Keep existing work.", "", "", "")
	configuration := inferenceConfig{Model: domain.LanguageModel{ContextWindow: 128000}}
	_, first, err := engine.prepareContext(context.Background(), agent, configuration, false)
	if err != nil {
		t.Fatal(err)
	}

	system := engine.buildSystemPrompt(agent)
	_, err = engine.updatePlan(
		agent,
		map[string]any{
			"plan": []any{
				map[string]any{
					"step":   "Verify the change",
					"status": "in_progress",
				},
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	_, second, err := engine.prepareContext(context.Background(), agent, configuration, false)
	if err != nil ||
		engine.buildSystemPrompt(agent) != system ||
		len(second) != len(first) ||
		second[0].ID == first[0].ID ||
		!strings.Contains(second[0].Content, "Verify the change") ||
		!reflect.DeepEqual(first[1:], second[1:]) {
		t.Fatal("runtime change lost the current snapshot or changed the recent messages", err)
	}

	_, again, err := engine.prepareContext(context.Background(), agent, configuration, false)
	if err != nil || !reflect.DeepEqual(second, again) {
		t.Fatal("unchanged state created duplicate snapshots", err)
	}

	history, _ := engine.loadHistory(agent.ID)
	if len(history) != 1 || history[0].Role != "user" {
		t.Fatal("runtime metadata leaked into the visible transcript")
	}
	snapshots, err := engine.listAll("runtime_context", &agent.ID)
	if err != nil || len(snapshots) != 2 {
		t.Fatal("runtime audit snapshots were lost", err)
	}
}

func TestProjectContextKeepsNotesAndRecentToolResultsWithSelectiveHistory(t *testing.T) {
	engine, record := testEngine(t, providerFunction(func(context.Context, providers.Request) (providers.Result, error) {
		t.Fatal("preparing routine project context called a summarization model")
		return providers.Result{}, nil
	}))
	saveMessage := func(role, content, wire, callID, toolName string) {
		t.Helper()
		if err := engine.appendMessage(record.ID, role, content, wire, callID, toolName); err != nil {
			t.Fatal(err)
		}
	}

	saveMessage("user", "Keep the checkpoint intact.", "", "", "")
	saveMessage("assistant", "Archive marker: checksum 891.", "", "", "")
	for index := range recentProjectMessageLimit + 4 {
		saveMessage("assistant", fmt.Sprintf("Old observation %02d", index), "", "", "")
	}
	saveMessage("assistant", strings.Repeat("Oversized observation. ", 2_500), "", "", "")
	saveMessage("user", "Current correction: inspect the build log.", "", "", "")
	call := responseCalls(providers.Call{ID: "recent-call", Name: "read_file", Arguments: map[string]any{"path": "log.txt"}})
	saveMessage("assistant", "", call.Wire, "", "")
	saveMessage("tool", "Build passed at the latest checkpoint.", "", "recent-call", "read_file")

	for index := range 10 {
		if _, err := engine.note(record, "note_save", map[string]any{
			"title": fmt.Sprintf("Note %d", index), "content": fmt.Sprintf("Full note body %d.", index),
		}); err != nil {
			t.Fatal(err)
		}
	}
	const window, overhead = 8192, 1200
	configuration := inferenceConfig{Model: domain.LanguageModel{ContextWindow: window}}
	prepared, messages, err := engine.prepareContext(t.Context(), record, configuration, false, overhead)
	if err != nil {
		t.Fatal(err)
	}
	if prepared.ContextStart != record.ContextStart || estimatedMessageTokens(messages)+overhead > window*70/100 {
		t.Fatal("routine inference moved the persisted boundary or exceeded the prompt budget")
	}
	encoded := JSON(messages)
	for index := range 10 {
		if !strings.Contains(encoded, fmt.Sprintf("Full note body %d.", index)) {
			t.Fatalf("note %d missing from prompt", index)
		}
	}
	if !strings.Contains(encoded, "Keep the checkpoint intact.") || !strings.Contains(encoded, "Current correction: inspect the build log.") ||
		strings.Contains(encoded, "Archive marker") || strings.Contains(encoded, "Old observation 00") ||
		strings.Contains(encoded, "Oversized observation") ||
		messages[len(messages)-2].Wire != call.Wire || messages[len(messages)-1].CallID != "recent-call" {
		t.Fatal("recent context omitted required inputs or carried older observations")
	}
	found, err := engine.threadHistory(record, map[string]any{"search": "checksum 891", "limit": 1})
	if err != nil || !strings.Contains(JSON(found), "Archive marker: checksum 891.") {
		t.Fatal("older observations cannot be retrieved selectively", err)
	}
}

func TestProjectContextKeepsParentAssignmentOutsideTheRecentWindow(t *testing.T) {
	worker := domain.Agent{ID: "worker", Role: "subagent"}
	assignment := domain.Message{ID: "assignment", AgentID: worker.ID, Role: "event", Content: JSON(map[string]any{
		"kind": "agent_coordination", "origin": "parent_agent", "recipientAgentId": worker.ID, "text": "Inspect the build log.",
	})}
	history := []domain.Message{assignment}
	for range recentProjectMessageLimit {
		history = append(history, domain.Message{Role: "assistant", Content: "Progress observation."})
	}
	messages, err := recentProjectContext(worker, history, 0, nil, "", 16_000, 1_000)
	if err != nil || len(messages) != recentProjectMessageLimit+1 || !reflect.DeepEqual(messages[0], assignment) {
		t.Fatal("window lost the parent task or changed its role", err)
	}
}

func TestProjectContextRetainsOriginalInstructionsWhenTheyFit(t *testing.T) {
	agent := domain.Agent{ID: "agent", Role: "main"}
	originals := make([]domain.Message, 21)
	for index := range originals {
		originals[index] = domain.Message{
			ID:      fmt.Sprintf("original-%d", index),
			Role:    "user",
			Content: fmt.Sprintf("Instruction %d: %s", index, strings.Repeat("Keep the shared data unchanged. ", 20)),
		}
	}
	history := append([]domain.Message(nil), originals...)
	for range recentProjectMessageLimit + 1 {
		history = append(history, domain.Message{Role: "assistant", Content: "Progress observation."})
	}
	const overhead = 1200
	for _, window := range []int{128000, 8192} {
		view, err := recentProjectContext(agent, history, 0, nil, "", window, overhead)
		if err != nil || estimatedMessageTokens(view)+overhead > window*70/100 {
			t.Fatalf("invalid project context for window %d: %v", window, err)
		}
		var retained []domain.Message
		for _, message := range view {
			if message.Role == "user" {
				retained = append(retained, message)
			}
		}
		notice := strings.Contains(JSON(view), "outside this context budget")
		if window == 128000 {
			if !reflect.DeepEqual(retained, originals) || notice {
				t.Fatal("original instructions that fit were left out of the prompt")
			}
		} else if len(retained) >= len(originals) || !notice ||
			len(retained) < 4 || retained[0].ID != originals[0].ID ||
			retained[len(retained)-1].ID != originals[len(originals)-1].ID {
			t.Fatal("small context lost required originals or discarded instructions that fit")
		}
	}
}

func TestRetainedInstructionsKeepQuestionAnswerPairsWhole(t *testing.T) {
	history := []domain.Message{{ID: "original", Role: "user", Content: "Initial request"}}
	pair := "Question: Delete production? Answer: NO. " + strings.Repeat("preserve production; ", 100)
	history = append(history, domain.Message{ID: "answer", Role: "user", Content: pair})

	for index := range 4 {
		history = append(history, domain.Message{
			ID:      fmt.Sprint(index),
			Role:    "user",
			Content: "New correction",
		})
	}

	view := retainedInstructions(history, "main", len(history), 30)
	if strings.Contains(JSON(view), "Question:") ||
		!strings.Contains(JSON(view), "outside this context budget") {
		t.Fatal("oversized original was cut into a partial grant", view)
	}

	view = retainedInstructions(history, "main", len(history), 4000)
	if !strings.Contains(JSON(view), pair) {
		t.Fatal("complete question and answer were not retained")
	}
}

func TestReviewerHistoryUsesAnIndependentBudgetWithoutSummaryCalls(t *testing.T) {
	messages := []domain.Message{}
	for index := range 30 {
		messages = append(messages,
			domain.Message{
				ID:   fmt.Sprint(index),
				Role: "event",
				Content: JSON(map[string]any{
					"action":      "exec",
					"mainAgentId": "main",
					"arguments":   map[string]any{"command": "ls"},

					"userInstructions": strings.Repeat("Do not delete files. ", 30),
				}),
			},
			domain.Message{Role: "assistant", Content: `{"allowed":true,"reason":"","blanket":false}`},
		)
	}

	view, err := budgetReviewHistory(messages, 2048, 500)
	if err != nil ||
		len(view) >= len(messages) ||
		view[len(view)-2].ID != messages[len(messages)-2].ID ||
		!strings.Contains(view[0].Content, strings.Repeat("Do not delete files. ", 30)) {
		t.Fatal("current review lost or older reviews unbounded", len(view), err)
	}

	if estimatedMessageTokens(view)+500 > 2048*70/100+100 {
		t.Fatal("review budget exceeded")
	}

	if len(messages) != 60 {
		t.Fatal("audit history changed")
	}

	if _, err := budgetReviewHistory(messages, 512, 500); err == nil {
		t.Fatal("oversized mandatory instructions silently dropped")
	}
}

func TestReviewerLoadsRecentGroupsAndPreservesTheAuditBoundary(t *testing.T) {
	engine, record := testEngine(t, nil)
	approver, err := engine.familyApprover(record)
	if err != nil {
		t.Fatal(err)
	}
	for group := range reviewHistoryGroups + 8 {
		content := JSON(map[string]any{
			"mainAgentId": record.ID, "action": "exec",
			"arguments":        map[string]any{"command": fmt.Sprintf("review-group-%d-marker", group)},
			"userInstructions": "Preserve original user restrictions.",
		})
		if err := engine.appendMessage(approver.ID, "event", content, "", "", ""); err != nil {
			t.Fatal(err)
		}
		if err := engine.appendMessage(approver.ID, "assistant", `{"allowed":true}`, "", "", ""); err != nil {
			t.Fatal(err)
		}
	}
	history, offset, err := engine.Store.ReviewHistory(context.Background(), approver.ID, reviewHistoryGroups)
	if err != nil || offset != 16 || len(history) != reviewHistoryGroups*2 || history[0].Role != "event" {
		t.Fatalf("review window has offset %d, %d messages: %v", offset, len(history), err)
	}

	// Rotation stores an absolute boundary, which must not become relative to
	// the shorter window. The new review still needs the original instructions.
	approver.ContextStart = offset + 4
	if err := engine.saveAgentContext(approver); err != nil {
		t.Fatal(err)
	}
	configuration, err := engine.inferenceConfiguration(context.Background(), approver)
	if err != nil {
		t.Fatal(err)
	}
	prepared, messages, err := engine.prepareContext(context.Background(), approver, configuration, false)
	view := JSON(messages)
	if err != nil || prepared.ContextStart != approver.ContextStart ||
		strings.Contains(view, "review-group-9-marker") || !strings.Contains(view, "review-group-10-marker") ||
		!strings.Contains(view, "Preserve original user restrictions.") {
		t.Fatalf("review window did not respect the saved boundary: %v", err)
	}
	fullHistory, err := engine.loadHistory(approver.ID)
	if err != nil || len(fullHistory) != offset+len(history) {
		t.Fatalf("original audit history was lost: %d messages, %v", len(fullHistory), err)
	}
}

type compactingProvider struct {
	providerFunction
	compact func(context.Context, providers.Request) (providers.Result, error)
}

func (provider compactingProvider) Compact(ctx context.Context, request providers.Request) (providers.Result, error) {
	return provider.compact(ctx, request)
}

func TestNativeCheckpointReplaySwitchAndUnsupportedFallback(t *testing.T) {
	compactions := 0
	provider := compactingProvider{
		providerFunction: func(context.Context, providers.Request) (providers.Result, error) {
			return providers.Result{
				Text:       "Portable state: preserve the checkpoint and finish testing.",
				UsageKnown: true,
			}, nil
		},
		compact: func(context.Context, providers.Request) (providers.Result, error) {
			compactions++
			return providers.Result{
				Wire:       `[{"type":"message","role":"user","content":"kept original"},{"type":"compaction","encrypted_content":"opaque-native-state"}]`,
				UsageKnown: true,
			}, nil
		},
	}

	engine, agent := testEngine(t, provider)
	_ = engine.appendMessage(agent.ID, "user", "Do not delete the checkpoint.", "", "", "")
	_ = engine.appendMessage(agent.ID, "assistant", strings.Repeat("Old inspection. ", 1200), "", "", "")
	configuration := inferenceConfig{
		Provider: domain.Provider{
			ID:   "one",
			Kind: "openai",
		},
		Model: domain.LanguageModel{
			ID:            "test",
			ContextWindow: 12000,
		},
	}

	compacted, messages, err := engine.prepareContext(context.Background(), agent, configuration, true)
	if err != nil || compactions != 1 || compacted.ContextStart != 2 || messages[0].Wire == "" {
		t.Fatal(compacted, err)
	}

	wire := messages[0].Wire
	_, replay, err := engine.prepareContext(context.Background(), compacted, configuration, false)
	if err != nil || replay[0].Wire != wire || compactions != 1 {
		t.Fatal("canonical checkpoint was rewritten", err)
	}

	configuration.Provider = domain.Provider{ID: "two", Kind: "anthropic"}
	engine.Provider = provider.providerFunction
	updated, portable, err := engine.prepareContext(context.Background(), compacted, configuration, true)
	if err != nil ||
		updated.Summary == "" ||
		strings.Contains(JSON(portable), "opaque-native-state") ||
		!strings.Contains(JSON(portable), "Do not delete") {
		t.Fatal("cross-provider recovery lost originals or leaked opaque state", updated, err)
	}

	engine.Provider = compactingProvider{
		providerFunction: provider.providerFunction,
		compact: func(context.Context, providers.Request) (providers.Result, error) {
			return providers.Result{}, providers.ErrCompactionUnsupported
		},
	}

	if _, _, err := engine.prepareContext(context.Background(), updated, configuration, true); err != nil {
		t.Fatal("unsupported compaction blocked portable recovery", err)
	}
}

func TestProviderSwitchPreservesAnExplicitlyClearedContext(t *testing.T) {
	engine, agent := testEngine(t, providerFunction(func(_ context.Context, request providers.Request) (providers.Result, error) {
		if strings.Contains(JSON(request.Messages), "forgotten original") {
			t.Fatal("cleared history entered the destination compactor")
		}

		return providers.Result{Text: "Continue the new task.", UsageKnown: true}, nil
	}))

	_ = engine.appendMessage(agent.ID, "user", "forgotten original", "", "", "")
	configuration := inferenceConfig{
		Provider: domain.Provider{
			ID:   "one",
			Kind: "openai",
		},
		Model: domain.LanguageModel{
			ID:            "model",
			ContextWindow: 16000,
		},
	}
	if _, _, err := engine.prepareContext(context.Background(), agent, configuration, false); err != nil {
		t.Fatal(err)
	}

	if _, err := engine.manageContext(context.Background(), agent, "context_clear", nil); err != nil {
		t.Fatal(err)
	}

	_ = engine.appendMessage(agent.ID, "user", "new task", "", "", "")
	_ = engine.Store.Load("agent", agent.ID, &agent)
	configuration.Provider = domain.Provider{ID: "two", Kind: "gemini"}
	_, view, err := engine.prepareContext(context.Background(), agent, configuration, false)
	if err != nil ||
		strings.Contains(JSON(view), "forgotten original") ||
		!strings.Contains(JSON(view), "new task") {
		t.Fatal("cleared instructions reappeared", view, err)
	}
}

func TestRuntimeStateSurvivesAnOmittedHistoryAnchor(t *testing.T) {
	history := []domain.Message{{ID: "one"}, {ID: "omitted"}, {ID: "current"}}
	snapshots := []runtimeContext{
		{
			ID:      "initial",
			Content: "initial notes",
		},
		{
			ID:      "latest",
			AfterID: "omitted",
			Content: "current notes",
		},
	}

	view := runtimeContextView(history, []domain.Message{history[0], history[2]}, 0, snapshots)
	if !strings.Contains(JSON(view), "current notes") {
		t.Fatal("latest state disappeared with its omitted anchor")
	}
}

func TestPrivateInstructionRecoveryDoesNotReadOtherAgents(t *testing.T) {
	engine, agent := testEngine(t, providerFunction(func(context.Context, providers.Request) (providers.Result, error) {
		t.Fatal("private instruction recovery contacted a model")
		return providers.Result{}, nil
	}))

	for _, id := range []string{agent.ID, "another-agent"} {
		instruction := domain.Message{ID: id, AgentID: id, Role: "user", Content: id + " instruction"}
		if err := engine.Store.Save("instruction", id, agent.ProjectID, instruction); err != nil {
			t.Fatal(err)
		}
	}

	rows, err := engine.ownInstructions(agent)
	if err != nil || len(rows) != 1 || stringArg(rows[0], "agentId") != agent.ID {
		t.Fatal("private tool crossed agent scope", rows, err)
	}
}
