package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/lklehnert/zentrale/domain"
)

func TestProjectObservationsRecognizeOverlappingReadsAcrossTools(t *testing.T) {
	ctx := withToolFeedback(t.Context())
	for page := range 3 {
		observeProjectToolResult(ctx, "exec", map[string]any{
			"job": domain.Job{Output: observationPage(page, page*2)},
		})
		if feedback := projectObservationFeedback(ctx); len(feedback) != 0 {
			t.Fatalf("feedback before three repeated observations: %v", feedback)
		}
	}
	observeProjectToolResult(ctx, "read_file", map[string]any{"content": observationPage(3, 6)})
	if feedback := projectObservationFeedback(ctx); len(feedback) != 1 || feedback[0].Role != "context" || feedback[0].Content != projectObservationNotice {
		t.Fatalf("next model round did not receive guidance after repeated inspections: %v", feedback)
	}

	observeProjectToolResult(ctx, "exec", map[string]any{"output": observationPage(4, 8)})
	if feedback := projectObservationFeedback(ctx); len(feedback) != 0 {
		t.Fatalf("feedback was repeated on the following request: %v", feedback)
	}
}

func TestProjectObservationsAllowNewEvidenceAndResetAfterEdits(t *testing.T) {
	ctx := withToolFeedback(context.Background())
	for page := range 8 {
		observeProjectToolResult(ctx, "exec", map[string]any{"output": observationPage(page, page*10)})
	}
	if feedback := projectObservationFeedback(ctx); len(feedback) != 0 {
		t.Fatalf("paging through new lines triggered feedback: %v", feedback)
	}
	for page := range 3 {
		observeProjectToolResult(ctx, "exec", map[string]any{"output": observationPage(page, page*10)})
	}
	resetProjectObservations(ctx)
	if feedback := projectObservationFeedback(ctx); len(feedback) != 0 {
		t.Fatalf("feedback survived a recorded edit: %v", feedback)
	}
	for page := range 3 {
		observeProjectToolResult(ctx, "exec", map[string]any{"output": observationPage(page, page*2)})
	}
	if feedback := projectObservationFeedback(ctx); len(feedback) != 0 {
		t.Fatalf("earlier observations survived an edit: %v", feedback)
	}
}

func observationPage(page, start int) string {
	var output strings.Builder
	for index := range 10 {
		fmt.Fprintf(&output, "source.go:%d: Distinct source content for input %d.\n", page*100+index+1, start+index)
	}
	return output.String()
}
