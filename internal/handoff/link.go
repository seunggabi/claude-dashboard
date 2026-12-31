package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Kinds of the records that make up a link. The first starts it, the others
// change it. None has a receiver: they are no messages.
const (
	KindLink        = "link"
	KindLinkConfirm = "link.confirm"
	KindLinkPause   = "link.pause"
	KindLinkResume  = "link.resume"
	KindLinkClose   = "link.close"
)

// LinkState says whether a link delivers.
type LinkState string

const (
	LinkActive    LinkState = "active"
	LinkPaused    LinkState = "paused"
	LinkSuspended LinkState = "suspended"
	LinkClosed    LinkState = "closed"
)

// LinkEnds is what a link joins, and the tmux server both sessions are on. It
// is the data of the records that start and confirm a link.
type LinkEnds struct {
	Server      string `json:"server"`
	Designer    Party  `json:"designer"`
	Implementer Party  `json:"implementer"`
	// The tmux IDs ("$3") of both sessions, which nobody can change and which are not
	// given again while the server runs. "" when they are not known.
	DesignerSession    string `json:"designer_session,omitempty"`
	ImplementerSession string `json:"implementer_session,omitempty"`
}

var sessionPattern = regexp.MustCompile(`^(\$[0-9]+)?$`)

func (e LinkEnds) validate() error {
	switch {
	case e.Server == "":
		return fmt.Errorf("%w: a link without a tmux server", ErrInvalid)
	case !ValidID(e.Designer.ID) || !ValidID(e.Implementer.ID):
		return fmt.Errorf("%w: a link needs two session IDs", ErrInvalid)
	case e.Designer.Role != RoleDesigner || e.Implementer.Role != RoleImplementer:
		return fmt.Errorf("%w: a link joins a designer and an implementer", ErrInvalid)
	case !sessionPattern.MatchString(e.DesignerSession) || !sessionPattern.MatchString(e.ImplementerSession):
		return fmt.Errorf("%w: a tmux session ID", ErrInvalid)
	case e.Designer.ID == e.Implementer.ID:
		return fmt.Errorf("%w: a session cannot be linked to itself", ErrRefused)
	}
	return nil
}

// Link is the current state of one link.
type Link struct {
	ID   string
	Time time.Time // when it was made; a confirmation does not change it
	LinkEnds
	PausedBy []Role // who paused it and has not resumed it
	Closed   bool
	// Unsure is set when a record of the link itself cannot be used. It may have
	// been a pause or the end of the link, so the user has to confirm it.
	Unsure bool

	doubtful bool // Unsure at any time; a confirmation does not change it
}

// State returns the state of the link as seen on the given tmux server, ""
// when none is running.
func (l Link) State(server string) LinkState {
	switch {
	case l.Closed:
		return LinkClosed
	case l.Unsure || l.Server != server:
		return LinkSuspended
	case len(l.PausedBy) > 0:
		return LinkPaused
	}
	return LinkActive
}

// Reason explains a state other than active, "" for an active link.
func (l Link) Reason(server string) string {
	switch l.State(server) {
	case LinkClosed:
		return "it is closed"
	case LinkSuspended:
		if l.Unsure {
			return "it is suspended until the user confirms it: one of its records is damaged"
		}
		if server == "" {
			return "no tmux server answered, so it is not known whether it can deliver"
		}
		return "it is suspended until the user confirms it: it was made on another tmux server"
	case LinkPaused:
		by := make([]string, len(l.PausedBy))
		for i, r := range l.PausedBy {
			by[i] = "the " + string(r)
		}
		return "it is paused by " + strings.Join(by, " and ")
	}
	return ""
}

// Sides returns the end with this session ID and the other one.
func (l Link) Sides(session string) (self, peer Party, ok bool) {
	switch {
	case session == "":
	case session == l.Designer.ID:
		return l.Designer, l.Implementer, true
	case session == l.Implementer.ID:
		return l.Implementer, l.Designer, true
	}
	return Party{}, Party{}, false
}

// admits reports whether by is the user, who has no session ID, or one of the
// two ends.
func (e LinkEnds) admits(by Party) bool {
	if by.Role == RoleUser {
		return by.ID == ""
	}
	return by.ID != "" && (by.ID == e.Designer.ID && by.Role == RoleDesigner ||
		by.ID == e.Implementer.ID && by.Role == RoleImplementer)
}

func (l Link) notAdmitted() error {
	return fmt.Errorf("%w: link %s: only the user and its two sessions can change it", ErrRefused, l.ID)
}

// heldAgainst reports whether the link waits for someone other than the session
// with this role: another role paused it, or the user has to confirm it.
func (l Link) heldAgainst(role Role) bool {
	return l.Unsure || slices.ContainsFunc(l.PausedBy, func(r Role) bool { return r != role })
}

