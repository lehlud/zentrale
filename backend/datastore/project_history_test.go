package datastore

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lklehnert/zentrale/domain"
)

func TestProjectHistoryRetainsInstructionsAndKeepsAbsolutePositions(t *testing.T) {
	store, err := Open("")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	for index, role := range []string{"user", "tool", "user", "event", "assistant", "event", "tool", "assistant", "tool"} {
		message := domain.Message{ID: fmt.Sprint(index), AgentID: "agent", Role: role}
		if err := store.Save("message", message.ID, message.AgentID, message); err != nil {
			t.Fatal(err)
		}
	}
	history, err := store.ProjectHistory(t.Context(), "agent", 2, 2, true)
	if err != nil || history.Total != 9 || len(history.Recent) != 2 || len(history.EarlierInstructions) != 3 {
		t.Fatalf("invalid projection: %+v, %v", history, err)
	}
	if history.Recent[0].ID != "7" || history.Recent[1].ID != "8" || history.EarlierInstructions[0].ID != "2" ||
		history.EarlierInstructions[1].ID != "3" || history.EarlierInstructions[2].ID != "5" {
		t.Fatalf("projection crossed the boundary or misordered messages: %+v", history)
	}
	history, err = store.ProjectHistory(t.Context(), "agent", 2, 2, false)
	if err != nil || len(history.EarlierInstructions) != 1 || history.EarlierInstructions[0].ID != "2" {
		t.Fatalf("main-agent projection included old events: %+v, %v", history, err)
	}
	history, err = store.ProjectHistory(t.Context(), "agent", 9, 2, false)
	if err != nil || len(history.EarlierInstructions) != 0 || history.Total != 9 {
		t.Fatalf("a context clear resurrected old instructions: %+v, %v", history, err)
	}
}

func TestRuntimeContextHistoryLoadsOneBaselineAndRecentUpdates(t *testing.T) {
	store, err := Open("")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	const agentID = "agent"
	for index := range 12 {
		id := fmt.Sprintf("message-%02d", index)
		message := domain.Message{ID: id, AgentID: agentID, Role: "user"}
		if err := store.Save("message", id, agentID, message); err != nil {
			t.Fatal(err)
		}
		state := domain.RuntimeContext{ID: fmt.Sprintf("state-%02d", index), AgentID: agentID, AfterID: id, Content: id}
		if err := store.Save("runtime_context", state.ID, agentID, state); err != nil {
			t.Fatal(err)
		}
	}
	view, err := store.RuntimeContextHistory(t.Context(), agentID, "message-09")
	if err != nil || len(view) != 4 || view[0].ID != "state-08" || view[1].AfterID != "message-09" || view[3].ID != "state-11" {
		t.Fatalf("incorrect baseline or recent updates: %+v, %v", view, err)
	}
	latest, err := store.RuntimeContextHistory(t.Context(), agentID, "")
	if err != nil || len(latest) != 1 || latest[0].ID != "state-11" {
		t.Fatalf("empty message history should use the current state: %+v, %v", latest, err)
	}
}

func BenchmarkProjectHistory(b *testing.B) {
	store, err := Open("")
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()

	for index := range 1_024 {
		message := domain.Message{ID: fmt.Sprint(index), AgentID: "agent", Role: "tool", Content: strings.Repeat("tool output\n", 1_000)}
		if index%128 == 0 {
			message.Role, message.Content = "user", "A project instruction."
		}
		if err := store.Save("message", message.ID, message.AgentID, message); err != nil {
			b.Fatal(err)
		}
	}
	b.Run("full", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := store.MessageHistory(b.Context(), "agent"); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("bounded", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := store.ProjectHistory(b.Context(), "agent", 0, 24, false); err != nil {
				b.Fatal(err)
			}
		}
	})
}
