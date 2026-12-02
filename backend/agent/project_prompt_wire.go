package agent

import (
	"slices"

	"github.com/lklehnert/zentrale/domain"
	"github.com/lklehnert/zentrale/providers"
)

const maximumProjectWireCacheBytes = 4 << 20

type projectWireMetadata struct {
	wire        string
	tokens      int
	tokensKnown bool
	calls       []providers.Call
	callsKnown  bool
}

// Only the worker turn owns this cache. Raw input must match exactly even
// when two message projections share an ID.
func (prompt *projectPrompt) wireMetadata(message domain.Message) *projectWireMetadata {
	if prompt == nil || message.Wire == "" {
		return nil
	}
	if cached := prompt.wire[message.ID]; cached != nil {
		if cached.wire == message.Wire {
			return cached
		}
		prompt.wireBytes -= len(cached.wire)
		delete(prompt.wire, message.ID)
	}
	if len(prompt.wire) >= recentProjectMessageLimit+1 || len(message.Wire) > maximumProjectWireCacheBytes-prompt.wireBytes {
		return nil
	}
	if prompt.wire == nil {
		prompt.wire = make(map[string]*projectWireMetadata, recentProjectMessageLimit+1)
	}
	cached := &projectWireMetadata{wire: message.Wire}
	prompt.wire[message.ID] = cached
	prompt.wireBytes += len(message.Wire)
	return cached
}

func (prompt *projectPrompt) retainRecentWire(history []domain.Message, checkpoint string) {
	if prompt == nil {
		return
	}
	recent := history[max(0, len(history)-recentProjectMessageLimit):]
	for id, cached := range prompt.wire {
		// Native checkpoints are synthesized without a persisted message ID.
		if id == "" && cached.wire == checkpoint || id != "" && slices.ContainsFunc(recent, func(message domain.Message) bool {
			return message.ID == id && message.Wire != ""
		}) {
			continue
		}
		prompt.wireBytes -= len(cached.wire)
		delete(prompt.wire, id)
	}
}

func (prompt *projectPrompt) wireTokens(message domain.Message) int {
	cached := prompt.wireMetadata(message)
	if cached == nil {
		return estimateWireTokens(message.Wire)
	}
	if !cached.tokensKnown {
		cached.tokens = estimateWireTokens(message.Wire)
		cached.tokensKnown = true
	}
	return cached.tokens
}

func (prompt *projectPrompt) callIdentities(message domain.Message) []providers.Call {
	cached := prompt.wireMetadata(message)
	if cached == nil {
		return storedCalls(message)
	}
	if !cached.callsKnown {
		cached.calls = storedCalls(message)
		for i := range cached.calls {
			// Result pairing uses the call ID and name only.
			cached.calls[i].Arguments = nil
		}
		cached.callsKnown = true
	}
	return cached.calls
}
