package handoffcli

import (
	"fmt"
	"io"
	"slices"
	"text/tabwriter"
	"time"

	"github.com/seunggabi/agent9s/internal/handoff"
)

// openTask is a task that is not over. WaitingSince is set while it waits to be
// accepted.
type openTask struct {
	ID           string            `json:"id"`
	State        handoff.TaskState `json:"state"`
	Damaged      bool              `json:"damaged"`
	Link         string            `json:"link"`
	Designer     handoff.Party     `json:"designer"`
	Assignee     handoff.Party     `json:"assignee"`
	Questions    []string          `json:"open_questions"`
	WaitingSince *time.Time        `json:"waiting_since"`
}

func newOpenTask(t handoff.Task) openTask {
	o := openTask{ID: t.ID, State: t.State, Damaged: t.Damaged, Link: t.Link, Designer: t.Designer, Assignee: t.Assignee, Questions: list(t.Open)}
	if since, waits := t.AwaitsSince(); waits {
		o.WaitingSince = &since
	}
	return o
}

// runTaskList shows open tasks to every caller, like link status. It only shows a
// late task: nothing is sent again.
func runTaskList(in invocation) (result, error) {
	if err := noEmpty(in.args); err != nil {
		return result{}, err
	}
	args, value, onlyLate, err := valueOption(in.args, "--late")
	if err != nil {
		return result{}, err
	}
	var limit time.Duration
	if onlyLate {
		if limit, err = age("--late", value); err != nil {
			return result{}, err
		}
	}
	if err := noMore(args); err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	now := time.Now()
	tasks := []openTask{}
	for _, t := range st.Tasks() {
		since, waits := t.AwaitsSince()
		if t.State.Final() || onlyLate && (!waits || now.Sub(since) <= limit) {
			continue
		}
		tasks = append(tasks, newOpenTask(t))
	}
	return result{
		data: map[string]any{"tasks": tasks},
		text: func(w io.Writer) {
			if len(tasks) == 0 {
				if onlyLate {
					fmt.Fprintf(w, "No task has waited longer than %s to be accepted.\n", cell(value))
				} else {
					fmt.Fprintln(w, "No open tasks.")
				}
				return
			}
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			fmt.Fprintln(tw, "TASK\tSTATE\tDESIGNER\tIMPLEMENTER\tQUESTIONS\tNOT ACCEPTED FOR\tNEXT")
			for _, t := range tasks {
				state, waits := string(t.State), "-"
				if state == "" {
					state = "unknown"
				}
				if t.Damaged {
					state += " (damaged)"
				}
				if t.WaitingSince != nil {
					waits = max(0, now.Sub(*t.WaitingSince)).Truncate(time.Second).String()
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", t.ID, state, cell(t.Designer.Name), cell(t.Assignee.Name), len(t.Questions), waits, t.step())
			}
			_ = tw.Flush()
			if onlyLate {
				fmt.Fprintln(w, "They were not sent again.")
			}
			first := max(0, slices.IndexFunc(tasks, openTask.needsUser))
			fmt.Fprintf(w, "Look at one: %s\n", tasks[first].lookAt())
		},
	}, nil
}
