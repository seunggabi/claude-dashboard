package ui

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// Handoff is what the dashboard shows of the collaboration between sessions. It
// is made anew after each look at the mailboxes and never changed. Its texts are
// safe to print.
type Handoff struct {
	Rows    map[string]HandoffRow // by session name; only sessions with an open link
	Notices []string              // why something is missing
}

// HandoffRow is the part of one session.
type HandoffRow struct {
	Role   string // "design", "impl" or "both"
	Unread int    // messages that the session has not read
	Items  []HandoffItem
}

// HandoffItem is one open link of a session.
type HandoffItem struct {
	Link    string
	Role    handoff.Role // what the session itself does
	Partner string       // name of the other session, for the screen
	Session string       // its tmux name now, "" when it has ended
	Trouble string       // "paused", "suspended" or "gone"; "" while the link delivers
	Reason  string       // the same in words
}

// Key tells the items of a session apart, also after the next look.
func (i HandoffItem) Key() string { return i.Link }

// HandoffProject is one mailbox as it was read.
type HandoffProject struct {
	Path  string
	State *handoff.State // the last one that could be read, or nil
	Err   error          // why there is no newer one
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
		links := p.State.Links()
		for instance, name := range live.Sessions {
			if row := newHandoffRow(links, instance, live); len(row.Items) > 0 {
				row.Unread = len(p.State.Unread(instance))
				h.Rows[name] = row
			}
		}
	}
	return h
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

func newHandoffRow(links []handoff.Link, instance string, live HandoffLive) HandoffRow {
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
		row.Items = append(row.Items, item)
	}
	return row
}
