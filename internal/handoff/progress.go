package handoff

// Waiting returns the tasks that wait for this implementer session to accept or
// reject them, oldest first: those sent to it, and interrupted ones that the user
// assigned to it since. A damaged task and one without an open link
// cannot be accepted and are left out.
func (s *State) Waiting(instance string) []Task {
	open := map[string]bool{}
	for _, l := range s.Links() {
		open[l.ID] = !l.Closed
	}
	var out []Task
	for _, t := range s.Tasks() {
		if instance == "" || t.Assignee.ID != instance || t.Damaged || !open[t.Link] {
			continue
		}
		if t.State == StateSent || t.State == StateInterrupted && t.handedOver() {
			out = append(out, t)
		}
	}
	return out
}

// handedOver reports whether the implementer was assigned after the last change
// of the state.
func (t Task) handedOver() bool {
	for i := len(t.Events) - 1; i >= 0; i-- {
		switch e := t.Events[i]; {
		case e.Kind == KindAssign && e.To.Role == RoleImplementer:
			return true
		case e.Before != e.After:
			return false
		}
	}
	return false
}
