package handoffcli

import (
	"fmt"
	"io"
	"text/tabwriter"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// historyEvent is one line of a history. Reason says what is wrong with a damaged
// record.
type historyEvent struct {
	handoff.Event
	Reason string `json:"reason,omitempty"`
}

// prunedNote says why a task that is done has no more records than its first and
// last one.
const prunedNote = "The older records between its start and its end were removed by \"handoff prune\"."

// runTaskHistory shows what happened to a task, from the log alone. It also works
// when the first record is damaged, which "task show" needs.
func runTaskHistory(in invocation) (result, error) {
	id, err := oneTask(in.args)
	if err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	t, ok := st.Task(id)
	if !ok {
		if _, err = st.TaskVersion(id); err == nil {
			err = NotFound("not found: task %s", id)
		}
		return result{}, err
	}
	reasons := map[uint64]string{}
	for _, d := range st.Damaged {
		if d.Task == id {
			reasons[d.Seq] = d.Reason
		}
	}
	events := make([]historyEvent, len(t.Events))
	for i, e := range t.Events {
		events[i] = historyEvent{Event: e}
		if e.Damaged {
			events[i].Reason = reasons[e.Seq]
		}
	}
	return result{
		data: map[string]any{
			"task":   map[string]any{"id": t.ID, "state": t.State, "link": t.Link, "designer": t.Designer, "assignee": t.Assignee, "damaged": t.Damaged, "pruned": t.Pruned},
			"events": events,
		},
		text: func(w io.Writer) {
			state := string(t.State)
			if state == "" {
				state = "in an unknown state"
			}
			fmt.Fprintf(w, "Task %s is %s\n", t.ID, state)
			if t.Damaged {
				fmt.Fprintln(w, "One of its records is damaged: this is the last known state, and it accepts no records.")
			}
			if t.Pruned {
				fmt.Fprintln(w, prunedNote)
			}
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "TIME\tBY\tEVENT\tSTATE\tRECORD")
			for _, e := range events {
				if e.Damaged {
					fmt.Fprintf(tw, "-\t-\tcannot be used: %s\t-\t%s\n", cell(e.Reason), e.ID)
					continue
				}
				event, change := e.Kind, "-"
				if e.Kind == handoff.KindAssign {
					event += " to " + partyName(e.To)
				}
				if e.SaysEnded {
					event += ", the user says that the implementer had ended"
				}
				if e.Before != e.After {
					change = string(e.After)
					if e.Before != "" {
						change = string(e.Before) + " -> " + change
					}
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", e.Time.Local().Format(time.DateTime), partyName(e.From), event, change, e.ID)
			}
			_ = tw.Flush()
		},
	}, nil
}
