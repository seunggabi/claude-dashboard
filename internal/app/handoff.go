package app

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/seunggabi/claude-dashboard/internal/brand"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
	"github.com/seunggabi/claude-dashboard/internal/ui"
)

// handoffWait is how long one look waits for a mailbox that is locked. The store
// itself waits much longer.
const handoffWait = 2 * time.Second

// HandoffMsg carries what the mailboxes said.
type HandoffMsg struct {
	Handoff ui.Handoff
	Err     error // tmux did not answer: nothing is known
}

// handoffLoader reads the mailboxes of the projects of the sessions. It changes
// nothing in them. Only one load may run at a time.
type handoffLoader struct {
	root string // the handoff directory
	wait time.Duration
	live func(context.Context) (ui.HandoffLive, error)
	tell func(ui.Handoff) // sends notifications; may be nil

	// skip reports whether nothing is new since this print of a project; may be
	// nil. The project is then left out.
	skip func(project, print string) bool

	last    map[string]known // by project ID
	running map[string]reading

	// What the last look showed, and what it was made from.
	projects []ui.HandoffProject
	seen     ui.HandoffLive
	shown    ui.Handoff
}

// known is a state with the print of the log that was taken before it was read.
type known struct {
	state *handoff.State
	print string
}

type reading struct {
	print  string
	result chan stateResult
}

type stateResult struct {
	state *handoff.State
	err   error
}

func newHandoffLoader(client *tmux.Client) *handoffLoader {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil // no home, no mailbox
	}
	return &handoffLoader{
		root: brand.DataPath(home, "handoff"),
		wait: handoffWait,
		live: func(ctx context.Context) (ui.HandoffLive, error) { return liveInstances(ctx, client) },
	}
}

// liveInstances asks tmux for its server and the instance IDs. It gives no
// session an ID. It is only asked when there are sessions, so without an answer it
// fails with tmux.ErrNoServer: none of them may be taken for ended then.
func liveInstances(ctx context.Context, client *tmux.Client) (ui.HandoffLive, error) {
	live := ui.HandoffLive{Sessions: map[string]string{}}
	var err error
	if live.Server, err = client.ServerID(ctx); err != nil {
		return live, err
	}
	out, err := client.ListSessions(ctx, "#{@cd_instance}|#{session_name}")
	if err != nil {
		return live, err
	}
	if live.Server == "" || out == "" {
		return live, tmux.ErrNoServer
	}
	for _, line := range strings.Split(out, "\n") {
		if id, name, ok := strings.Cut(line, "|"); ok && handoff.ValidID(id) {
			live.Sessions[id] = name
		}
	}
	return live, nil
}

// load reads the mailbox of every project that has one and has it turned on.
// Without one it asks nobody anything.
func (l *handoffLoader) load(ctx context.Context, sessions []session.Session) HandoffMsg {
	if allOff(l.root) {
		l.last = nil
		return HandoffMsg{}
	}
	var projects []ui.HandoffProject
	seen := map[string]bool{}
	last := map[string]known{}
	for _, s := range sessions {
		if !s.Managed || !filepath.IsAbs(s.Path) || seen[s.Path] {
			continue
		}
		seen[s.Path] = true
		store, err := handoff.Open(l.root, s.Path)
		if err != nil || seen[store.ProjectID()] {
			continue // a directory that is gone has no project
		}
		id := store.ProjectID()
		seen[id] = true
		on, err := store.Enabled()
		if err == nil && !on {
			continue
		}
		before := l.last[id]
		p := ui.HandoffProject{ID: id, Path: store.ProjectPath(), State: before.state, Store: store, Err: err}
		if err == nil {
			print := logPrint(filepath.Join(l.root, id), time.Now())
			if print != "" && l.skip != nil && l.skip(id, print) {
				continue
			}
			if print == "" || print != before.print {
				before.print = "" // of a state that is no longer the newest
				if r := l.read(store, print); r.err != nil {
					p.Err = r.err
				} else {
					p.State = r.state
					if !readAgain(r.state) {
						p.Print = print
					}
				}
			} else {
				p.Print = print
			}
		}
		if p.State != nil {
			last[id] = known{p.State, p.Print}
		}
		projects = append(projects, p)
	}
	l.last = last
	if len(projects) == 0 {
		return HandoffMsg{}
	}
	live, err := l.live(ctx)
	if err != nil {
		return HandoffMsg{Err: err}
	}
	if !l.sameAs(projects, live) {
		l.projects, l.seen, l.shown = projects, live, ui.NewHandoff(projects, live)
	}
	if l.tell != nil {
		l.tell(l.shown)
	}
	return HandoffMsg{Handoff: l.shown}
}

