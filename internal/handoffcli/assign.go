package handoffcli

import (
	"fmt"
	"io"
	"strings"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

func runTaskAssign(in invocation) (result, error) {
	args, _, err := options(in.args)
	if err != nil {
		return result{}, err
	}
	if err := noEmpty(args); err != nil {
		return result{}, err
	}
	if len(args) != 3 || args[1] != string(handoff.RoleDesigner) && args[1] != string(handoff.RoleImplementer) {
		return result{}, Invalid("name a task, the role designer or implementer, and the link of the new session")
	}
	who, err := currentActor(in.ctx)
	if err != nil {
		return result{}, err
	}
	if !who.user {
		return result{}, userOnly("assign a task")
	}
	id, a := args[0], handoff.Assignment{Task: args[0], Role: handoff.Role(args[1]), Link: args[2]}
	_, now, st, t, err := taskActor(in, id)
	if err != nil {
		return result{}, err
	}
	l, err := st.Link(a.Link)
	if err != nil {
		return result{}, err
	}
	to := l.Implementer
	if a.Role == handoff.RoleDesigner {
		to = l.Designer
	}
	a.Server = now.server
	if l.Reason(now.server) == "" && now.gone(to) {
		return result{}, Refused("task %s was not assigned: session %s has ended", id, to.Name)
	}
	for _, p := range []handoff.Party{t.Designer, t.Assignee} {
		if now.presence(st, p) == sessionEnded {
			a.Gone = append(a.Gone, p.ID)
		}
	}
	t, made, err := in.store.AssignTask(a)
	if err != nil {
		return result{}, err
	}
	next := ""
	if self, peer := t.Designer.ID, t.Assignee.ID; self != l.Designer.ID {
		next = string(handoff.RoleDesigner)
	} else if peer != l.Implementer.ID {
		next = string(handoff.RoleImplementer)
	}
	res, err := answered(in, t, func(w io.Writer, _ *handoff.State) {
		if !made {
			fmt.Fprintln(w, "It was assigned like this already.")
		}
		fmt.Fprintf(w, "Task %s is %s. Its %s is session %s, over link %s.\n", id, t.State, a.Role, cell(now.name(to)), t.Link)
		if len(t.Open) > 0 {
			fmt.Fprintf(w, "Open questions: %s\n", strings.Join(t.Open, ", "))
		}
		if next != "" {
			fmt.Fprintf(w, "The session of its %s has ended too and is still to be assigned.\n", next)
		}
	})
	if err != nil {
		return result{}, err
	}
	data := res.data.(map[string]any)
	data["assigned"], data["designer"], data["open_questions"], data["unassigned"] = made, t.Designer, list(t.Open), next
	return res, nil
}
