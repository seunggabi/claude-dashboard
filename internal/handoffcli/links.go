package handoffcli

import (
	"fmt"
	"io"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

type endInfo struct {
	Name     string       `json:"name"`
	Role     handoff.Role `json:"role"`
	Instance string       `json:"instance"`
	Gone     bool         `json:"gone"`
	// Unknown is set when no tmux server answered: it may be there or gone.
	Unknown bool `json:"unknown"`
	// LostID says what helps when the session is there without its instance ID.
	LostID string `json:"lost_id,omitempty"`
}

// taskInfo is a task of the link that is not over. Unassigned names the roles
// whose session is no longer the one of the link: the user has to assign the
// task to the new one before it can go on.
type taskInfo struct {
	ID         string            `json:"id"`
	State      handoff.TaskState `json:"state"`
	Unassigned []handoff.Role    `json:"unassigned,omitempty"`
}

type linkInfo struct {
	ID     string            `json:"id"`
	State  handoff.LinkState `json:"state"`
	Reason string            `json:"reason,omitempty"`
	// Damaged is set when the user has to confirm the link since a record of it is
	// damaged: a pause may have been lost.
	Damaged     bool           `json:"damaged,omitempty"`
	LinkedAt    time.Time      `json:"linked_at"`
	Designer    endInfo        `json:"designer"`
	Implementer endInfo        `json:"implementer"`
	PausedBy    []handoff.Role `json:"paused_by,omitempty"`
	// Role and Peer are set for a caller that is one end of the link.
	Role      handoff.Role `json:"role,omitempty"`
	Peer      *endInfo     `json:"peer,omitempty"`
	OpenTasks []taskInfo   `json:"open_tasks,omitempty"`
}

// describe shows a link to the session with this instance ID, "" for the user.
func describe(l handoff.Link, st *handoff.State, now scene, me string) linkInfo {
	end := func(p handoff.Party) endInfo {
		e := endInfo{Name: now.name(p), Role: p.Role, Instance: p.ID, Gone: now.gone(p), Unknown: now.server == ""}
		if there, ok := now.lost(p); ok && !l.Closed {
			e.Name, e.LostID = there.Name, "give it back with: "+restore(there.ID, p.ID)
			if _, last, _ := linkedAs(st, st.Place(p.ID)); there.instance != "" || last.ID != p.ID {
				e.LostID = "it was given another one since: close this link"
			}
		}
		return e
	}
	reason := l.Reason(now.server)
	switch ended := now.endedWith(l); len(ended) {
	case 1:
		reason = "session " + ended[0] + " has ended: close it and make a new link"
	case 2:
		reason = "sessions " + ended[0] + " and " + ended[1] + " have ended: close it and make a new link"
	}
	info := linkInfo{ID: l.ID, State: l.State(now.server), Reason: reason, Damaged: !l.Closed && l.Unsure, LinkedAt: l.Time,
		Designer: end(l.Designer), Implementer: end(l.Implementer), PausedBy: l.PausedBy}
	if self, peer, ok := l.Sides(me); ok {
		p := end(peer)
		info.Role, info.Peer = self.Role, &p
	}
	for _, t := range st.Tasks() {
		if t.Link != l.ID || t.State.Final() {
			continue
		}
		task := taskInfo{ID: t.ID, State: t.State}
		if t.Designer.ID != l.Designer.ID {
			task.Unassigned = append(task.Unassigned, handoff.RoleDesigner)
		}
		if t.Assignee.ID != l.Implementer.ID {
			task.Unassigned = append(task.Unassigned, handoff.RoleImplementer)
		}
		info.OpenTasks = append(info.OpenTasks, task)
	}
	return info
}

// endedWith returns the names of the sessions of a suspended link that a confirmation
// would not find: they ended, and no other session has the name.
func (s scene) endedWith(l handoff.Link) (ended []string) {
	if s.server == "" || l.State(s.server) != handoff.LinkSuspended || l.Server != s.server && serverRuns(l.Server, s.server) {
		return nil
	}
	for _, p := range []handoff.Party{l.Designer, l.Implementer} {
		there := l.Server == s.server && !s.gone(p) ||
			l.Server != s.server && slices.ContainsFunc(s.sessions, func(k liveSession) bool { return k.Name == p.Name })
		if !there {
			ended = append(ended, p.Name)
		}
	}
	return ended
}

func writeLinks(w io.Writer, links []linkInfo) {
	name := func(e endInfo) string {
		if e.Gone {
			return cell(e.Name) + " (gone)"
		}
		if e.Unknown {
			return cell(e.Name) + " (unknown)"
		}
		if e.LostID != "" {
			return cell(e.Name) + " (no ID)"
		}
		return cell(e.Name)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "LINK\tSTATE\tLINKED AT\tDESIGNER\tIMPLEMENTER\tYOU ARE")
	for _, l := range links {
		role := string(l.Role)
		if role == "" {
			role = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", l.ID, l.State, l.LinkedAt.Local().Format("2006-01-02 15:04:05"),
			name(l.Designer), name(l.Implementer), role)
	}
	_ = tw.Flush()
	for _, l := range links {
		if l.Reason != "" {
			fmt.Fprintf(w, "Link %s delivers nothing: %s.\n", l.ID, cell(l.Reason))
		}
		for _, e := range []endInfo{l.Designer, l.Implementer} {
			if e.LostID != "" {
				fmt.Fprintf(w, "Session %s of link %s is there, but does not carry its instance ID, so it cannot act and gets nothing; %s\n", cell(e.Name), l.ID, e.LostID)
			}
		}
		for _, t := range l.OpenTasks {
			fmt.Fprintf(w, "Task %s of link %s is open (%s)", t.ID, l.ID, t.State)
			for _, r := range t.Unassigned {
				fmt.Fprintf(w, "; the user has to assign its new %s", r)
			}
			fmt.Fprintln(w, ".")
		}
	}
}

func oneLink(info linkInfo) result {
	return result{
		data: map[string]any{"link": info},
		text: func(w io.Writer) { writeLinks(w, []linkInfo{info}) },
	}
}

// options splits arguments into flags, which must be known, and the rest. After
// "--" nothing is a flag.
func options(args []string, known ...string) (rest []string, set map[string]bool, err error) {
	set = map[string]bool{}
	for i, a := range args {
		switch {
		case a == "--":
			return append(rest, args[i+1:]...), set, nil
		case slices.Contains(known, a):
			set[a] = true
		case strings.HasPrefix(a, "-"):
			return nil, nil, Invalid("unknown option %q", a)
		default:
			rest = append(rest, a)
		}
	}
	return rest, set, nil
}

func runLinkCreate(in invocation) (result, error) {
	args, _, err := options(in.args)
	if err != nil {
		return result{}, err
	}
	if len(args) != 2 {
		return result{}, Invalid("name two sessions: first the designer (codex), then the implementer (claude)")
	}
	who, err := currentActor(in.ctx)
	if err != nil {
		return result{}, err
	}
	now, err := look(in.ctx)
	if err != nil {
		return result{}, err
	}
	designer, err := now.find(args[0])
	if err != nil {
		return result{}, err
	}
	implementer, err := now.find(args[1])
	if err != nil {
		return result{}, err
	}
	by := handoff.Party{Role: handoff.RoleUser}
	if !who.user && who.caller.ID != designer.ID && who.caller.ID != implementer.ID {
		return result{}, Refused("session %s can only link itself: the user can link others from outside tmux", who.caller.Name)
	}
	if err := now.checkEnds(in.ctx, in.store, designer, implementer); err != nil {
		return result{}, err
	}
	if !who.user {
		// CreateLink tests this too, but the sessions have their IDs by then.
		st, err := in.store.State()
		if err != nil {
			return result{}, err
		}
		if err := st.CheckNewLink(handoff.Party{ID: who.caller.Instance}, handoff.LinkEnds{
			Server:      now.server,
			Designer:    handoff.Party{ID: designer.instance, Name: designer.Name},
			Implementer: handoff.Party{ID: implementer.instance, Name: implementer.Name},
		}); err != nil {
			return result{}, err
		}
	}
	ends, err := now.bind(in.ctx, designer, implementer)
	if err != nil {
		return result{}, err
	}
	if !who.user {
		by = ends.Designer
		if who.caller.ID == implementer.ID {
			by = ends.Implementer
		}
	}
	l, made, err := in.store.CreateLink(by, ends)
	if err != nil {
		return result{}, err
	}
	// The sessions have their IDs only now.
	if now, err = look(in.ctx); err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	info := describe(l, st, now, by.ID)
	return result{
		data: map[string]any{"link": info, "created": made},
		text: func(w io.Writer) {
			if !made {
				fmt.Fprintln(w, "These sessions are linked already.")
			}
			writeLinks(w, []linkInfo{info})
		},
	}, nil
}

// runLinkStatus shows every link of the project to every caller, so both ends
// see the same thing.
func runLinkStatus(in invocation) (result, error) {
	args, set, err := options(in.args, "--all")
	if err != nil {
		return result{}, err
	}
	if len(args) > 1 {
		return result{}, Invalid("unexpected argument %q", args[1])
	}
	caller, err := currentCaller(in.ctx)
	if err != nil {
		return result{}, err
	}
	now, err := look(in.ctx)
	if err != nil {
		return result{}, err
	}
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	if err := genuine(in.ctx, st, caller); err != nil {
		return result{}, err
	}
	if len(args) == 1 {
		l, err := st.Link(args[0])
		if err != nil {
			return result{}, err
		}
		return oneLink(describe(l, st, now, caller.Instance)), nil
	}

	list, closed := []linkInfo{}, 0
	for _, l := range st.Links() {
		if l.Closed && !set["--all"] {
			closed++
			continue
		}
		list = append(list, describe(l, st, now, caller.Instance))
	}
	damaged := []string{}
	for _, d := range st.Damaged {
		if d.ID != "" && d.ID == d.Link {
			damaged = append(damaged, d.ID)
		}
	}
	return result{
		data: map[string]any{"links": list, "closed_not_shown": closed, "damaged": damaged, "tmux_answered": now.server != ""},
		text: func(w io.Writer) {
			if len(list) > 0 {
				writeLinks(w, list)
			} else {
				fmt.Fprintln(w, "No open links.")
			}
			if now.server == "" && len(list) > 0 {
				fmt.Fprintln(w, "No tmux server answered, so it is not known which sessions are there.")
			}
			if closed > 0 {
				fmt.Fprintf(w, "%d closed not shown: use --all.\n", closed)
			}
			for _, id := range damaged {
				fmt.Fprintf(w, "Link %s cannot be used: its record is damaged.\n", id)
			}
		},
	}, nil
}

// oneLinkArg reads what every command that changes a link needs. tmux is asked
// before the change, so that a failure there leaves the link as it was.
func oneLinkArg(in invocation) (who actor, now scene, l handoff.Link, err error) {
	args, _, err := options(in.args)
	if err != nil {
		return
	}
	if len(args) != 1 {
		err = Invalid("name one link: see \"handoff link status\"")
		return
	}
	if who, err = currentActor(in.ctx); err != nil {
		return
	}
	if now, err = look(in.ctx); err != nil {
		return
	}
	st, err := in.store.State()
	if err != nil {
		return
	}
	l, err = st.Link(args[0])
	return
}

// changed shows a link after a change.
func changed(in invocation, l handoff.Link, now scene, who actor) (result, error) {
	st, err := in.store.State()
	if err != nil {
		return result{}, err
	}
	return oneLink(describe(l, st, now, who.caller.Instance)), nil
}

func runLinkPause(in invocation) (result, error) {
	return change(in, func(id, _ string, by handoff.Party) (handoff.Link, error) { return in.store.PauseLink(id, by) })
}

func runLinkResume(in invocation) (result, error) {
	return change(in, func(id, _ string, by handoff.Party) (handoff.Link, error) { return in.store.ResumeLink(id, by) })
}

func runLinkClose(in invocation) (result, error) { return change(in, in.store.CloseLink) }

func change(in invocation, apply func(id, server string, by handoff.Party) (handoff.Link, error)) (result, error) {
	who, now, l, err := oneLinkArg(in)
	if err != nil {
		return result{}, err
	}
	by, err := who.partyIn(l)
	if err != nil {
		return result{}, err
	}
	if l, err = apply(l.ID, now.server, by); err != nil {
		return result{}, err
	}
	return changed(in, l, now, who)
}

// runLinkConfirm binds a suspended link to its sessions again, after the checks
// of a new link.
func runLinkConfirm(in invocation) (result, error) {
	who, now, l, err := oneLinkArg(in)
	if err != nil {
		return result{}, err
	}
	if !who.user {
		return result{}, userOnly("confirm a link")
	}
	switch l.State(now.server) {
	case handoff.LinkClosed:
		return result{}, Conflict("link %s is closed: make a new one", l.ID)
	case handoff.LinkSuspended:
	default:
		return changed(in, l, now, who) // confirmed already
	}
	unsure := l.Unsure // the confirmation ends that
	designer, implementer, err := now.ends(l)
	if err != nil {
		return result{}, err
	}
	if err := now.checkEnds(in.ctx, in.store, designer, implementer); err != nil {
		return result{}, err
	}
	ends, err := now.bind(in.ctx, designer, implementer)
	if err != nil {
		return result{}, err
	}
	if l, err = in.store.ConfirmLink(l.ID, handoff.Party{Role: handoff.RoleUser}, ends); err != nil {
		return result{}, err
	}
	if now, err = look(in.ctx); err != nil {
		return result{}, err
	}
	res, err := changed(in, l, now, who)
	if err != nil || !unsure {
		return res, err
	}
	const warning = "a record of this link is damaged, so a pause may have been lost: \"handoff link status\" shows who has paused it; if a pause is missing there, pause the link again"
	res.data.(map[string]any)["warning"] = warning
	show := res.text
	res.text = func(w io.Writer) {
		show(w)
		fmt.Fprintf(w, "Warning: %s.\n", warning)
	}
	return res, nil
}
