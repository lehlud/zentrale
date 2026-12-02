package agent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lklehnert/zentrale/datastore"
	"github.com/lklehnert/zentrale/domain"
	"github.com/lklehnert/zentrale/providers"
)

func nextLiveResponse(t *testing.T, events <-chan domain.Event) domain.LiveResponse {
	t.Helper()
	return awaitLiveResponse(t, events, func(domain.LiveResponse) bool { return true })
}

func awaitLiveResponse(t *testing.T, events <-chan domain.Event, matches func(domain.LiveResponse) bool) domain.LiveResponse {
	t.Helper()
	timeout := time.NewTimer(2 * time.Second)
	defer timeout.Stop()

	for {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("live subscription closed")
			}

			if event.Type == "response" {
				var response domain.LiveResponse
				if err := decode(event.Data, &response); err != nil {
					t.Fatal(err)
				}

				if matches(response) {
					return response
				}
			}
		case <-timeout.C:
			t.Fatal("no matching live response")
		}
	}
}

func TestRetriedResponseReplacesDraftInsteadOfDuplicatingText(t *testing.T) {
	engine, record := testEngine(t, nil)
	events, unsubscribe := engine.Subscribe()
	defer unsubscribe()
	writer := engine.beginResponse(record.ID)
	start := nextLiveResponse(t, events)
	writer.append("old timed-out generation")
	writer.reset()
	reset := nextLiveResponse(t, events)
	if !reset.Snapshot {
		reset = nextLiveResponse(t, events)
	}
	if reset.ID != start.ID || !reset.Snapshot || reset.Text != "" || reset.Revision <= start.Revision {
		t.Fatal(reset)
	}
	writer.append("replacement generation")
	writer.finish("completed", "replacement generation")
	finished := nextLiveResponse(t, events)
	if !finished.Snapshot {
		finished = nextLiveResponse(t, events)
	}
	if finished.Status != "completed" || !finished.Snapshot || finished.Text != "replacement generation" {
		t.Fatal(finished)
	}
}

func TestLiveResponsesAreTransientOrderedAndRecoverable(t *testing.T) {
	engine, agent := testEngine(t, nil)
	events, unsubscribe := engine.Subscribe()
	defer unsubscribe()

	writer := engine.beginResponse(agent.ID)
	start := nextLiveResponse(t, events)
	if !start.Snapshot || start.Text != "" || start.Status != "running" {
		t.Fatal(start)
	}

	for range 100 {
		writer.append("é🙂")
	}

	delta := nextLiveResponse(t, events)
	if delta.Snapshot ||
		delta.Delta != strings.Repeat("é🙂", 100) ||
		delta.Revision != 1 ||
		delta.Text != "" {
		t.Fatal(delta)
	}

	reconnected, closeReconnect := engine.Subscribe()
	defer closeReconnect()

	snapshot := nextLiveResponse(t, reconnected)
	if snapshot.Text != delta.Delta || !snapshot.Snapshot || snapshot.Revision != 1 {
		t.Fatal(snapshot)
	}

	writer.append(" tail")
	writer.finish("completed", snapshot.Text+" tail")
	end := nextLiveResponse(t, events)
	if end.Status != "completed" || end.Text != snapshot.Text+" tail" || !end.Snapshot {
		t.Fatal(end)
	}

	rows, err := engine.Store.Events(0, 500)
	if err != nil {
		t.Fatal(err)
	}

	for _, event := range rows {
		if event.Type == "response" {
			t.Fatal("token frames were persisted to the database")
		}
	}

	engine.mu.Lock()
	remaining := len(engine.liveResponses)
	engine.mu.Unlock()

	if remaining != 0 {
		t.Fatal("finished draft retained", remaining)
	}
}

func TestCancelledLiveResponseDoesNotBecomeConversationHistory(t *testing.T) {
	engine, agent := testEngine(t, providerFunction(func(ctx context.Context, request providers.Request) (providers.Result, error) {
		request.OnText("Partial visible answer")
		<-ctx.Done()

		return providers.Result{}, ctx.Err()
	}))

	events, unsubscribe := engine.Subscribe()
	defer unsubscribe()

	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan error, 1)
	go func() {
		_, _, err := engine.completeVisible(ctx, agent.ID, providers.Request{})
		finished <- err
	}()
	nextLiveResponse(t, events)

	if update := nextLiveResponse(t, events); update.Delta != "Partial visible answer" {
		t.Fatal(update)
	}

	cancel()

	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}

	last := nextLiveResponse(t, events)
	if last.Status != "interrupted" || last.Text != "Partial visible answer" {
		t.Fatal(last)
	}

	messages, err := engine.loadHistory(agent.ID)
	if err != nil || len(messages) != 0 {
		t.Fatal("partial generation entered model history", messages, err)
	}
}

