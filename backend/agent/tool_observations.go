package agent

import (
	"context"
	"hash/maphash"
	"regexp"
	"strings"

	"github.com/lklehnert/zentrale/domain"
)

const (
	projectObservationWindow = 16
	projectObservationBytes  = 32 * 1024
	projectObservationLines  = 256
	projectObservationNotice = "Harness observation: Several consecutive tool results mostly repeated lines from earlier results in this turn. " +
		"Reuse the earlier results or retrieve a specific missing excerpt with tool_output. For an implementation task, make and test a focused change when the evidence supports it. " +
		"If uncertainty remains, name what would resolve it and run that specific check. If waiting on an existing job, use job_wait. " +
		"Keep verified findings and the next step in a note if work will continue across more tool rounds."
)

var observationLineNumber = regexp.MustCompile(`^(?:[^:\s]+:)?[0-9]+(?::|-|\t)\s*`)

type projectObservations struct {
	seed     maphash.Seed
	recent   []map[uint64]struct{}
	repeated int
	notify   bool
}

// Match the output even when shell arguments or reported line numbers change.
// This only informs the next inference. Tool execution and review still use
// the original request, and the complete result stays in the transcript.
func observeProjectToolResult(ctx context.Context, action string, result any) {
	state, _ := ctx.Value(toolFeedbackKey{}).(*toolFeedback)
	values, ok := result.(map[string]any)
	if state == nil || !ok {
		return
	}
	var output string
	switch action {
	case "exec":
		output = stringArg(values, "output")
		if job, ok := values["job"].(domain.Job); ok {
			output = job.Output
		}
	case "read_file":
		output = stringArg(values, "content")
	}
	if output == "" {
		return
	}
	state.mutex.Lock()
	defer state.mutex.Unlock()
	state.observations.record(output)
}

func (observations *projectObservations) record(output string) {
	if len(observations.recent) == 0 {
		observations.seed = maphash.MakeSeed()
	}
	lines := make(map[uint64]struct{})
	for line := range strings.SplitSeq(output[:min(len(output), projectObservationBytes)], "\n") {
		line = strings.TrimSpace(line)
		line = observationLineNumber.ReplaceAllString(line, "")
		if len(line) >= 16 {
			lines[maphash.String(observations.seed, line)] = struct{}{}
		}
		if len(lines) == projectObservationLines {
			break
		}
	}
	if len(lines) < 8 {
		return
	}
	shared := 0
	for line := range lines {
		for _, earlier := range observations.recent {
			if _, present := earlier[line]; present {
				shared++
				break
			}
		}
	}
	if len(observations.recent) == projectObservationWindow {
		copy(observations.recent, observations.recent[1:])
		observations.recent = observations.recent[:projectObservationWindow-1]
	}
	observations.recent = append(observations.recent, lines)
	if shared*5 < len(lines)*3 {
		observations.repeated = 0
		return
	}
	observations.repeated++
	if observations.repeated == 3 || observations.repeated%projectObservationWindow == 0 {
		observations.notify = true
	}
}

func projectObservationFeedback(ctx context.Context) []domain.Message {
	state, _ := ctx.Value(toolFeedbackKey{}).(*toolFeedback)
	if state == nil {
		return nil
	}
	state.mutex.Lock()
	defer state.mutex.Unlock()
	if !state.observations.notify {
		return nil
	}
	state.observations.notify = false
	return []domain.Message{{Role: "context", Content: projectObservationNotice}}
}

func resetProjectObservations(ctx context.Context) {
	state, _ := ctx.Value(toolFeedbackKey{}).(*toolFeedback)
	if state != nil {
		state.mutex.Lock()
		defer state.mutex.Unlock()
		state.observations = projectObservations{}
	}
}
