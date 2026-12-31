package handoffcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
	"github.com/seunggabi/claude-dashboard/internal/session"
	"github.com/seunggabi/claude-dashboard/internal/tmux"
)

// scene is what tmux looks like now, gathered before the store takes its lock.
type scene struct {
	client   *tmux.Client
	server   string // "" when no server answered
	noSocket bool   // no server answered since there is no socket, so none is busy
	st       *handoff.State
	sessions []liveSession
}

type liveSession struct {
	tmux.SessionRef
	instance string // "" when it has none, or none that can be used
	badID    bool
	foreign  bool   // badID, since it carries the ID of another session
	group    string // its session group, "" for none
}

// errNoAnswer is for a caller that is in tmux, or needs it: no server there says
// nothing about any session.
var errNoAnswer = errors.New("tmux does not answer: try again, and start tmux if it is not running")

var errForeign = errors.New("it carries the instance ID of another session")

// foreignID reports whether a session that carries an ID is not the one that was
// linked with it. Any process can change the option, but not the tmux session ID.
func foreignID(st *handoff.State, instance, server, id string) bool {
	at := st.Place(instance)
	return at.Server != "" && (at.Server != server || at.Session != "" && at.Session != id)
}

// look reads the server the caller is on. It changes nothing. A session with the ID
// of another one counts as one with a bad ID.
func look(ctx context.Context) (scene, error) {
	client, err := session.CallerClient()
	if err != nil {
		return scene{}, err
	}
	store, err := openHere()
	if err != nil {
		return scene{}, err
	}
	now := scene{client: client}
	if now.st, err = store.State(); err != nil {
		return scene{}, err
	}
	if now.server, err = client.ServerID(ctx); err != nil {
		return now, err
	}
	if now.server == "" {
		if os.Getenv("TMUX") != "" {
			return scene{}, errNoAnswer
		}
		_, err = client.ServerPID(ctx)
		now.noSocket = errors.Is(err, tmux.ErrNoSocket)
		return now, nil
	}
	refs, err := client.AnsweredSessions(ctx)
	groups := map[string]string{}
	if err == nil {
		groups, err = client.Groups(ctx)
	}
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
		now.sessions = append(now.sessions, liveSession{SessionRef: ref, instance: id, badID: bad, group: groups[ref.ID]})
	}
	carried := map[string]int{}
	for _, l := range now.sessions {
		carried[l.instance]++
	}
	for i := range now.sessions {
		l := &now.sessions[i]
		if l.instance != "" && (foreignID(now.st, l.instance, now.server, l.ID) || carried[l.instance] > 1 && now.st.Place(l.instance).Session == "") {
			l.instance, l.badID, l.foreign = "", true, true
		}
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

// linked returns the session that was linked as p on this server, whatever ID it
// carries now.
func (s scene) linked(p handoff.Party) (liveSession, bool) {
	if s.st == nil {
		return liveSession{}, false
	}
	at := s.st.Place(p.ID)
	i := slices.IndexFunc(s.sessions, func(l liveSession) bool { return at.Server == s.server && at.Session == l.ID })
	if i < 0 {
		return liveSession{}, false
	}
	return s.sessions[i], true
}

// lost returns the session that was linked as p and is there, but does not carry the
// instance ID of p any more.
func (s scene) lost(p handoff.Party) (liveSession, bool) {
	if _, ok := s.live(p); ok {
		return liveSession{}, false
	}
	return s.linked(p)
}

// restore says how a session gets its instance ID back.
func restore(id, instance string) string {
	return fmt.Sprintf("tmux set-option -t '%s' @cd_instance %s", id, instance)
}

// gone reports whether the session has ended, as far as this server knows. Without an
// answer of a server nothing is known.
func (s scene) gone(p handoff.Party) bool {
	if s.server == "" {
		return false
	}
	_, carries := s.live(p)
	_, there := s.linked(p)
	return !carries && !there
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
	if s.server == "" {
		return liveSession{}, errNoAnswer
	}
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
	return Refused("session %s of link %s has ended, or does not carry its instance ID any more: close the link and make a new one", p.Name, l.ID)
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
		if l.foreign {
			return Refused("session %s: %v; take it away with: tmux set-option -u -t '%s' @cd_instance", l.Name, errForeign, l.ID)
		}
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
		DesignerSession: designer.ID, ImplementerSession: implementer.ID,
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
	if err == nil && server == "" {
		err = errNoAnswer
	}
	if err == nil && server != s.server {
		err = Conflict("the tmux server was restarted meanwhile: try again")
	}
	return ends, err
}
