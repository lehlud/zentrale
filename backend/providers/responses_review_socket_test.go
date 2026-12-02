package providers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/lklehnert/zentrale/domain"
)

func TestReviewResponsesReuseOnlyTheConnectionWithinAWorkerTurn(t *testing.T) {
	var handshakes, requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connection, err := (&websocket.Upgrader{}).Upgrade(w, r, http.Header{
			"X-Codex-Turn-State": []string{"review-specific-state"},
		})
		if err != nil {
			return
		}
		defer connection.Close()
		if r.Header.Get("x-codex-turn-state") != "" {
			t.Error("new review handshake inherited old turn routing")
		}
		handshakes.Add(1)
		for {
			var body map[string]any
			if err := connection.ReadJSON(&body); err != nil {
				return
			}
			if body["previous_response_id"] != nil || len(asArray(body["input"])) == 0 {
				t.Error("an independent review skipped its full input")
			}
			if err := connection.WriteJSON(fixtureCompleted(fmt.Sprint(requests.Add(1)))); err != nil {
				return
			}
		}
	}))
	defer server.Close()

	client := New()
	request := socketFixtureRequest(server.URL)
	request.Config.AuthMode = "device"
	request.Config.OAuth = &domain.OAuthTokens{AccountID: "account", AccessToken: "first"}
	worker := WithResponsesTurn(t.Context())
	defer CloseResponsesTurn(worker)
	review := func(parent context.Context) Result {
		t.Helper()
		turn := WithReviewResponsesTurn(parent)
		defer CloseResponsesTurn(turn)
		result, err := client.Complete(turn, request)
		if err != nil || result.Text != "done" {
			t.Fatalf("review failed: %+v, %v", result, err)
		}
		return result
	}

	for range 3 {
		result := review(worker)
		// This would be a valid incremental input inside one review. Each new
		// review must still send the entire input on the borrowed connection.
		request.Messages = append(request.Messages,
			domain.Message{Role: "assistant", Wire: result.Wire},
			domain.Message{Role: "user", Content: "review another action"})
	}
	if handshakes.Load() != 1 || requests.Load() != 3 {
		t.Fatalf("three reviews needed %d handshakes and %d model requests", handshakes.Load(), requests.Load())
	}

	request.Config.OAuth = &domain.OAuthTokens{AccountID: "account", AccessToken: "refreshed"}
	review(worker)
	request.CacheKey = "another-reviewer"
	review(worker)
	CloseResponsesTurn(worker)

	next := WithResponsesTurn(t.Context())
	defer CloseResponsesTurn(next)
	review(next)
	if handshakes.Load() != 4 || requests.Load() != 6 {
		t.Fatalf("connection crossed a credential, thread or worker turn boundary: %d / %d", handshakes.Load(), requests.Load())
	}
}

func TestReviewResponsesReconnectImmediatelyWhenLeasedSocketClosed(t *testing.T) {
	var handshakes atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connection, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer connection.Close()
		id := handshakes.Add(1)
		var body map[string]any
		if err := connection.ReadJSON(&body); err == nil {
			_ = connection.WriteJSON(fixtureCompleted(fmt.Sprint(id)))
		}
		// The provider closes after each response, including the first one
		// that the worker attempts to keep warm.
	}))
	defer server.Close()
	client := New()
	var retryDelays []time.Duration
	client.waitRetry = func(_ context.Context, delay time.Duration) error {
		retryDelays = append(retryDelays, delay)
		return nil
	}
	request := socketFixtureRequest(server.URL)
	parent := WithResponsesTurn(t.Context())
	defer CloseResponsesTurn(parent)

	for range 2 {
		review := WithReviewResponsesTurn(parent)
		_, err := client.Complete(review, request)
		CloseResponsesTurn(review)
		if err != nil {
			t.Fatal(err)
		}
	}
	if handshakes.Load() != 2 || len(retryDelays) != 1 || retryDelays[0] != 0 {
		t.Fatalf("expected one immediate reconnect, got %d handshakes and %v retry delays", handshakes.Load(), retryDelays)
	}
}