// sameAs reports whether the last look was made from the same.
func (l *handoffLoader) sameAs(projects []ui.HandoffProject, live ui.HandoffLive) bool {
	return l.shown.Rows != nil && live.Server == l.seen.Server && maps.Equal(live.Sessions, l.seen.Sessions) &&
		slices.EqualFunc(projects, l.projects, func(a, b ui.HandoffProject) bool {
			return a.ID == b.ID && a.Path == b.Path && a.State == b.State && a.Print == b.Print && a.Err == nil && b.Err == nil
		})
}

// readAgain reports whether a file could not be read. That can end without a
// change to the file.
func readAgain(st *handoff.State) bool {
	return slices.ContainsFunc(st.Damaged, func(d handoff.Damaged) bool { return d.Reason == "cannot be read" })
}

// read is State with a limit on the wait. print was taken just before. A read that
// takes longer goes on, and the next look waits for it instead of starting another
// one. It takes the result only if the log is still the same.
func (l *handoffLoader) read(store *handoff.Store, print string) stateResult {
	id := store.ProjectID()
	timeout := time.After(l.wait)
	for {
		run, old := l.running[id]
		if !old {
			run = reading{print, make(chan stateResult, 1)}
			go func() {
				state, err := store.State()
				run.result <- stateResult{state, err}
			}()
		}
		select {
		case r := <-run.result:
			delete(l.running, id)
			if !old || print != "" && run.print == print {
				return r
			}
		case <-timeout:
			if l.running == nil {
				l.running = map[string]reading{}
			}
			l.running[id] = run
			return stateResult{err: handoff.ErrBusy}
		}
	}
}

// startHandoff starts a look at the mailboxes unless one is still running.
func (m *Model) startHandoff() tea.Cmd {
	if m.loader == nil || m.loadingHandoff {
		return nil
	}
	m.loadingHandoff = true
	loader, sessions := m.loader, m.sessions
	return func() tea.Msg { return loader.load(context.Background(), sessions) }
}

// linked reports whether a session of the list has an open link. Without one
// every screen and key is as if there were no collaboration.
func (m Model) linked() bool {
	for _, s := range m.sessions {
		if _, ok := m.handoff.Rows[s.Name]; ok {
			return true
		}
	}
	return false
}

// extraLines is how many lines the view has besides the session list.
func (m Model) extraLines() int {
	n := 3 + strings.Count(m.footer(), "\n") // title, empty line, footer
	if m.view == ViewDashboard && len(m.handoff.Notices) > 0 {
		n++
	}
	return n
}

// textHeight is the height of the terminal for a text to scroll through, which counts
// on two lines for the footer.
func (m Model) textHeight() int { return m.height + 1 - strings.Count(m.footer(), "\n") }

// place is a selection to come back to.
type place struct {
	session     string
	filterQuery string
	taskFilter  ui.TaskFilter
}

// byTask applies the filter by task state, which only linked sessions can pass.
// The session of the detail view stays in the list when its task goes on, so that
// the view does not turn to another session.
func (m Model) byTask(sessions []session.Session) []session.Session {
	if m.taskFilter == ui.AllTasks || !m.linked() {
		return sessions
	}
	var out []session.Session
	for _, s := range sessions {
		if row, ok := m.handoff.Rows[s.Name]; ok && row.Has(m.taskFilter) || (m.view == ViewDetail || m.view == ViewDoc) && s.Name == m.viewed {
			out = append(out, s)
		}
	}
	return out
}

// filterLabel is what the status bar says about the filters.
func (m Model) filterLabel() string {
	label := m.filterQuery
	if m.taskFilter != ui.AllTasks && m.linked() {
		if label != "" {
			label += ", "
		}
		label += m.taskFilter.String()
	}
	return label
}

