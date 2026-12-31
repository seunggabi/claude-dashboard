package app

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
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

	last    map[string]*handoff.State // by project ID
	running map[string]chan stateResult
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
		root: filepath.Join(home, ".claude-dashboard", "handoff"),
		wait: handoffWait,
		live: func(ctx context.Context) (ui.HandoffLive, error) { return liveInstances(ctx, client) },
	}
}

// liveInstances asks tmux for its server and the instance IDs. It gives no
// session an ID.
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
	if _, err := os.Lstat(l.root); errors.Is(err, fs.ErrNotExist) {
		return HandoffMsg{}
	}
	var projects []ui.HandoffProject
	seen := map[string]bool{}
	last := map[string]*handoff.State{}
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
		p := ui.HandoffProject{Path: store.ProjectPath(), State: l.last[id], Err: err}
		if err == nil {
			if r := l.read(store); r.err != nil {
				p.Err = r.err
			} else {
				p.State = r.state
			}
		}
		if p.State != nil {
			last[id] = p.State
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
	return HandoffMsg{Handoff: ui.NewHandoff(projects, live)}
}

// read is State with a limit on the wait. A read that takes longer goes on, and
// the next look takes its result instead of starting another one.
func (l *handoffLoader) read(store *handoff.Store) stateResult {
	id := store.ProjectID()
	c := l.running[id]
	if c == nil {
		c = make(chan stateResult, 1)
		go func() {
			state, err := store.State()
			c <- stateResult{state, err}
		}()
	}
	select {
	case r := <-c:
		delete(l.running, id)
		return r
	case <-time.After(l.wait):
		if l.running == nil {
			l.running = map[string]chan stateResult{}
		}
		l.running[id] = c
		return stateResult{err: handoff.ErrBusy}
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
	n := 4 // title, empty line, status bar, key hints
	for _, more := range []bool{m.err != nil, len(m.handoff.Notices) > 0, m.killTargets != nil, m.filtering} {
		if more {
			n++
		}
	}
	return n
}
