package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sync"
	"time"

	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
)

// Variables for the tests.
var (
	// lookTimeout is as long as a refresh of the dashboard may take.
	lookTimeout = 20 * time.Second
	// secondLook is the pause before looking again. It is longer than the pauses in the
	// output of a session that works.
	secondLook = 1500 * time.Millisecond
)

// quietFor is how long a session must be without output to count as idle at once.
const quietFor = 30 * time.Second

// reader reads the sessions. Calls at the same time share one look: many tmux clients at
// once make a busy server refuse some, which looks like no server.
type reader struct {
	mu      sync.Mutex
	current *look
	manager *session.Manager // kept: it remembers what tmux or ps said before
	running sync.WaitGroup
}

type look struct {
	done     chan struct{}
	cancel   context.CancelFunc
	callers  int
	sessions []session.Session
	answered bool // by a tmux server
	err      error
}

// read returns the sessions, with the status unknown where it could not be read.
func (r *reader) read(ctx context.Context) ([]session.Session, report, error) {
	r.mu.Lock()
	l := r.current
	if l == nil {
		lookCtx, cancel := context.WithTimeout(context.Background(), lookTimeout)
		l = &look{done: make(chan struct{}), cancel: cancel}
		r.current = l
		r.running.Add(1)
		go func() {
			defer r.running.Done()
			l.sessions, l.answered, l.err = r.look(lookCtx)
			cancel()
			r.mu.Lock()
			if r.current == l { // the next call starts a new look
				r.current = nil
			}
			r.mu.Unlock()
			close(l.done)
		}()
	}
	l.callers++
	r.mu.Unlock()

	select {
	case <-l.done:
	case <-ctx.Done():
		r.mu.Lock()
		if l.callers--; l.callers == 0 { // nobody waits for it any more, or may join it
			if r.current == l {
				r.current = nil
			}
			l.cancel()
		}
		r.mu.Unlock()
		return nil, report{}, ctx.Err()
	}

	rep := report{Complete: true}
	switch {
	case errors.Is(l.err, session.ErrNoProcesses):
		rep.Complete = false
		rep.Notes = append(rep.Notes, "The processes could not be read: sessions outside tmux or with a name of their own may be missing, and a CLI may be unknown.")
	case l.err != nil:
		return nil, report{}, l.err
	}
	if !l.answered {
		// Not complete: two looks do not tell a busy tmux, or one with its socket in
		// another place, from none.
		rep.Complete = false
		rep.Notes = append(rep.Notes, "No tmux server was found, so no session in tmux is listed. A very busy tmux can answer in the same way: ask again if there should be one.")
	}
	unknown := 0
	for _, s := range l.sessions {
		if s.Status == session.StatusUnknown {
			unknown++
		}
	}
	if unknown > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("The status of %d session(s) could not be read.", unknown))
	}
	return l.sessions, rep, nil
}

// close waits until no tmux or ps that was started here is left.
func (r *reader) close() {
	r.mu.Lock()
	if r.current != nil {
		r.current.cancel()
	}
	r.mu.Unlock()
	done := make(chan struct{})
	go func() { r.running.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
	}
}

// look lists the sessions, and does it again when the first list may be wrong: a session
// that works can be silent for a moment, and a busy tmux can look like none. The dashboard
// corrects itself with its next refresh, but an answer here is final.
func (r *reader) look(ctx context.Context) (sessions []session.Session, answered bool, err error) {
	m, err := r.sessionManager()
	if err != nil {
		return nil, false, err
	}
	first, answered, err := list(ctx, m)
	if err != nil && !errors.Is(err, session.ErrNoProcesses) || !unsure(first) {
		return withUnknown(first), answered, err
	}
	select {
	case <-ctx.Done():
		return nil, false, ctx.Err()
	case <-time.After(secondLook):
	}
	second, answered, err := list(ctx, m)
	for i, s := range second {
		for _, f := range first {
			if s.ID == "" || f.ID != s.ID || !f.StartedAt.Equal(s.StartedAt) || f.NoStatus {
				continue
			}
			if s.NoStatus || s.Status == session.StatusIdle && f.Status == session.StatusActive {
				second[i].Status, second[i].NoStatus = f.Status, false
			}
		}
	}
	return withUnknown(second), answered, err
}

func list(ctx context.Context, m *session.Manager) (sessions []session.Session, answered bool, err error) {
	sessions, answered, err = m.ListAnswered(ctx)
	switch {
	case err == nil || errors.Is(err, session.ErrNoProcesses):
		return sessions, answered, err
	case errors.Is(err, tmux.ErrHangs) || errors.Is(err, context.DeadlineExceeded):
		return nil, false, errors.New("tmux did not answer in time, so the sessions are not known")
	}
	return nil, false, fmt.Errorf("tmux failed, so the sessions are not known: %s", clean(oneLine(err.Error()), maxPath))
}

// unsure reports whether a second look may show something else.
func unsure(sessions []session.Session) bool {
	managed := false
	for _, s := range sessions {
		if !s.Managed {
			continue
		}
		managed = true
		if s.NoStatus || s.Status == session.StatusIdle && time.Since(s.Activity) < quietFor {
			return true
		}
	}
	return !managed
}

// unknownCLI stands for a CLI that was not found.
const unknownCLI = "unknown"

// withUnknown replaces a status and a CLI that are a guess.
func withUnknown(sessions []session.Session) []session.Session {
	for i := range sessions {
		if sessions[i].NoStatus {
			sessions[i].Status = session.StatusUnknown
		}
		if sessions[i].NoAgent || sessions[i].Agent == "" {
			sessions[i].Agent = unknownCLI
		}
	}
	return sessions
}

// sessionManager looks for tmux with each call until it is found: an error in an answer
// reaches the user, one at the start only shows as a server that ended.
func (r *reader) sessionManager() (*session.Manager, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.manager != nil {
		return r.manager, nil
	}
	client, err := tmux.NewClient()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New("tmux was not found in PATH: install tmux, or set PATH for this server in the configuration of the MCP client, with the directory that `which tmux` shows in a terminal")
	}
	if err != nil {
		return nil, err
	}
	r.manager = session.NewManager(client)
	return r.manager, nil
}
