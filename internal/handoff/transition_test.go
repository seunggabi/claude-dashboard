package handoff

import (
	"slices"
	"testing"
)

var allStates = []TaskState{
	StateSent, StateAccepted, StateRejected, StateWaitingAnswer, StateBlocked, StateSubmitted,
	StateChangesRequested, StateInterrupted, StateCancelRequested, StateCancelled, StateDone,
}

func TestTransitionTable(t *testing.T) {
	// Written out again on purpose, from docs/handoff.md.
	want := map[TaskState][]TaskState{
		StateSent:             {StateAccepted, StateRejected, StateCancelled},
		StateAccepted:         {StateWaitingAnswer, StateBlocked, StateSubmitted, StateInterrupted, StateCancelRequested},
		StateWaitingAnswer:    {StateAccepted, StateInterrupted, StateCancelRequested},
		StateBlocked:          {StateAccepted, StateInterrupted, StateCancelRequested},
		StateSubmitted:        {StateChangesRequested, StateDone, StateCancelRequested},
		StateChangesRequested: {StateAccepted, StateSubmitted, StateInterrupted, StateCancelRequested},
		StateInterrupted:      {StateAccepted, StateCancelled},
		StateCancelRequested:  {StateCancelled},
	}
	for _, from := range allStates {
		if from.Final() != (len(want[from]) == 0) {
			t.Errorf("%s.Final() = %v", from, from.Final())
		}
		for _, to := range allStates {
			if got := from.CanBecome(to); got != slices.Contains(want[from], to) {
				t.Errorf("%s -> %s allowed = %v", from, to, got)
			}
		}
	}
	if TaskState("asleep").Final() {
		t.Error("an unknown state is not final")
	}
}