// keepSelection makes a change to the list. With linked sessions the cursor stays
// with its session, wherever that moves. Without any it stays in its row, as it
// did before there was collaboration.
func (m *Model) keepSelection(change func()) {
	linked := m.linked()
	s, ok := m.selected()
	change()
	if m.view == ViewDoc && m.item != "" {
		s.Name = m.viewed // it may have been gone for a while
	}
	if ok && (linked || m.linked()) {
		m.selectSession(s.Name)
	}
}

// setHandoff takes over what a look found. Only a look can tell that no link is
// left: a list of sessions may just have other names than the look before it.
func (m *Model) setHandoff(h ui.Handoff) {
	m.handoff = h
	if len(h.Rows) == 0 {
		m.taskFilter, m.origins = ui.AllTasks, nil
	}
}

// itemIndex returns the item that the keys act on: the one chosen in the detail
// view, or -1 if that is gone. Another one must not take its place unseen. Only a
// link that was chosen before it had a task gives way to its first one.
func (m Model) itemIndex(row ui.HandoffRow) int {
	if m.item == "" {
		return 0 // the session was not linked when the view was opened
	}
	i := slices.IndexFunc(row.Items, func(i ui.HandoffItem) bool { return i.Key() == m.item })
	if i < 0 {
		i = slices.IndexFunc(row.Items, func(i ui.HandoffItem) bool { return i.Link == m.item })
	}
	return i
}

// currentItem returns the item of the selected session, if it is linked. The list
// shows the first one, the detail view the chosen one, if it is still there.
func (m Model) currentItem() (ui.HandoffItem, bool) {
	s, ok := m.selected()
	row, linked := m.handoff.Rows[s.Name]
	switch {
	case !ok || !linked:
		return ui.HandoffItem{}, false
	case m.view == ViewDetail || m.view == ViewDoc:
		if i := m.itemIndex(row); i >= 0 && s.Name == m.viewed {
			return row.Items[i], true
		}
		return ui.HandoffItem{}, false
	}
	return row.First(m.taskFilter), true
}

// leaveEnded goes back to the list when the session of the detail view is gone.
// Otherwise the view would show the next one in its place.
func (m *Model) leaveEnded() {
	if s, ok := m.selected(); m.view == ViewDetail && m.item != "" && (!ok || s.Name != m.viewed) {
		m.view = ViewDashboard
		m.err = fmt.Errorf("session %q has ended or is not in the list", m.viewed)
	}
}

// chooseItem reports whether the session has tasks or links to choose from.
func (m *Model) chooseItem(step int) bool {
	s, ok := m.selected()
	row, linked := m.handoff.Rows[s.Name]
	if !ok || !linked {
		return false
	}
	i := m.itemIndex(row) + step
	m.item = row.Items[min(max(i, 0), len(row.Items)-1)].Key()
	return true
}

func (m *Model) openDoc(doc ui.Doc) {
	m.view = ViewDoc
	m.doc = ui.NewDocView(doc, m.width, m.textHeight())
}

// refreshDoc brings the questions or the result on the screen up to date. A design
// never changes.
func (m *Model) refreshDoc() tea.Cmd {
	item, ok := m.currentItem()
	if m.view != ViewDoc {
		return nil
	}
	if !ok {
		m.endReview()
		return nil
	}
	switch m.doc.Doc.Name {
	case "questions":
		if item.HasQuestions() && !m.doc.Doc.Shows(item) {
			m.doc.SetDoc(item.QuestionsDoc())
		}
	case ui.ReviewDocName:
		if item.HasResult() && item.ReviewPrint() != m.reviewPrint {
			return m.loadReview(item)
		}
	}
	return nil
}

func (m Model) listed(name string) bool {
	return name != "" && slices.ContainsFunc(m.sessions, func(s session.Session) bool { return s.Name == name })
}

// jump selects the partner of the selected session. The view stays the same. A
// filter that hides the partner is lifted until the way back.
func (m *Model) jump() {
	item, ok := m.currentItem()
	if !ok {
		return
	}
	if !m.listed(item.Session) {
		m.err = fmt.Errorf("session %s has ended or is not in the list", item.Partner)
		return
	}
	if n := len(m.origins); n > 0 && m.origins[n-1].session == item.Session {
		m.jumpBack()
		return
	}
	m.item = item.Key() // the partner has the same task
	s, _ := m.selected()
	m.origins = append(m.origins, place{s.Name, m.filterQuery, m.taskFilter})
	m.showSession(item.Session)
}

