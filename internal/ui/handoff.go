package ui

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// Handoff is what the dashboard shows of the collaboration between sessions. It
// is made anew after each look at the mailboxes and never changed. Its texts are
// safe to print.
type Handoff struct {
	Rows    map[string]HandoffRow // by session name; only sessions with an open link
	Notices []string              // why something is missing
	News    []HandoffNews         // for notifications; only of logs that were read just now
}

// HandoffNews is what waits for someone in one project.
type HandoffNews struct {
	Project string // ID
	Last    uint64 // the last sequence in the log
	Print   string // as in HandoffProject
	Events  []HandoffEvent
}

// HandoffEvent is an open question, or a task that waits for a review. The names
// are those that tmux knows.
type HandoffEvent struct {
	Seq      uint64
	Review   bool
	From, To string
}

// HandoffRow is the part of one session.
type HandoffRow struct {
	Role   string // "design", "impl" or "both"
	Unread int    // messages that the session has not read
	Items  []HandoffItem
}

// HandoffItem is a task of a session, or an open link that has none yet. What
// waits for someone comes first, and what is over last.
type HandoffItem struct {
	Link    string
	Role    handoff.Role // what the session itself does
	Partner string       // name of the other session, for the screen
	Session string       // its tmux name now, "" when it has ended
	Trouble string       // "paused", "suspended" or "gone"; "" while the link delivers
	Reason  string       // the same in words

	Task    string // "" for a link without a task
	State   handoff.TaskState
	Damaged bool   // a record of the task cannot be used
	Title   string // of its design

	design *handoff.DesignVersion // what it was sent with, nil if that cannot be read
	newer  bool                   // the design has a newer version

	questions []handoff.Question

	store  *handoff.Store
	log    *handoff.State // that all this is from
	result bool           // one was submitted
}

// TaskFilter selects sessions by the state of their tasks.
type TaskFilter int

const (
	AllTasks TaskFilter = iota
	AnswerWaiting
	ReviewWaiting
)

// Next returns the filter that follows, and after the last one no filter.
func (f TaskFilter) Next() TaskFilter { return (f + 1) % (ReviewWaiting + 1) }

func (f TaskFilter) String() string {
	return [...]string{"", "waiting for an answer", "waiting for review"}[f]
}

// Has reports whether a task of the session is in the state of the filter. A
// damaged task is not: nothing can be added to it.
func (r HandoffRow) Has(f TaskFilter) bool {
	return f == AllTasks || slices.ContainsFunc(r.Items, f.matches)
}

// First returns the item that stands for the row: the most urgent one that the
// filter asks for. A row has at least one item.
func (r HandoffRow) First(f TaskFilter) HandoffItem {
	return r.Items[max(0, slices.IndexFunc(r.Items, f.matches))]
}

func (f TaskFilter) matches(i HandoffItem) bool {
	want := map[TaskFilter]handoff.TaskState{AnswerWaiting: handoff.StateWaitingAnswer, ReviewWaiting: handoff.StateSubmitted}[f]
	return want != "" && i.State == want && !i.Damaged
}

// taskStates holds the words for the states, the most urgent state first.
var taskStates = []struct {
	state handoff.TaskState
	word  string
}{
	{handoff.StateWaitingAnswer, "question"},
	{handoff.StateSubmitted, "review"},
	{handoff.StateBlocked, "blocked"},
	{handoff.StateChangesRequested, "changes"},
	{handoff.StateCancelRequested, "cancelling"},
	{handoff.StateInterrupted, "stopped"},
	{handoff.StateAccepted, "working"},
	{handoff.StateSent, "sent"},
	{"", ""}, // a link without a task
	{handoff.StateRejected, "rejected"},
	{handoff.StateCancelled, "cancelled"},
	{handoff.StateDone, "done"},
}

func (i HandoffItem) rank() int {
	for n, s := range taskStates {
		if s.state == i.State {
			return n
		}
	}
	return len(taskStates)
}

// word is the state of the task, or what is wrong with a link without one.
func (i HandoffItem) word() string {
	switch n := i.rank(); {
	case i.Damaged:
		return "damaged"
	case i.Task == "":
		return i.Trouble
	case n < len(taskStates):
		return taskStates[n].word
	}
	return oneLine(string(i.State))
}

// Key tells the items of a session apart, also after the next look.
func (i HandoffItem) Key() string { return i.Link + i.Task }

// HandoffProject is one mailbox as it was read.
type HandoffProject struct {
	ID    string
	Path  string
	State *handoff.State // the last one that could be read, or nil
	Store *handoff.Store
	Print string // tells this state of the log from later ones, "" if nothing does
	Err   error  // why there is no newer one
}

// HandoffLive is what tmux looks like now.
type HandoffLive struct {
	Server   string
	Sessions map[string]string // session name by instance ID
}