func TestRetriedLiveResponseReplacesTheDraftAndCommitsOnlyTheFinalAnswer(t *testing.T) {
	retry, finish := make(chan struct{}), make(chan struct{})
	engine, agent := testEngine(t, providerFunction(func(ctx context.Context, request providers.Request) (providers.Result, error) {
		request.OnText("Discard this draft")
		<-retry
		request.OnText(" and this pending frame")
		request.OnRetry(providers.Retry{Attempt: 2, MaxAttempts: 4})
		<-finish
		request.OnText("Recovered answer")
		return providers.Result{Text: "Recovered answer"}, nil
	}))
	events, unsubscribe := engine.Subscribe()
	defer unsubscribe()
	engine.setRunState(agent.ID, "model", nil)

	completed := make(chan domain.Message, 1)
	go func() {
		_, message, err := engine.completeVisible(context.Background(), agent.ID, providers.Request{})
		if err != nil {
			t.Error(err)
		}
		completed <- message
	}()
	start := nextLiveResponse(t, events)
	draft := nextLiveResponse(t, events)
	if draft.Delta != "Discard this draft" {
		t.Fatal(draft)
	}
	close(retry)
	reset := awaitLiveResponse(t, events, func(response domain.LiveResponse) bool {
		return response.Snapshot
	})
	if reset.ID != start.ID || !reset.Snapshot || reset.Text != "" || reset.Revision <= draft.Revision || reset.Status != "running" {
		t.Fatal("retry did not replace the entire draft", reset)
	}
	if state := engine.RunState(agent.ID); state.Phase != "retrying_model" {
		t.Fatal(state)
	}

	reconnected, disconnect := engine.Subscribe()
	defer disconnect()
	if snapshot := nextLiveResponse(t, reconnected); snapshot.Text != "" || snapshot.Revision != reset.Revision {
		t.Fatal("reconnect restored the discarded draft", snapshot)
	}
	close(finish)
	message := <-completed
	last := awaitLiveResponse(t, events, func(response domain.LiveResponse) bool {
		return response.Status != "running"
	})
	if last.Status != "completed" || last.Text != "Recovered answer" || message.ID != start.ID {
		t.Fatal(last, message)
	}
	if state := engine.RunState(agent.ID); state.Phase != "model" {
		t.Fatal(state)
	}
	if err := engine.persistMessage(message, nil, nil); err != nil {
		t.Fatal(err)
	}
	history, err := engine.loadHistory(agent.ID)
	if err != nil || len(history) != 1 || history[0].Content != "Recovered answer" {
		t.Fatal("discarded generation entered model history", history, err)
	}
}

func TestOutputLimitRetriesOnceWithAFocusedRequest(t *testing.T) {
	for _, test := range []struct {
		name        string
		fallback    string
		single      bool
		truncated   bool
		repeatLimit bool
	}{
		{name: "lower effort", fallback: "medium"},
		{name: "only original preset", fallback: "xhigh", truncated: true},
		{name: "remains bounded", fallback: "medium", repeatLimit: true},
		{name: "single attempt", single: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			limit := &providers.ResponseError{Reason: "max_output_tokens"}
			var calls int
			engine, record := testEngine(t, providerFunction(func(_ context.Context, request providers.Request) (providers.Result, error) {
				calls++
				if calls == 1 {
					request.OnText("discarded text")
					result := providers.Result{UsageKnown: true, InputTokens: 10, OutputTokens: 120}
					if test.truncated {
						result.Truncated, result.Text = true, "discarded text"
						result.Calls = []providers.Call{{Name: "unfinished call"}}
						return result, nil
					}
					return result, limit
				}
				if request.CacheKey != "thread" || request.System != "system" || request.ReasoningLevel != test.fallback ||
					len(request.Messages) != 2 || request.Messages[0].Content != "original task" ||
					!strings.Contains(request.Messages[1].Content, "one focused next step") {
					t.Fatalf("unexpected recovery request: %+v", request)
				}
				if test.repeatLimit {
					return providers.Result{}, limit
				}
				request.OnText("recovered")
				return providers.Result{Text: "recovered", UsageKnown: true, InputTokens: 20, OutputTokens: 30}, nil
			}))
			request := providers.Request{
				Config: domain.Provider{ID: "main-provider", Kind: "openai"},
				Model:  domain.LanguageModel{ID: "test", ReasoningLevels: []string{"xhigh", "medium"}},
				System: "system", CacheKey: "thread", ReasoningLevel: "xhigh", SingleAttempt: test.single,
				Messages: []domain.Message{{Role: "user", Content: "original task"}},
			}
			choice := domain.ModelChoice{ProviderID: request.Config.ID, ModelID: request.Model.ID, ReasoningLevel: "xhigh"}
			policy := ModelPresetPolicy{Configured: true, Presets: []domain.ModelChoice{choice}}
			if test.fallback == "medium" {
				choice.ReasoningLevel = "medium"
				policy.Presets = append(policy.Presets, choice)
			}
			if err := engine.Store.SetSetting("model_presets:"+ProjectModels, JSON(policy)); err != nil {
				t.Fatal(err)
			}

			events, unsubscribe := engine.Subscribe()
			defer unsubscribe()
			result, message, err := engine.completeVisible(t.Context(), record.ID, request)
			if test.single || test.repeatLimit {
				want := 2
				if test.single {
					want = 1
				}
				if !providers.IsOutputLimitError(err) || message.ID != "" || calls != want {
					t.Fatal(message, calls, err)
				}
				return
			}
			if err != nil || calls != 2 || message.Content != "recovered" || len(result.Calls) != 0 {
				t.Fatal(result, message, calls, err)
			}
			start := nextLiveResponse(t, events)
			reset := awaitLiveResponse(t, events, func(response domain.LiveResponse) bool {
				return response.Snapshot && response.Status == "running" && response.Text == ""
			})
			if start.ID != message.ID || reset.ID != message.ID || reset.Revision <= start.Revision {
				t.Fatal("retry created a second draft", start, reset, message)
			}
			now := time.Now()
			usage, err := engine.Store.UsageReport(t.Context(), datastore.UsageReportFilter{
				From: now.AddDate(0, 0, -1), To: now.AddDate(0, 0, 1),
			})
			var output int64
			for _, row := range usage {
				output += row.OutputTokens
			}
			if err != nil || output != 150 {
				t.Fatalf("both attempts must be metered: output=%d, error=%v", output, err)
			}
		})
	}
}
