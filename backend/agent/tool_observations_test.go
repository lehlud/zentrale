package agent

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/lklehnert/zentrale/domain"
	"github.com/lklehnert/zentrale/providers"
)

func TestProjectObservationsRecognizeOverlappingReadsAcrossTools(t *testing.T) {
	ctx := withToolFeedback(t.Context())
	for page := range 3 {
		observeProjectToolResult(ctx, "exec", map[string]any{
			"job": domain.Job{Output: observationPage(page, page*2)},
		})
		if takeProjectObservation(ctx) {
			t.Fatal("feedback before three repeated observations")
		}
	}
	observeProjectToolResult(ctx, workspaceInspectionAction, map[string]any{
		"items": []any{map[string]any{"content": observationPage(3, 6)}},
	})
	if !takeProjectObservation(ctx) {
		t.Fatal("repeated inspections did not trigger guidance")
	}

	observeProjectToolResult(ctx, "exec", map[string]any{"output": observationPage(4, 8)})
	if takeProjectObservation(ctx) {
		t.Fatal("feedback was triggered again on the following request")
	}
}

func TestProjectObservationsAllowNewEvidenceAndResetAfterEdits(t *testing.T) {
	ctx := withToolFeedback(context.Background())
	for page := range 8 {
		observeProjectToolResult(ctx, "exec", map[string]any{"output": observationPage(page, page*10)})
	}
	if takeProjectObservation(ctx) {
		t.Fatal("paging through new lines triggered feedback")
	}
	for page := range 3 {
		observeProjectToolResult(ctx, "exec", map[string]any{"output": observationPage(page, page*10)})
	}
	resetProjectObservations(ctx)
	if takeProjectObservation(ctx) {
		t.Fatal("a pending notice survived a recorded edit")
	}
	for page := range 3 {
		observeProjectToolResult(ctx, "exec", map[string]any{"output": observationPage(page, page*2)})
	}
	if takeProjectObservation(ctx) {
		t.Fatal("earlier observations caused a new notice after an edit")
	}
}

func TestProjectObservationPreservesPromptPrefixUntilItsToolResultRotatesOut(t *testing.T) {
	prompt := &projectPrompt{start: -1}
	ctx := withToolFeedback(context.WithValue(t.Context(), projectPromptKey{}, prompt))
	history := []domain.Message{{ID: "original", Role: "user", Content: "Find the cause."}}
	addToolRound := func(id string) {
		response := responseCalls(providers.Call{ID: id, Name: "read_file"})
		history = append(history,
			domain.Message{ID: "assistant-" + id, Role: "assistant", Wire: response.Wire},
			domain.Message{ID: "result-" + id, Role: "tool", CallID: id, Content: id},
		)
	}

	for page := range 4 {
		addToolRound(fmt.Sprint(page))
		observeProjectToolResult(ctx, "read_file", map[string]any{"content": observationPage(page, page*2)})
		anchorProjectObservation(ctx, history[len(history)-1].ID)
	}
	prepare := func() []domain.Message {
		t.Helper()
		view, err := recentProjectContext(domain.Agent{Role: "main"}, history, 0, nil, "", 128_000, 1000, 0, prompt)
		if err != nil {
			t.Fatal(err)
		}
		return view
	}
	first := prepare()
	if last := first[len(first)-1]; last.Role != "context" || last.Content != projectObservationNotice {
		t.Fatal("guidance was not placed after its source tool result")
	}

	resetProjectObservations(ctx)
	addToolRound("fresh")
	next := prepare()
	if len(next) <= len(first) || !reflect.DeepEqual(next[:len(first)], first) {
		t.Fatal("the next request rewrote the cached prefix")
	}

	for index := range recentProjectMessageLimit {
		addToolRound(fmt.Sprintf("later-%d", index))
	}
	if strings.Contains(JSON(prepare()), projectObservationNotice) {
		t.Fatal("historical guidance survived the context window of its evidence")
	}
}

func observationPage(page, start int) string {
	var output strings.Builder
	for index := range 10 {
		fmt.Fprintf(&output, "source.go:%d: Distinct source content for input %d.\n", page*100+index+1, start+index)
	}
	return output.String()
}