// NewHandoff works out what to show.
func NewHandoff(projects []HandoffProject, live HandoffLive) Handoff {
	h := Handoff{Rows: map[string]HandoffRow{}}
	for _, p := range projects {
		if why := p.trouble(); why != "" {
			name := filepath.Base(strings.TrimSuffix(p.Path, "/.git"))
			h.Notices = append(h.Notices, fmt.Sprintf("Handoff in %s: %s", oneLine(name), why))
		}
		if p.State == nil {
			continue
		}
		if p.Err == nil {
			h.News = append(h.News, p.news(live))
		}
		links := p.State.Links()
		versions := map[string]version{}
		for _, d := range p.State.Designs() {
			for n, v := range d.Versions {
				versions[v.ID] = version{&d.Versions[n], n < len(d.Versions)-1 || slices.ContainsFunc(d.Unusable, func(u handoff.UnusableVersion) bool { return u.Version > v.Version })}
			}
		}
		for instance, name := range live.Sessions {
			if row := newHandoffRow(p.State, links, versions, instance, live); len(row.Items) > 0 {
				for n := range row.Items {
					row.Items[n].store = p.Store
				}
				row.Unread = len(p.State.Unread(instance))
				h.Rows[name] = row
			}
		}
	}
	return h
}

func (p HandoffProject) news(live HandoffLive) HandoffNews {
	news := HandoffNews{Project: p.ID, Print: p.Print}
	for _, r := range p.State.Records {
		news.Last = max(news.Last, r.Seq)
	}
	name := func(party handoff.Party) string {
		if name := live.Sessions[party.ID]; name != "" {
			return oneLine(name)
		}
		return "a session that has ended"
	}
	for _, t := range p.State.Tasks() {
		if t.Damaged {
			continue
		}
		for _, e := range t.Events {
			review := t.State == handoff.StateSubmitted && e.After == t.State && e.Before != e.After
			if review || slices.Contains(t.Open, e.ID) {
				news.Events = append(news.Events, HandoffEvent{e.Seq, review, name(e.From), name(e.To)})
			}
		}
	}
	return news
}

// trouble says in a few words what is wrong with the mailbox. The error itself
// is not shown: it may hold the name of a file that someone else chose.
func (p HandoffProject) trouble() string {
	why := ""
	switch {
	case errors.Is(p.Err, handoff.ErrBusy):
		why = "the log is locked by another program"
	case errors.Is(p.Err, handoff.ErrUnsupported):
		why = "the log was written by a newer version"
	case errors.Is(p.Err, handoff.ErrDamaged):
		why = "the log is damaged"
	case p.Err != nil:
		why = "the log cannot be read"
	case p.State != nil && len(p.State.Damaged) > 0:
		for _, d := range p.State.Damaged {
			if d.Blocking {
				return "some records may be from a newer version"
			}
		}
		return fmt.Sprintf("%d damaged file(s) in the log", len(p.State.Damaged))
	}
	if why != "" && p.State != nil {
		why += "; this is what it said before"
	}
	return why
}

type version struct {
	*handoff.DesignVersion
	newer bool
}

func newHandoffRow(st *handoff.State, links []handoff.Link, versions map[string]version, instance string, live HandoffLive) HandoffRow {
	var row HandoffRow
	for _, l := range links {
		self, peer, ok := l.Sides(instance)
		if !ok || l.Closed {
			continue
		}
		role := "impl"
		if self.Role == handoff.RoleDesigner {
			role = "design"
		}
		if row.Role != "" && row.Role != role {
			role = "both"
		}
		row.Role = role

		item := HandoffItem{Link: l.ID, Role: self.Role, Partner: oneLine(peer.Name), Session: live.Sessions[peer.ID]}
		if state := l.State(live.Server); state != handoff.LinkActive {
			item.Trouble, item.Reason = string(state), l.Reason(live.Server)
		} else if item.Session == "" {
			item.Trouble, item.Reason = "gone", "the session has ended"
		}
		if item.Session != "" {
			item.Partner = oneLine(item.Session)
		}
		tasks := st.Tasks()
		slices.Reverse(tasks) // the newest first
		some := false
		for _, t := range tasks {
			if t.Link != l.ID || t.Designer.ID != instance && t.Assignee.ID != instance {
				continue
			}
			some = true
			it := item
			it.Task, it.State, it.Damaged = t.ID, t.State, t.Damaged
			it.questions = st.Questions(t.ID)
			it.log = st
			it.result = slices.ContainsFunc(t.Events, func(e handoff.Event) bool { return e.Kind == handoff.KindTaskSubmit })
			if id, err := st.TaskVersion(t.ID); err == nil {
				if v, ok := versions[id]; ok {
					it.design, it.newer, it.Title = v.DesignVersion, v.newer, oneLine(v.Title)
				}
			}
			row.Items = append(row.Items, it)
		}
		if !some {
			row.Items = append(row.Items, item)
		}
	}
	slices.SortStableFunc(row.Items, func(a, b HandoffItem) int { return a.rank() - b.rank() })
	return row
}