// closeRefused is the error for a session that would end a held link: it could
// make a new one then, and the hold would be gone.
func (l Link) closeRefused() error {
	why := l.Reason(l.Server)
	if why == "" { // held only because another server is running
		why = "it is suspended until the user confirms it"
	}
	return fmt.Errorf("%w: link %s: %s, so only the user can close it now, with \"claude-dashboard handoff link close %s\" in a terminal outside tmux",
		ErrRefused, l.ID, why, l.ID)
}

// errNoChange stops an Append that would change nothing.
var errNoChange = errors.New("no change")

// errEndsChanged stops a pause that names ends from before a confirmation.
var errEndsChanged = errors.New("the ends of the link have changed")

// apply makes the change of one record, or says why it is not allowed. changeLink
// and the fold share it, so a record that the rules refuse has no effect even
// if it is in the log.
func (l *Link) apply(d Draft) error {
	// The damaged record may have been a confirmation, which changes the IDs of
	// the sessions. CloseLink tested who closed the link, so its record counts.
	unknown := d.Kind == KindLinkClose && l.doubtful && d.From.Role != RoleUser
	if !unknown && !l.admits(d.From) {
		return l.notAdmitted()
	}
	if l.Closed {
		if d.Kind == KindLinkClose {
			return errNoChange
		}
		return fmt.Errorf("%w: link %s is closed", ErrConflict, l.ID)
	}
	at := slices.Index(l.PausedBy, d.From.Role)
	switch d.Kind {
	case KindLinkClose:
		// After damage it is not known whether the link was held at this point: a
		// resume may be what is missing. CloseLink refused the close then if it
		// was, so a recorded one counts, and damage never opens a closed link.
		if d.From.Role != RoleUser && !l.doubtful && l.heldAgainst(d.From.Role) {
			return l.closeRefused()
		}
		l.Closed = true
	case KindLinkPause:
		if at >= 0 {
			return errNoChange
		}
		l.PausedBy = append(slices.Clone(l.PausedBy), d.From.Role)
	case KindLinkResume:
		switch {
		case len(l.PausedBy) == 0:
			return errNoChange
		case d.From.Role == RoleUser:
			l.PausedBy = nil
		case at < 0:
			return fmt.Errorf("%w: link %s was not paused by the %s: only who paused it, or the user, can resume it", ErrRefused, l.ID, d.From.Role)
		default:
			l.PausedBy = slices.Delete(slices.Clone(l.PausedBy), at, at+1)
		}
	case KindLinkConfirm:
		if d.From.Role != RoleUser {
			return fmt.Errorf("%w: link %s: only the user can confirm it", ErrRefused, l.ID)
		}
		ends, err := decodeEnds(d.Data)
		if err != nil {
			return err
		}
		l.LinkEnds, l.Unsure = ends, false
	}
	return nil
}

// replay is apply for a record that is in the log. After damage a pause tells
// which ends the link had: that may be all that is left of a confirmation or of
// the start.
func (l *Link) replay(d Draft) error {
	if d.Kind == KindLinkPause && l.doubtful {
		if ends, err := decodeEnds(d.Data); err == nil {
			l.LinkEnds = ends
		}
	}
	return l.apply(d)
}

func decodeEnds(data json.RawMessage) (LinkEnds, error) {
	var ends LinkEnds
	if json.Unmarshal(data, &ends) != nil {
		return ends, fmt.Errorf("%w: link data", ErrInvalid)
	}
	return ends, ends.validate()
}

// startLink returns the link that a record of kind KindLink starts.
func startLink(r Record) (Link, error) {
	ends, err := decodeEnds(r.Data)
	if err == nil && (r.Link != r.ID || !ends.admits(r.From)) {
		err = fmt.Errorf("%w: link %s", ErrInvalid, r.ID)
	}
	return Link{ID: r.ID, Time: r.Time, LinkEnds: ends}, err
}

// Links returns all links, oldest first.
func (s *State) Links() []Link {
	var out []Link
	at := map[string]int{}
	rest := s.Damaged
	// A damaged record of a task or its messages says nothing about the link.
	addDamaged := func(before uint64) {
		for ; len(rest) > 0 && rest[0].Seq < before; rest = rest[1:] {
			if i, ok := at[rest[0].Link]; ok && rest[0].Task == "" {
				out[i].Unsure, out[i].doubtful = true, true
			}
		}
	}
	for _, r := range s.Records {
		addDamaged(r.Seq)
		switch r.Kind {
		case KindLink:
			if l, err := startLink(r); err == nil {
				at[l.ID] = len(out)
				out = append(out, l)
			}
		case KindLinkConfirm, KindLinkPause, KindLinkResume, KindLinkClose:
			if i, ok := at[r.Link]; ok {
				_ = out[i].replay(r.Draft) // a refused record changes nothing
			}
		}
	}
	addDamaged(1 << 63)
	return out
}

