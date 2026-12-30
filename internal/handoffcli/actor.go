package handoffcli

import (
	"context"
	"errors"
	"os"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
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

func currentCaller(ctx context.Context) (session.Caller, error) {
	caller, err := session.CurrentCaller(ctx)
	if errors.Is(err, tmux.ErrNoPane) {
		return caller, NotFound("%v", err)
	}
	return caller, err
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
