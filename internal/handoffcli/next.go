package handoffcli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/seunggabi/agent9s/internal/handoff"
)

// viewer returns who reads an output and the role, or "" for one that could not act. It
// only picks the next step that is shown, so that is no error.
func viewer(in invocation, st *handoff.State) (who actor, role handoff.Role) {
	who, err := currentActor(in.ctx)
	if err != nil {
		return who, ""
	}
	if who.user {
		return who, handoff.RoleUser
	}
	for _, l := range st.Links() {
		if self, _, ok := l.Sides(who.caller.Instance); ok && !l.Closed && self.Role == handoff.RoleDesigner {
			return who, self.Role
		}
	}
	return who, ""
}

// unapproved returns the designs whose newest version can be approved.
func unapproved(st *handoff.State) (out []handoff.DesignVersion) {
	for _, d := range st.Designs() {
		v := d.Newest()
		if _, err := st.MustBeNewest(v.ID); err == nil && v.Approval == nil {
			out = append(out, v)
		}
	}
	return out
}

// writeDesignStep names the command that follows for a version, if the reader has one.
func writeDesignStep(w io.Writer, in invocation, st *handoff.State, v handoff.DesignVersion) {
	who, role := viewer(in, st)
	step := func(text, command, id string) {
		fmt.Fprintf(w, "%s:\n  agent9s handoff %s\n", text, command+id)
	}
	if v.Approval == nil {
		d, err := st.MustBeNewest(v.ID)
		switch {
		case errors.Is(err, handoff.ErrConflict):
			step("It cannot be approved, since there is a newer version", "design show ", d.Newest().ID)
		case err != nil:
			fmt.Fprintf(w, "It cannot be approved: %s\n", cell(err.Error()))
		case role == handoff.RoleUser:
			step("If you agree", "design approve ", v.ID)
		case role == handoff.RoleDesigner:
			step("Only the user approves it, outside tmux. Wait for that with", "design wait ", v.ID)
		}
		return
	}
	if t, sent, err := st.SentTask(v); err == nil && sent {
		if o := newOpenTask(t); t.Damaged {
			fmt.Fprintf(w, "It was sent as task %s, but %s:\n  %s\n", t.ID, o.step(), o.lookAt())
			return
		}
		step(fmt.Sprintf("It was sent as task %s, which is %s", t.ID, t.State), "task show ", t.ID)
		return
	}
	switch role {
	case handoff.RoleUser:
		step("Codex sends it when it waits for the approval. If no task appears here, tell Codex that it is approved", "next", "")
	case handoff.RoleDesigner:
		writeSendStep(w, in, st, who, v.ID)
	}
}

// writeSendStep names the preview over each link that delivers now. With several open
// links the command has to name one, and which one is meant is for the user to say.
func writeSendStep(w io.Writer, in invocation, st *handoff.State, who actor, id string) {
	now, err := look(in.ctx)
	if err != nil {
		fmt.Fprintf(w, "It cannot be sent now: %s\n", cell(asError(err).Message))
		return
	}
	self := who.caller.Instance
	if _, err := pickLink(st.Links(), now, self, handoff.RoleDesigner, ""); err == nil {
		fmt.Fprintf(w, "Next:\n  agent9s handoff design preview %s\n", id)
		return
	}
	var ready, held []string
	for _, l := range st.Links() {
		if l.Closed || l.Designer.ID != self {
			continue
		}
		if _, err := pickLink(st.Links(), now, self, handoff.RoleDesigner, l.ID); err != nil {
			held = append(held, err.Error())
		} else {
			ready = append(ready, fmt.Sprintf("  agent9s handoff design preview %s %s\n", id, l.ID))
		}
	}
	for _, why := range held {
		fmt.Fprintf(w, "Tell the user: %s\n", cell(why))
	}
	if len(ready) > 0 {
		fmt.Fprintf(w, "There are several open links. Ask the user which one is meant, then:\n%s", strings.Join(ready, ""))
	}
}

// step says who does what next on the task.
func (t openTask) step() string {
	switch {
	case t.Damaged && t.State.Final():
		return "a record is damaged: see what is missing before you use the changes"
	case t.Damaged:
		return "a record is damaged: it cannot go on"
	}
	if t.WaitingSince != nil {
		return "Claude accepts it"
	}
	switch t.State {
	case handoff.StateAccepted:
		return "Claude works on it"
	case handoff.StateWaitingAnswer:
		return "Codex answers a question"
	case handoff.StateBlocked:
		return "look at what Claude needs"
	case handoff.StateSubmitted:
		return "Codex reviews the result"
	case handoff.StateChangesRequested:
		return "Claude makes the changes"
	case handoff.StateInterrupted:
		return "stopped: assign or cancel it"
	case handoff.StateCancelRequested:
		return "Claude stops and confirms"
	}
	return "-"
}

// needsUser reports whether a task may not go on without the user.
func (t openTask) needsUser() bool {
	return t.Damaged || t.State == handoff.StateBlocked || t.State == handoff.StateInterrupted && t.WaitingSince == nil
}

// lookAt is the command that shows a task. Only its history can always be read.
func (t openTask) lookAt() string {
	if t.Damaged {
		return "agent9s handoff task history " + t.ID
	}
	return "agent9s handoff task show " + t.ID
}