// Link returns the link with this ID.
func (s *State) Link(id string) (Link, error) {
	if err := checkID("link", id); err != nil {
		return Link{}, err
	}
	for _, l := range s.Links() {
		if l.ID == id {
			return l, nil
		}
	}
	for _, d := range s.Damaged {
		if d.ID == id && d.Link == id {
			return Link{}, fmt.Errorf("%w: link %s", ErrDamaged, id)
		}
	}
	return Link{}, fmt.Errorf("%w: link %s", ErrNotFound, id)
}

// CheckLink returns the check for Append of a record that the session from sends
// to the session to over a link: the link exists, is active on this tmux server
// and joins exactly these two in these roles. The server is looked up before,
// since the check runs under the lock.
//
// Every record that a session sends needs it. What the user does to a task
// (cancel, interrupt, assign) and read marks do not: they must work on a link
// that delivers nothing.
func CheckLink(id, server string, from, to Party) func(*State) error {
	return func(st *State) error {
		l, err := st.Link(id)
		if err != nil {
			return err
		}
		self, peer, ok := l.Sides(from.ID)
		if !ok || self.Role != from.Role || peer.ID != to.ID || peer.Role != to.Role {
			return fmt.Errorf("%w: link %s does not join these two sessions", ErrRefused, id)
		}
		if why := l.Reason(server); why != "" {
			return fmt.Errorf("%w: link %s delivers nothing: %s", ErrRefused, id, why)
		}
		return nil
	}
}

// CreateLink links two sessions. An open link between the same two is returned
// as it is, in whatever state: made is false then.
func (s *Store) CreateLink(by Party, ends LinkEnds) (l Link, made bool, err error) {
	if err := ends.validate(); err != nil {
		return Link{}, false, err
	}
	if !ends.admits(by) {
		return Link{}, false, fmt.Errorf("%w: only the user and the two sessions themselves can link them", ErrRefused)
	}
	data, err := encode(ends)
	if err != nil {
		return Link{}, false, err
	}
	r, err := s.Append(Draft{Kind: KindLink, Link: Self, From: by, Data: data}, func(st *State) error {
		if old, ok := st.joined(ends, ""); ok {
			l = old
			return errNoChange
		}
		return st.CheckNewLink(by, ends)
	})
	if errors.Is(err, errNoChange) {
		return l, false, nil
	}
	if err != nil {
		return Link{}, false, err
	}
	l, err = startLink(r)
	return l, true, err
}

// CheckNewLink refuses a session that would make a new link in the place of one
// that is held: suspended, or paused by someone else. Only the user may decide
// that. It counts as the same link when both ends have the ID or the name of an
// end of the held one, in either role, so neither a session that was made again
// nor swapped roles are a way around it. Asking for the held link itself is fine,
// since it is returned as it is. CreateLink applies this too; before it, the IDs
// in ends may be empty.
func (s *State) CheckNewLink(by Party, ends LinkEnds) error {
	if _, ok := s.joined(ends, ""); ok || by.Role == RoleUser {
		return nil
	}
	for _, l := range s.Links() {
		self, _, _ := l.Sides(by.ID) // no role if it is not one of the ends
		if l.Closed || l.State(ends.Server) != LinkSuspended && !l.heldAgainst(self.Role) {
			continue
		}
		if l.sameTwo(ends) {
			return fmt.Errorf("%w: link %s between %s and %s waits for the user or the other session: %s", ErrRefused, l.ID,
				l.Designer.Name, l.Implementer.Name, l.Reason(ends.Server))
		}
	}
	for _, l := range s.lostPauses() {
		if self, _, _ := l.Sides(by.ID); l.heldAgainst(self.Role) && l.sameTwo(ends) {
			who := "only the user"
			if len(l.PausedBy) == 1 && l.PausedBy[0] != RoleUser {
				who = "only the session that paused it or the user"
			}
			return fmt.Errorf("%w: link %s between %s and %s cannot be used, since its first record is damaged, but %s: %s can link these sessions again; the user does it with \"claude-dashboard handoff link create\" in a terminal outside tmux",
				ErrRefused, l.ID, l.Designer.Name, l.Implementer.Name, l.Reason(l.Server), who)
		}
	}
	return nil
}

// sameTwo reports whether each end has the ID or the name of an end of the other
// link, in either role.
func (e LinkEnds) sameTwo(other LinkEnds) bool {
	same := func(a, b Party) bool { return a.ID != "" && a.ID == b.ID || a.Name == b.Name }
	return same(e.Designer, other.Designer) && same(e.Implementer, other.Implementer) ||
		same(e.Designer, other.Implementer) && same(e.Implementer, other.Designer)
}

