package agent

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lklehnert/zentrale/domain"
)

func TestProjectPromptWireLookupUsesCurrentBytesAndDropsOldMessages(t *testing.T) {
	prompt := &projectPrompt{}
	message := domain.Message{
		ID: "same-message", Role: "assistant",
		Wire: `[{"type":"function_call","call_id":"first","name":"read_file","arguments":"{}"}]`,
	}
	first := prompt.wireTokens(message)
	if calls := prompt.callIdentities(message); len(calls) != 1 || calls[0].ID != "first" {
		t.Fatal("first tool call was not resolved", calls)
	}

	message.Wire = `[{"type":"function_call","call_id":"second","name":"inspect_workspace","arguments":"{\"items\":[]}"}]`
	if estimate := prompt.wireTokens(message); estimate == first || estimate != estimateWireTokens(message.Wire) {
		t.Fatal("same message ID reused a stale estimate", first, estimate)
	}
	if calls := prompt.callIdentities(message); len(calls) != 1 || calls[0].ID != "second" {
		t.Fatal("same message ID reused stale call identities", calls)
	}

	checkpoint := domain.Message{Role: "context", Wire: `[{"type":"compaction","encrypted_content":"checkpoint"}]`}
	prompt.wireTokens(checkpoint)
	prompt.retainRecentWire(nil, checkpoint.Wire)
	if len(prompt.wire) != 1 || prompt.wireBytes != len(checkpoint.Wire) {
		t.Fatal("expired wire remained in the cache")
	}
	prompt.retainRecentWire(nil, "")
	if len(prompt.wire) != 0 || prompt.wireBytes != 0 {
		t.Fatal("expired checkpoint remained in the cache")
	}
	large := domain.Message{ID: "large", Wire: strings.Repeat("x", maximumProjectWireCacheBytes+1)}
	if prompt.wireMetadata(large) != nil {
		t.Fatal("oversized wire was retained")
	}
}

func BenchmarkProjectPromptReplay(b *testing.B) {
	record := domain.Agent{Role: "main"}
	history := []domain.Message{{ID: "original", Role: "user", Content: "Keep the original task."}}
	ciphertext := strings.Repeat("opaque-", 3_000)
	for index := range 12 {
		id := fmt.Sprint(index)
		wire := JSON([]any{
			map[string]any{"type": "reasoning", "encrypted_content": ciphertext},
			map[string]any{"type": "function_call", "call_id": id, "name": "read_file", "arguments": `{"path":"source.go"}`},
		})
		history = append(history,
			domain.Message{ID: "assistant-" + id, Role: "assistant", Wire: wire},
			domain.Message{ID: "result-" + id, Role: "tool", CallID: id, Content: strings.Repeat("lines "+id+"\n", 600)},
		)
	}
	checkpoint := JSON([]any{map[string]any{"type": "compaction", "encrypted_content": strings.Repeat("checkpoint", 7_200)}})
	prompt := &projectPrompt{start: -1}

	b.ReportAllocs()
	for b.Loop() {
		view, err := recentProjectContext(record, history, 0, nil, checkpoint, 400_000, 6_000, 0, prompt)
		if err != nil || len(view) < 17 {
			b.Fatalf("project window lost expected tool rounds: %d messages, %v", len(view), err)
		}
	}
}
