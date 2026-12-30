package handoffcli

import (
	"fmt"
	"strings"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// AmbiguousTarget reports that a receiver has to be named.
func AmbiguousTarget(format string, args ...any) *Error {
	return newError(exitInvalid, "ambiguous_target", format, args)
}

// pickLink returns the link over which the session self, in this role, sends to
// target: the name or instance ID of the other session, or a link ID. With no
// target there must be exactly one open link. Paused, suspended and gone ones
// count as well: a message must not go to another session because the one that
// was meant is paused. The error then lists the candidates.
//
// The caller appends with handoff.CheckLink, which tests the link again under
// the lock.
func pickLink(links []handoff.Link, now scene, self string, role handoff.Role, target string) (handoff.Link, error) {
	var found, closed []handoff.Link
	for _, l := range links {
		me, peer, ok := l.Sides(self)
		if !ok || me.Role != role {
			continue
		}
		if target != "" && target != l.ID && target != peer.ID && target != now.name(peer) {
			continue
		}
		if l.Closed {
			closed = append(closed, l)
		} else {
			found = append(found, l)
		}
	}
	switch {
	case len(found) > 1:
		list := make([]string, len(found))
		for i, l := range found {
			_, peer, _ := l.Sides(self)
			state := string(l.State(now.server))
			if now.gone(peer) {
				state += ", gone"
			}
			list[i] = fmt.Sprintf("%s (link %s, %s)", now.name(peer), l.ID, state)
		}
		return handoff.Link{}, AmbiguousTarget("nothing was sent: name one of these sessions or links: %s", strings.Join(list, "; "))
	case len(found) == 0 && len(closed) > 0:
		return handoff.Link{}, Refused("link %s delivers nothing: it is closed", closed[len(closed)-1].ID)
	case len(found) == 0 && target != "":
		return handoff.Link{}, NotFound("this session has no link to %s as %s", target, role)
	case len(found) == 0:
		return handoff.Link{}, NotFound("this session has no link as %s", role)
	}
	l := found[0]
	if why := l.Reason(now.server); why != "" {
		return handoff.Link{}, Refused("link %s delivers nothing: %s", l.ID, why)
	}
	if _, peer, _ := l.Sides(self); now.gone(peer) {
		return handoff.Link{}, Refused("link %s delivers nothing: session %s has ended", l.ID, peer.Name)
	}
	return l, nil
}