// lostPauses returns the links that were paused when their first record was
// damaged, as far as the other records tell. One is left out when the same two
// were linked after its last change: CheckNewLink let only the user do that, or
// the session whose pause it was.
func (s *State) lostPauses() []Link {
	var out []Link
	for _, d := range s.Damaged {
		if d.ID == "" || d.ID != d.Link {
			continue
		}
		l, settled := Link{ID: d.ID, doubtful: true}, false
		for _, r := range s.Records {
			switch r.Kind {
			case KindLink:
				if other, err := startLink(r); err == nil && l.sameTwo(other.LinkEnds) {
					settled = true
				}
			case KindLinkConfirm, KindLinkPause, KindLinkResume, KindLinkClose:
				if r.Link == l.ID && l.replay(r.Draft) == nil {
					settled = false
				}
			}
		}
		if !l.Closed && len(l.PausedBy) > 0 && l.Designer.ID != "" && !settled {
			out = append(out, l)
		}
	}
	return out
}

// joined returns the open link between the same two sessions, other than the link
// except.
func (s *State) joined(ends LinkEnds, except string) (Link, bool) {
	for _, l := range s.Links() {
		if !l.Closed && l.ID != except && l.Designer.ID == ends.Designer.ID && l.Implementer.ID == ends.Implementer.ID {
			return l, true
		}
	}
	return Link{}, false
}

// ConfirmLink puts a suspended link to use again with the sessions in ends. A
// link that is not suspended there is returned as it is. A pause stays.
func (s *Store) ConfirmLink(id string, by Party, ends LinkEnds) (Link, error) {
	if err := ends.validate(); err != nil {
		return Link{}, err
	}
	data, err := encode(ends)
	if err != nil {
		return Link{}, err
	}
	return s.changeLink(Draft{Kind: KindLinkConfirm, Link: id, From: by, Data: data}, func(st *State, l Link) error {
		if l.State(ends.Server) != LinkSuspended && !l.Closed {
			return errNoChange
		}
		if other, ok := st.joined(ends, id); ok {
			return fmt.Errorf("%w: link %s already joins these sessions", ErrConflict, other.ID)
		}
		return nil
	})
}

// PauseLink stops new deliveries until whoever paused the link resumes it. The
// record names both ends, so that the pause still holds against them when the
// first record of the link or a confirmation is damaged.
func (s *Store) PauseLink(id string, by Party) (Link, error) {
	for {
		st, err := s.State()
		if err != nil {
			return Link{}, err
		}
		read, err := st.Link(id)
		if err != nil {
			return Link{}, err
		}
		data, err := encode(read.LinkEnds)
		if err != nil {
			return Link{}, err
		}
		l, err := s.changeLink(Draft{Kind: KindLinkPause, Link: id, From: by, Data: data}, func(_ *State, l Link) error {
			if l.LinkEnds != read.LinkEnds {
				return errEndsChanged
			}
			return nil
		})
		if !errors.Is(err, errEndsChanged) {
			return l, err
		}
	}
}

// ResumeLink takes back the sender's own pause; the user takes back all. It adds
// nothing but its own record: what was refused during the pause is not stored.
func (s *Store) ResumeLink(id string, by Party) (Link, error) {
	return s.changeLink(Draft{Kind: KindLinkResume, Link: id, From: by}, nil)
}

// CloseLink ends a link for good. Its records stay readable. A session cannot
// close a link that another role paused or that is suspended on this server.
func (s *Store) CloseLink(id, server string, by Party) (Link, error) {
	return s.changeLink(Draft{Kind: KindLinkClose, Link: id, From: by}, func(_ *State, l Link) error {
		// The fold cannot test all of this: a damaged record may have changed what
		// it sees, and which server is running is not in the log.
		if by.Role != RoleUser && (l.heldAgainst(by.Role) || l.State(server) == LinkSuspended) {
			return l.closeRefused()
		}
		return nil
	})
}

// changeLink adds a record that changes a link and returns the link after it. A
// change that is already made adds nothing. No request key is used: the same
// pause is a new one after a resume.
func (s *Store) changeLink(d Draft, check func(*State, Link) error) (Link, error) {
	var l Link
	_, err := s.Append(d, func(st *State) error {
		var err error
		if l, err = st.Link(d.Link); err != nil {
			return err
		}
		after := l
		if !l.admits(d.From) { // apply lets some pass that are in the log already
			return l.notAdmitted()
		}
		if err := after.apply(d); err != nil {
			return err
		}
		if check != nil {
			if err := check(st, l); err != nil {
				return err
			}
		}
		l = after
		return nil
	})
	if err != nil && !errors.Is(err, errNoChange) {
		return Link{}, err
	}
	return l, nil
}
