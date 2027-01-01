package handoffcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/seunggabi/agent9s/internal/handoff"
	"github.com/seunggabi/agent9s/internal/session"
	"github.com/seunggabi/agent9s/internal/tmux"
)

// startedBy is replaced in tests, which may themselves be run by an agent.
var startedBy = session.StartedBy

// actor is who asks for a change: the user, or a session.
type actor struct {
	user   bool
	caller session.Caller // when not the user
}

// currentActor tells the user from a session. The user has neither $TMUX nor
// $TMUX_PANE, and neither an agent nor a tmux server started this process. What
// has no pane but fails that, such as tmux run-shell, is nobody and is refused.
// This catches mistakes only: docs/handoff.md says what it cannot prove.
func currentActor(ctx context.Context) (actor, error) {
	who, err := claimedActor(ctx)
	if err != nil || who.user {
		return who, err
	}
	store, err := openHere()
	if err != nil {
		return actor{}, err
	}
	st, err := store.State()
	if err != nil {
		return actor{}, err
	}
	return who, genuine(ctx, st, who.caller)
}

// genuine refuses a session that carries the instance ID of another one, and so
// would act as that one.
func genuine(ctx context.Context, st *handoff.State, caller session.Caller) error {
	if caller.External || caller.Instance == "" {
		return nil
	}
	foreign := foreignID(st, caller.Instance, caller.Server, caller.ID)
	if !foreign && st.Place(caller.Instance).Session == "" {
		// Not linked yet, or the record is damaged: only the other sessions can tell.
		now, err := look(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(now.sessions, func(l liveSession) bool { return l.ID == caller.ID })
		switch {
		case now.server == "":
			return errNoAnswer
		case i < 0:
			return fmt.Errorf("tmux does not list session %s any more: it cannot act", caller.Name)
		}
		foreign = now.sessions[i].foreign
	}
	if foreign {
		return Refused("session %s: %v, so it cannot act; take it away with: tmux set-option -u -t '%s' @cd_instance", caller.Name, errForeign, caller.ID)
	}
	return nil
}

// linkedAs returns what the tmux session at was linked as by its newest open link. One
// that lost its instance ID and was linked again had two, and only the last one counts.
func linkedAs(st *handoff.State, at handoff.Place) (l handoff.Link, p handoff.Party, ok bool) {
	for _, link := range st.Links() {
		for _, end := range []handoff.Party{link.Designer, link.Implementer} {
			if !link.Closed && st.Place(end.ID) == at {
				l, p, ok = link, end, true
			}
		}
	}
	return
}

// lostID is the refusal for a session that has an open link and lost its instance ID,
// or nil.
func lostID(st *handoff.State, caller session.Caller) error {
	if caller.External || caller.Instance != "" {
		return nil
	}
	l, p, ok := linkedAs(st, handoff.Place{Server: caller.Server, Session: caller.ID})
	if !ok {
		return nil
	}
	return Refused("session %s is the %s of link %s, but does not carry its instance ID any more, so it cannot act and gets nothing; give the ID back with: %s",
		caller.Name, p.Role, l.ID, restore(caller.ID, p.ID))
}

// explainLostID adds to an error that the session lost its instance ID, which is most
// likely the reason. A failure to find that out changes nothing.
func explainLostID(in invocation, refused *Error) error {
	caller, err := knownCaller(in.ctx)
	if err != nil || caller.External || caller.Instance != "" {
		return refused
	}
	st, err := in.store.State()
	if err != nil {
		return refused
	}
	lost := lostID(st, caller)
	if lost == nil || strings.Contains(refused.Error(), lost.Error()) {
		return refused
	}
	return &Error{Exit: refused.Exit, Code: refused.Code, Message: refused.Message + "; " + lost.Error()}
}

// claimedActor is currentActor before the instance ID of a session is checked against
// the log. A wait does that itself, since it must not hang on a locked mailbox.
func claimedActor(ctx context.Context) (actor, error) {
	caller, err := currentCaller(ctx)
	if err != nil || !caller.External {
		return actor{caller: caller}, err
	}
	if os.Getenv("TMUX") != "" || os.Getenv("TMUX_PANE") != "" {
		return actor{}, Refused("only one of $TMUX and $TMUX_PANE is set, as in tmux run-shell: this is neither a session nor the user outside tmux")
	}
	by, err := startedBy()
	if err != nil {
		return actor{}, err
	}
	if by != "" {
		return actor{}, Refused("this was started by %s, without a session: only a session, or the user in a terminal outside tmux, can do this", by)
	}
	return actor{user: true}, nil
}

// callerLookup is what currentCaller found, for explainLostID.
type callerLookup struct {
	done   bool
	caller session.Caller
	err    error
}

type callerKey struct{}

// rememberCaller returns a context in which currentCaller keeps what it finds.
func rememberCaller(ctx context.Context) context.Context {
	return context.WithValue(ctx, callerKey{}, &callerLookup{})
}

func currentCaller(ctx context.Context) (session.Caller, error) {
	caller, err := session.CurrentCaller(ctx)
	if errors.Is(err, tmux.ErrNoPane) {
		err = NotFound("%v", err)
	}
	if found, ok := ctx.Value(callerKey{}).(*callerLookup); ok {
		*found = callerLookup{true, caller, err}
	}
	return caller, err
}

// knownCaller is currentCaller without a second look at tmux.
func knownCaller(ctx context.Context) (session.Caller, error) {
	if found, ok := ctx.Value(callerKey{}).(*callerLookup); ok && found.done {
		return found.caller, found.err
	}
	return currentCaller(ctx)
}

func userOnly(what string) error {
	return Refused("only the user can %s: run this in a terminal outside tmux, not from a session", what)
}

// partyIn returns the actor as a sender on a link. A session that is not one of
// its two ends keeps no role, and the store refuses it.
func (a actor) partyIn(l handoff.Link) (handoff.Party, error) {
	if a.user {
		return handoff.Party{Role: handoff.RoleUser}, nil
	}
	self, _, ok := l.Sides(a.caller.Instance)
	if !ok {
		return self, Refused("session %s is not part of link %s: only its two sessions, or the user outside tmux, can change it", a.caller.Name, l.ID)
	}
	return self, nil
}

// CheckUser returns an error unless the user runs this, in a terminal outside tmux.
// what goes on after "only the user can".
func CheckUser(ctx context.Context, what string) error {
	who, err := claimedActor(ctx)
	if err == nil && !who.user {
		err = userOnly(what)
	}
	return err
}

// shownProject is the path of a project as a person knows it: of an ordinary checkout, and
// of its linked worktrees, the directory that holds .git. Others, such as a bare
// repository, have no such directory and keep their path.
func shownProject(path string) string {
	if filepath.Base(path) == ".git" {
		return filepath.Dir(path)
	}
	return path
}

// Project returns the path of the project of the current directory to show, and whether handoff
// is turned on for it. It writes nothing.
func Project() (path string, on bool, err error) {
	s, err := openHere()
	if err != nil {
		return "", false, err
	}
	on, err = s.Enabled()
	return shownProject(s.ProjectPath()), on, err
}
