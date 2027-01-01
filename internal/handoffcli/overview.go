package handoffcli

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/seunggabi/agent9s/internal/handoff"
	"github.com/seunggabi/agent9s/internal/session"
)

// recent is how many finished tasks "next" shows.
const recent = 3

// nextItem is one line of "next": a design, a link or a task.
type nextItem struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	State   string `json:"state"`
	Title   string `json:"title,omitempty"`
	Step    string `json:"step"`
	Command string `json:"command,omitempty"`
}

// runNext shows where everything stands. Like the lists it is for every caller, and
// it writes nothing. Without an answer of tmux it says so and takes nobody for gone.
func runNext(in invocation) (result, error) {
	if err := noArgs(in); err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	now, err := look(in.ctx)
	if err != nil {
		now = scene{}
	}
	yours, working, finished := []nextItem{}, []nextItem{}, []nextItem{}

	first := []string{} // the sessions that a first design is expected from
	open, delivering := 0, 0
	for _, l := range st.Links() {
		if l.Closed {
			continue
		}
		open++
		why := cmp.Or(now.blocked(l, l.Designer), now.blocked(l, l.Implementer))
		if why == "" {
			delivering++
			for _, p := range []handoff.Party{l.Designer, l.Implementer} {
				if name := now.name(p); len(st.Designs()) == 0 && !slices.Contains(first, name) {
					first = append(first, name)
				}
			}
			continue
		}
		item := nextItem{Kind: "link", ID: l.ID, State: string(l.State(now.server)), Step: "delivers nothing: " + why}
		if now.server != "" { // else nothing is known that could be changed
			item.Command = "agent9s handoff link status " + l.ID
		}
		yours = append(yours, item)
	}

	_, role := viewer(in, st)
	for _, v := range unapproved(st) {
		item := nextItem{Kind: "design", ID: v.ID, State: "not_approved", Title: v.Title, Step: "read it, and approve it if you agree", Command: "agent9s handoff design show " + v.ID}
		if role == handoff.RoleUser {
			item.Command = "agent9s handoff design review"
		}
		yours = append(yours, item)
	}

	versions := map[string]bool{} // that were sent, also when the task is over
	title := func(task string) string {
		id, err := st.TaskVersion(task)
		if err != nil {
			return ""
		}
		v, _ := st.DesignVersion(id)
		return v.Title
	}
	var over []handoff.Task
	for _, t := range st.Tasks() {
		if id, err := st.TaskVersion(t.ID); err == nil {
			versions[id] = true
		}
		if t.State.Final() && !t.Damaged {
			over = append(over, t)
			continue
		}
		o := newOpenTask(t)
		item := nextItem{Kind: "task", ID: t.ID, State: string(t.State), Title: title(t.ID), Step: o.step(), Command: o.lookAt()}
		if o.WaitingSince != nil {
			item.Step += ", waiting for " + max(0, time.Since(*o.WaitingSince)).Truncate(time.Second).String()
		}
		needed := o.needsUser()
		for _, p := range []handoff.Party{t.Designer, t.Assignee} {
			// Nobody has to be there for a task that is over, nor Claude for a review.
			if t.State.Final() || p.ID == t.Assignee.ID && t.State == handoff.StateSubmitted || now.presence(st, p) != sessionEnded {
				continue
			}
			needed, item.Step = true, "session "+now.name(p)+" has ended"
		}
		if needed {
			yours = append(yours, item)
		} else {
			working = append(working, item)
		}
	}
	for _, d := range st.Designs() {
		if v := d.Newest(); v.Approval != nil && !versions[v.ID] {
			item := nextItem{Kind: "design", ID: v.ID, State: "approved", Title: v.Title, Step: "Codex sends it; if it does not, tell it that the design is approved"}
			switch {
			case now.server == "": // nothing is known about the links
			case open == 0:
				item.Step, item.Command = "no sessions are linked that could send it", "agent9s pair"
			case delivering == 0:
				item.Step = "it cannot be sent before a link delivers"
			case open > 1:
				item.Step = "several links are open: tell Codex which session it is for"
			}
			if open == 1 && delivering == 1 || now.server == "" {
				working = append(working, item)
			} else {
				yours = append(yours, item)
			}
		}
	}
	last := func(t handoff.Task) uint64 {
		if len(t.Events) == 0 {
			return 0
		}
		return t.Events[len(t.Events)-1].Seq
	}
	slices.SortFunc(over, func(a, b handoff.Task) int { return cmp.Compare(last(b), last(a)) })
	for _, t := range over[:min(recent, len(over))] {
		item := nextItem{Kind: "task", ID: t.ID, State: string(t.State), Title: title(t.ID), Step: "nothing is left to do", Command: newOpenTask(t).lookAt()}
		switch t.State {
		case handoff.StateDone:
			item.Step = "look at the changes and commit them yourself"
		case handoff.StateRejected:
			item.Step = "Claude declined it: read why"
		}
		finished = append(finished, item)
	}

	return result{
		data: map[string]any{"project": in.store.ProjectPath(), "your_turn": yours, "in_progress": working, "finished": finished},
		text: func(w io.Writer) {
			fmt.Fprintf(w, "Project: %s\n", cell(in.store.ShownPath()))
			if len(yours)+len(working)+len(finished) == 0 {
				fmt.Fprintln(w, "\nNothing here yet. Codex writes the first design.")
			}
			if len(first) > 0 {
				fmt.Fprintln(w, "A session may wait for an answer from you first, such as \"Trust this folder?\". Look into each:")
				for _, name := range first {
					fmt.Fprintf(w, "  agent9s attach %s\n", session.ShellQuote(cell(name)))
				}
			}
			writeItems(w, "YOUR TURN", yours)
			writeItems(w, "IN PROGRESS", working)
			writeItems(w, "LAST FINISHED", finished)
		},
	}, nil
}

func writeItems(w io.Writer, heading string, items []nextItem) {
	if len(items) == 0 {
		return
	}
	fmt.Fprintf(w, "\n%s\n", heading)
	for i, item := range items {
		fmt.Fprintf(w, "  %s %s  %s", item.Kind, item.ID, cmp.Or(item.State, "unknown"))
		if item.Title != "" {
			fmt.Fprintf(w, "  %s", cell(item.Title))
		}
		fmt.Fprintf(w, "\n    %s\n", cell(item.Step))
		// Several designs have the same command.
		if item.Command != "" && (i+1 == len(items) || items[i+1].Command != item.Command) {
			fmt.Fprintf(w, "    %s\n", item.Command)
		}
	}
}
