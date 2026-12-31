package handoffcli

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
)

// scene is what tmux looks like now, gathered before the store takes its lock.
type scene struct {
	client   *tmux.Client
	server   string // "" when no server is running
	sessions []liveSession
}

type liveSession struct {
	tmux.SessionRef
	instance string // "" when it has none, or none that can be used
	badID    bool
	origin   tmux.Origin // zero when it is not known
}

// look reads the server the caller is on. It changes nothing.
func look(ctx context.Context) (scene, error) {
	client, err := session.CallerClient()
	if err != nil {
		return scene{}, err
	}
	now := scene{client: client}
	if now.server, err = client.ServerID(ctx); err != nil || now.server == "" {
		return now, err
	}
	refs, err := client.Sessions(ctx)
	if err != nil {
		return scene{}, err
	}
	origins, err := client.Origins(ctx)
	if err != nil {
		return scene{}, err
	}
	for _, ref := range refs {
		id, err := client.ReadInstanceID(ctx, ref.ID)
		// One bad session must not stop the work on links of others.
		bad := errors.Is(err, tmux.ErrBadInstance)
		if err != nil && !bad {
			return scene{}, fmt.Errorf("session %s: %w", ref.Name, err)
		}
		now.sessions = append(now.sessions, liveSession{SessionRef: ref, instance: id, badID: bad, origin: origins[ref.ID]})
	}
	return now, nil
}

func (s scene) live(p handoff.Party) (liveSession, bool) {
	i := slices.IndexFunc(s.sessions, func(l liveSession) bool { return p.ID != "" && l.instance == p.ID })
	if i < 0 {
		return liveSession{}, false
	}
	return s.sessions[i], true
}

// gone reports whether the session has ended, as far as this server knows.
func (s scene) gone(p handoff.Party) bool {
	_, ok := s.live(p)
	return !ok
}

// name is what the session is called now, or was called when it was linked.
func (s scene) name(p handoff.Party) string {
	if l, ok := s.live(p); ok {
		return l.Name
	}
	return p.Name
}

// find returns the session that arg names: its name, instance ID or tmux ID.
func (s scene) find(arg string) (liveSession, error) {
	return s.only(arg, func(l liveSession) bool { return l.Name == arg || l.ID == arg || l.instance == arg })
}

// findName is find for a stored name, which is never taken for an ID.
func (s scene) findName(name string) (liveSession, error) {
	return s.only(name, func(l liveSession) bool { return l.Name == name })
}

func (s scene) only(arg string, match func(liveSession) bool) (liveSession, error) {
	var found []liveSession
	for _, l := range s.sessions {
		if arg != "" && match(l) {
			found = append(found, l)
		}
	}
	switch len(found) {
	case 0:
		return liveSession{}, NotFound("there is no session %q: see \"handoff sessions\"", arg)
	case 1:
		return found[0], nil
	}
	return liveSession{}, Invalid("%q is the name of one session and the ID of another", arg)
}

// ends returns the sessions to confirm a link with. On the server it was made on
// they are the same sessions, whatever they are called now: another one may have
// taken a name. Only after a restart, which gives new IDs, are they looked up by
// name.
func (s scene) ends(l handoff.Link) (designer, implementer liveSession, err error) {
	if l.Server != s.server {
		if designer, err = s.findName(l.Designer.Name); err == nil {
			implementer, err = s.findName(l.Implementer.Name)
		}
		return
	}
	var ok bool
	if designer, ok = s.live(l.Designer); !ok {
		return designer, implementer, ended(l, l.Designer)
	}
	if implementer, ok = s.live(l.Implementer); !ok {
		return designer, implementer, ended(l, l.Implementer)
	}
	return
}

func ended(l handoff.Link, p handoff.Party) error {
	return Refused("session %s of link %s has ended: close the link and make a new one", p.Name, l.ID)
}

// checkEnds refuses two sessions that cannot be linked in this project, with
// the reason. It changes nothing.
func (s scene) checkEnds(ctx context.Context, store *handoff.Store, designer, implementer liveSession) error {
	if designer.ID == implementer.ID {
		return Refused("session %s cannot be linked to itself: name a Codex and a Claude session", designer.Name)
	}
	linkable, err := session.ListLinkable(ctx, s.client)
	if err != nil {
		return err
	}
	runs := func(l liveSession) []string {
		if i := slices.IndexFunc(linkable, func(k session.Linkable) bool { return k.ID == l.ID }); i >= 0 {
			return linkable[i].Agents
		}
		return nil
	}
	d, i := runs(designer), runs(implementer)
	if !slices.Contains(d, "codex") && !slices.Contains(i, "claude") && slices.Contains(d, "claude") && slices.Contains(i, "codex") {
		return Refused("the roles are swapped: %s runs claude and %s runs codex; name the designer (codex) first, then the implementer (claude)",
			designer.Name, implementer.Name)
	}
	for _, end := range []struct {
		role, cli string
		session   liveSession
		has       []string
	}{{"designer", "codex", designer, d}, {"implementer", "claude", implementer, i}} {
		if len(end.has) == 0 {
			return Refused("the %s must run %s, but %s runs no agent (a grouped view of a session counts as the first session of its group)",
				end.role, end.cli, end.session.Name)
		}
		if !slices.Contains(end.has, end.cli) {
			return Refused("the %s must run %s, but %s runs %s", end.role, end.cli, end.session.Name, strings.Join(end.has, " and "))
		}
	}
	for _, l := range []liveSession{designer, implementer} {
		if l.badID {
			return Refused("session %s: %v", l.Name, tmux.ErrBadInstance)
		}
		other, err := openStore(l.Path)
		if err != nil {
			return Refused("cannot tell which repository session %s belongs to: %v", l.Name, err)
		}
		if other.ProjectID() != store.ProjectID() {
			return Refused("session %s belongs to another repository: %s, not %s", l.Name, other.ProjectPath(), store.ProjectPath())
		}
	}
	return nil
}

// bind gives both sessions their instance IDs and returns them as the ends of a
// link. It is called after every check that can be made without the store.
func (s scene) bind(ctx context.Context, designer, implementer liveSession) (handoff.LinkEnds, error) {
	ends := handoff.LinkEnds{
		Server:      s.server,
		Designer:    handoff.Party{Name: designer.Name, Role: handoff.RoleDesigner},
		Implementer: handoff.Party{Name: implementer.Name, Role: handoff.RoleImplementer},
	}
	var err error
	if ends.Designer.ID, err = s.client.InstanceID(ctx, designer.ID); err != nil {
		return ends, fmt.Errorf("session %s: %w", designer.Name, err)
	}
	if ends.Implementer.ID, err = s.client.InstanceID(ctx, implementer.ID); err != nil {
		return ends, fmt.Errorf("session %s: %w", implementer.Name, err)
	}
	server, err := s.client.ServerID(ctx)
	if err == nil && server != s.server {
		err = Conflict("the tmux server was restarted meanwhile: try again")
	}
	return ends, err
}