// jumpBack undoes the last jump whose session is still there.
func (m *Model) jumpBack() {
	if !m.canJumpBack() {
		return
	}
	for n := len(m.origins); n > 0; n = len(m.origins) {
		to := m.origins[n-1]
		m.origins = m.origins[:n-1]
		if m.listed(to.session) {
			m.filterQuery, m.taskFilter = to.filterQuery, to.taskFilter
			m.showSession(to.session)
			return
		}
	}
}

// canJumpBack reports whether jumpBack has somewhere to go.
func (m Model) canJumpBack() bool {
	return m.linked() && slices.ContainsFunc(m.origins, func(p place) bool { return m.listed(p.session) })
}

// showSession selects a session that is in the list, if need be without filters.
func (m *Model) showSession(name string) {
	m.viewed, m.detailField = name, 0
	if !m.selectSession(name) {
		m.filterQuery, m.taskFilter = "", ui.AllTasks
		m.selectSession(name)
	}
}

// selectSession puts the cursor on a session, unless a filter hides it.
func (m *Model) selectSession(name string) bool {
	i := slices.IndexFunc(m.filteredSessions(), func(s session.Session) bool { return s.Name == name })
	if i >= 0 {
		m.cursor = i
		m.showCursor()
	}
	return i >= 0
}

// showCursor scrolls the list to the cursor.
func (m *Model) showCursor() {
	m.clampCursor()
	m.scrollOffset = max(m.scrollOffset, m.cursor-m.visibleSessionRows()+1)
}

// handoffKeys returns the keys of the collaboration that do something for the
// selected session in this view.
func (m Model) handoffKeys(view View) []ui.Key {
	var keys []ui.Key
	if view == ViewDoc && m.doc.Doc.Name == ui.ReviewDocName {
		return []ui.Key{{Name: "r", Short: "compare again"}}
	}
	if view != ViewDashboard && view != ViewDetail {
		return nil
	}
	if view == ViewDashboard && m.linked() {
		next := "Show only sessions " + m.taskFilter.Next().String()
		if m.taskFilter.Next() == ui.AllTasks {
			next = "Show all sessions again"
		}
		keys = append(keys, ui.Key{Name: "f", Short: "tasks", Desc: next})
	}
	item, ok := m.currentItem()
	s, _ := m.selected()
	if n := len(m.handoff.Rows[s.Name].Items); view == ViewDetail && (n > 1 || n > 0 && !ok) {
		keys = append(keys, ui.Key{Name: "↑/↓", Short: "choose", Desc: "Choose a task or link"})
	}
	if ok {
		if m.listed(item.Session) {
			keys = append(keys, ui.Key{Name: "p", Short: "partner", Desc: "Go to the partner, " + item.Partner})
		}
		if item.HasDesign() && view == ViewDetail {
			keys = append(keys, ui.Key{Name: "v", Short: "design", Desc: "Read the design of the task"})
		}
		if item.HasQuestions() && view == ViewDetail {
			keys = append(keys, ui.Key{Name: "a", Short: "questions", Desc: "Read the questions and answers of the task"})
		}
		if item.HasResult() && view == ViewDetail {
			keys = append(keys, ui.Key{Name: "w", Short: "result", Desc: "Review the last result of the task"})
		}
	}
	if m.canJumpBack() {
		keys = append(keys, ui.Key{Name: "b", Short: "return", Desc: "Return to where you came from"})
	}
	return keys
}

// helpKeys returns the keys for the help, which opens from the list: those that
// work there, and those of the detail view of the selected session.
func (m Model) helpKeys() []ui.Key {
	keys := m.handoffKeys(ViewDashboard)
	for _, k := range m.handoffKeys(ViewDetail) {
		if !slices.ContainsFunc(keys, func(have ui.Key) bool { return have.Name == k.Name }) {
			k.Desc += " (in the detail view, d)"
			keys = append(keys, k)
		}
	}
	return keys
}

func (m Model) handoffTitle() string {
	s, _ := m.selected()
	switch m.handoff.Rows[s.Name].Role {
	case "design":
		return "Handoff: the selected session is a designer"
	case "impl":
		return "Handoff: the selected session is an implementer"
	case "both":
		return "Handoff: the selected session is a designer and an implementer"
	}
	return "Handoff: the selected session has no link"
}
