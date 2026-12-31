package handoff

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

const testServerID = "100-1700000000"

func testEnds() LinkEnds {
	return LinkEnds{Server: testServerID, Designer: designer, Implementer: implementer}
}

func mustLink(t *testing.T, s *Store) Link {
	t.Helper()
	l, made, err := s.CreateLink(user, testEnds())
	if err != nil || !made {
		t.Fatalf("CreateLink: made %v, %v", made, err)
	}
	return l
}

// closeHere is CloseLink on the server of testEnds.
func closeHere(s *Store) func(string, Party) (Link, error) {
	return func(id string, by Party) (Link, error) { return s.CloseLink(id, testServerID, by) }
}

func linkNow(t *testing.T, s *Store, id string) Link {
	t.Helper()
	l, err := mustState(t, s).Link(id)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// sendOver is a delivery as a later command makes it.
func sendOver(s *Store, l Link, server string, from, to Party) error {
	_, err := s.Append(Draft{Kind: KindMessage, Link: l.ID, From: from, To: to, Body: "x"}, CheckLink(l.ID, server, from, to))
	return err
}

func TestSameLinkIsMadeOnce(t *testing.T) {
	s := newStore(t)
	ids := make([]string, 8)
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			by := []Party{user, designer, implementer}[i%3]
			l, _, err := s.CreateLink(by, testEnds())
			if err != nil {
				t.Error(err)
			}
			ids[i] = l.ID
		}()
	}
	wg.Wait()
	st := mustState(t, s)
	if len(st.Records) != 1 || len(slices.Compact(ids)) != 1 || ids[0] != st.Records[0].ID {
		t.Fatalf("%d records, IDs %q", len(st.Records), ids)
	}

	// A paused link is returned as it is; a closed one is not used again.
	if _, err := s.PauseLink(ids[0], user); err != nil {
		t.Fatal(err)
	}
	if l, made, err := s.CreateLink(user, testEnds()); err != nil || made || l.State(testServerID) != LinkPaused {
		t.Errorf("paused: %+v, made %v, %v", l, made, err)
	}
	if _, err := s.CloseLink(ids[0], testServerID, user); err != nil {
		t.Fatal(err)
	}
	if l, made, err := s.CreateLink(user, testEnds()); err != nil || !made || l.ID == ids[0] {
		t.Errorf("after close: %+v, made %v, %v", l, made, err)
	}
}

func TestLinkNeedsTwoRoles(t *testing.T) {
	s := newStore(t)
	for name, edit := range map[string]func(*LinkEnds){
		"self":      func(e *LinkEnds) { e.Implementer.ID = e.Designer.ID },
		"swapped":   func(e *LinkEnds) { e.Designer, e.Implementer = e.Implementer, e.Designer },
		"no ID":     func(e *LinkEnds) { e.Designer.ID = "" },
		"no server": func(e *LinkEnds) { e.Server = "" },
	} {
		e := testEnds()
		edit(&e)
		if _, _, err := s.CreateLink(user, e); err == nil {
			t.Errorf("%s: linked", name)
		}
	}
	stranger := Party{ID: NewID(), Role: RoleDesigner}
	if _, _, err := s.CreateLink(stranger, testEnds()); !errors.Is(err, ErrRefused) {
		t.Errorf("stranger: %v", err)
	}
	if n := len(mustState(t, s).Records); n != 0 {
		t.Errorf("%d records", n)
	}
}

func TestOnlyAnActiveLinkDelivers(t *testing.T) {
	s := newStore(t)
	l := mustLink(t, s)
	if err := sendOver(s, l, testServerID, designer, implementer); err != nil {
		t.Fatal(err)
	}
	if err := sendOver(s, l, testServerID, implementer, designer); err != nil {
		t.Fatal(err)
	}
	stranger := Party{ID: NewID(), Role: RoleImplementer}
	for name, p := range map[string][2]Party{
		"to a stranger":     {designer, stranger},
		"from a stranger":   {stranger, implementer},
		"to itself":         {designer, designer},
		"in the wrong role": {{ID: designer.ID, Role: RoleImplementer}, implementer},
		"from the user":     {user, implementer},
	} {
		if err := sendOver(s, l, testServerID, p[0], p[1]); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := sendOver(s, Link{ID: NewID()}, testServerID, designer, implementer); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown link: %v", err)
	}
	for _, other := range []string{"", "200-1700000001"} {
		if err := sendOver(s, l, other, designer, implementer); !errors.Is(err, ErrRefused) {
			t.Errorf("testServerID %q: %v", other, err)
		}
	}
	for _, stop := range []struct {
		name string
		do   func(string, Party) (Link, error)
	}{{"pause", s.PauseLink}, {"close", closeHere(s)}} {
		name := stop.name
		if _, err := stop.do(l.ID, implementer); err != nil {
			t.Fatal(err)
		}
		before := len(mustState(t, s).Records)
		if err := sendOver(s, l, testServerID, designer, implementer); !errors.Is(err, ErrRefused) {
			t.Errorf("after %s: %v", name, err)
		}
		if n := len(mustState(t, s).Records); n != before {
			t.Errorf("after %s: %d records, was %d", name, n, before)
		}
	}
	// What was delivered before stays readable.
	page, err := s.List(Query{Link: l.ID, Kind: KindMessage})
	if err != nil || len(page.Records) != 2 {
		t.Errorf("history: %+v, %v", page, err)
	}
}

func TestPauseBelongsToWhoMadeIt(t *testing.T) {
	s := newStore(t)
	l := mustLink(t, s)
	do := func(f func(string, Party) (Link, error), by Party, want LinkState) {
		t.Helper()
		got, err := f(l.ID, by)
		if err != nil || got.State(testServerID) != want || linkNow(t, s, l.ID).State(testServerID) != want {
			t.Fatalf("got %+v, %v; want %s", got, err, want)
		}
	}
	refused := func(by Party) {
		t.Helper()
		if _, err := s.ResumeLink(l.ID, by); !errors.Is(err, ErrRefused) {
			t.Fatalf("resume by %s: %v", by.Role, err)
		}
	}
	do(s.PauseLink, designer, LinkPaused)
	refused(implementer)
	do(s.PauseLink, user, LinkPaused)
	do(s.ResumeLink, designer, LinkPaused) // the user's pause stays
	refused(designer)
	do(s.ResumeLink, user, LinkActive)

	do(s.PauseLink, designer, LinkPaused)
	do(s.PauseLink, implementer, LinkPaused)
	do(s.ResumeLink, user, LinkActive) // the user ends every pause

	before := len(mustState(t, s).Records)
	do(s.ResumeLink, designer, LinkActive)
	if n := len(mustState(t, s).Records); n != before {
		t.Errorf("resuming an active link wrote a record")
	}
	do(s.PauseLink, user, LinkPaused)
	do(s.PauseLink, user, LinkPaused)
	do(s.ResumeLink, user, LinkActive)
	if n := len(mustState(t, s).Records); n != before+2 {
		t.Errorf("%d new records, want one pause and one resume", n-before)
	}

	stranger := Party{ID: NewID(), Role: RoleDesigner}
	for _, f := range []func(string, Party) (Link, error){s.PauseLink, s.ResumeLink, closeHere(s)} {
		if _, err := f(l.ID, stranger); !errors.Is(err, ErrRefused) {
			t.Errorf("stranger: %v", err)
		}
	}
	do(closeHere(s), implementer, LinkClosed)
	do(closeHere(s), designer, LinkClosed)
	if _, err := s.ResumeLink(l.ID, user); !errors.Is(err, ErrConflict) {
		t.Errorf("resume of a closed link: %v", err)
	}
}

func TestConfirmLink(t *testing.T) {
	s := newStore(t)
	l := mustLink(t, s)
	if _, err := s.PauseLink(l.ID, user); err != nil {
		t.Fatal(err)
	}
	next := LinkEnds{Server: "200-1700000001", Designer: designer, Implementer: implementer}
	next.Designer.ID, next.Implementer.ID = NewID(), NewID()
	if got := linkNow(t, s, l.ID).State(next.Server); got != LinkSuspended {
		t.Fatalf("on another testServerID: %s", got)
	}
	if _, err := s.ConfirmLink(l.ID, designer, next); !errors.Is(err, ErrRefused) {
		t.Errorf("confirmed by a session: %v", err)
	}
	got, err := s.ConfirmLink(l.ID, user, next)
	if err != nil || got.ID != l.ID || !got.Time.Equal(l.Time) || got.LinkEnds != next || got.State(next.Server) != LinkPaused {
		t.Fatalf("confirm: %+v, %v", got, err)
	}
	before := len(mustState(t, s).Records)
	if _, err := s.ConfirmLink(l.ID, user, next); err != nil || len(mustState(t, s).Records) != before {
		t.Errorf("second confirm: %v", err)
	}
	if got, err = s.ResumeLink(l.ID, user); err != nil {
		t.Fatal(err)
	}
	if err := sendOver(s, got, next.Server, designer, implementer); !errors.Is(err, ErrRefused) {
		t.Errorf("the earlier sessions still deliver: %v", err)
	}
	if err := sendOver(s, got, next.Server, next.Designer, next.Implementer); err != nil {
		t.Error(err)
	}

	// After a restart a session cannot link the same names past the user.
	again := LinkEnds{Server: "300-1700000002", Designer: next.Designer, Implementer: next.Implementer}
	again.Designer.ID, again.Implementer.ID = NewID(), NewID()
	if _, _, err := s.CreateLink(again.Designer, again); !errors.Is(err, ErrRefused) {
		t.Errorf("session made a link past a suspended one: %v", err)
	}

	// Two open links must not join the same pair.
	old := mustLink(t, s)
	if _, err := s.ConfirmLink(old.ID, user, next); !errors.Is(err, ErrConflict) {
		t.Errorf("second link for the pair: %v", err)
	}
	if _, err := s.CloseLink(old.ID, testServerID, user); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ConfirmLink(old.ID, user, next); !errors.Is(err, ErrConflict) {
		t.Errorf("confirm of a closed link: %v", err)
	}
}

// A confirmed link does not move a task: the user assigns the new sessions.
func TestTaskMovesOnlyByAssignment(t *testing.T) {
	s := newStore(t)
	l := mustLink(t, s)
	task := mustAppend(t, s, Draft{Kind: "task", Link: l.ID, Task: Self, State: StateSent, From: designer, To: implementer}).ID
	accept := Draft{Kind: "status", Link: l.ID, Task: task, State: StateAccepted, From: implementer, To: designer}
	mustAppend(t, s, accept)

	next := LinkEnds{Server: "200-1700000001", Designer: designer, Implementer: implementer}
	next.Designer.ID, next.Implementer.ID = NewID(), NewID()
	if _, err := s.ConfirmLink(l.ID, user, next); err != nil {
		t.Fatal(err)
	}
	submit := accept
	submit.State, submit.From, submit.To = StateSubmitted, next.Implementer, next.Designer
	if _, err := s.Append(submit, CheckLink(l.ID, next.Server, submit.From, submit.To)); !errors.Is(err, ErrRefused) {
		t.Fatalf("a new session went on with the task: %v", err)
	}
	mustAppend(t, s, assign(task, l.ID, next.Designer))
	mustAppend(t, s, Draft{Kind: "status", Link: l.ID, Task: task, State: StateInterrupted, From: user})
	mustAppend(t, s, assign(task, l.ID, next.Implementer))
	accept.From, accept.To = next.Implementer, next.Designer
	if _, err := s.Append(accept, CheckLink(l.ID, next.Server, accept.From, accept.To)); err != nil {
		t.Error(err)
	}
}

// A damaged record of a link may have been a pause, so nothing is delivered
// until the user looks at it.
func TestDamagedLinkRecordSuspends(t *testing.T) {
	s := newStore(t)
	l := mustLink(t, s)
	if _, err := s.PauseLink(l.ID, user); err != nil {
		t.Fatal(err)
	}
	records := mustState(t, s).Records
	corrupt(t, s, records[1].ID)
	if got := linkNow(t, s, l.ID); got.State(testServerID) != LinkSuspended || !got.Unsure {
		t.Fatalf("damaged pause: %+v", got)
	}
	if err := sendOver(s, l, testServerID, designer, implementer); !errors.Is(err, ErrRefused) {
		t.Errorf("send: %v", err)
	}
	if got, err := s.ConfirmLink(l.ID, user, testEnds()); err != nil || got.State(testServerID) != LinkActive {
		t.Errorf("confirm: %+v, %v", got, err)
	}
	if err := os.WriteFile(s.path("log", records[0].logName()), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := mustState(t, s).Link(l.ID); !errors.Is(err, ErrDamaged) {
		t.Errorf("damaged start: %v", err)
	}
}

// Records that break the rules have no effect, whoever wrote them.
func TestForgedLinkRecordsAreIgnored(t *testing.T) {
	s := newStore(t)
	l := mustLink(t, s)
	data, err := encode(LinkEnds{Server: "x", Designer: designer, Implementer: implementer})
	if err != nil {
		t.Fatal(err)
	}
	mustAppend(t, s, Draft{Kind: KindLinkConfirm, Link: l.ID, From: designer, Data: data})
	mustAppend(t, s, Draft{Kind: KindLinkConfirm, Link: l.ID, From: user, Data: []byte(`{}`)})
	mustAppend(t, s, Draft{Kind: KindLinkClose, Link: l.ID, From: Party{ID: NewID(), Role: RoleDesigner}})
	claimed := Party{ID: designer.ID, Role: RoleUser} // a session is never the user
	mustAppend(t, s, Draft{Kind: KindLinkClose, Link: l.ID, From: claimed})
	mustAppend(t, s, Draft{Kind: KindLinkConfirm, Link: l.ID, From: claimed, Data: data})
	for _, change := range []func(string, Party) (Link, error){s.PauseLink, s.ResumeLink, closeHere(s)} {
		if _, err := change(l.ID, claimed); !errors.Is(err, ErrRefused) {
			t.Errorf("a session that claims to be the user: %v", err)
		}
	}
	if _, _, err := s.CreateLink(claimed, testEnds()); !errors.Is(err, ErrRefused) {
		t.Errorf("link by a session that claims to be the user: %v", err)
	}
	mustAppend(t, s, Draft{Kind: KindLink, Link: Self, From: user, Data: []byte(`[]`)})
	st := mustState(t, s)
	if links := st.Links(); len(links) != 1 || links[0].State(testServerID) != LinkActive {
		t.Errorf("links = %+v", links)
	}
}

// A session cannot end a hold of someone else by closing the link.
func TestHeldLinkIsClosedByTheUserOnly(t *testing.T) {
	for name, tc := range map[string]struct {
		hold   func(*testing.T, *Store, Link)
		server string // that is running when the link is closed
		by     Party  // who tries to close it
		state  LinkState
	}{
		"paused by the user":        {pausedBy(user), testServerID, implementer, LinkPaused},
		"paused by the designer":    {pausedBy(designer), testServerID, implementer, LinkPaused},
		"paused by the implementer": {pausedBy(implementer), testServerID, designer, LinkPaused},
		"paused by both":            {pausedBy(designer, user), testServerID, designer, LinkPaused},
		"damaged":                   {damagedPause, testServerID, designer, LinkSuspended},
		"other server":              {pausedBy(), "200-1700000001", designer, LinkSuspended},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			l := mustLink(t, s)
			tc.hold(t, s, l)
			before := len(mustState(t, s).Records)
			if _, err := s.CloseLink(l.ID, tc.server, tc.by); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "only the user can close it now") {
				t.Errorf("close: %v", err)
			}
			e := testEnds()
			e.Server = tc.server
			if got, made, err := s.CreateLink(tc.by, e); err != nil || made || got.ID != l.ID || got.State(tc.server) != tc.state {
				t.Errorf("create: %+v, made %v, %v", got, made, err)
			}
			if n := len(mustState(t, s).Records); n != before {
				t.Errorf("%d new records", n-before)
			}
			if name != "damaged" && tc.server == testServerID {
				// A close record that is in the log all the same has no effect.
				mustAppend(t, s, Draft{Kind: KindLinkClose, Link: l.ID, From: tc.by})
				if got := linkNow(t, s, l.ID); got.State(tc.server) != tc.state {
					t.Errorf("a forged close: %+v", got)
				}
			}
			if got, err := s.CloseLink(l.ID, tc.server, user); err != nil || !got.Closed || !linkNow(t, s, l.ID).Closed {
				t.Errorf("close by the user: %+v, %v", got, err)
			}
		})
	}

	s := newStore(t)
	l := mustLink(t, s)
	pausedBy(designer)(t, s, l)
	if got, err := s.CloseLink(l.ID, testServerID, designer); err != nil || !got.Closed || !linkNow(t, s, l.ID).Closed {
		t.Errorf("close after its own pause: %+v, %v", got, err)
	}
}

func pausedBy(parties ...Party) func(*testing.T, *Store, Link) {
	return func(t *testing.T, s *Store, l Link) {
		t.Helper()
		for _, by := range parties {
			if _, err := s.PauseLink(l.ID, by); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func damagedPause(t *testing.T, s *Store, l Link) {
	t.Helper()
	pausedBy(user)(t, s, l)
	corrupt(t, s, mustState(t, s).Records[1].ID)
}

// A second link between the same sessions would be a way around a hold too.
func TestNoSecondLinkBesideAHeldOne(t *testing.T) {
	named := func(p Party, name string) Party { p.Name = name; return p }
	first := LinkEnds{Server: testServerID, Designer: named(designer, "a"), Implementer: named(implementer, "b")}
	again := func(p Party) Party { p.ID = NewID(); return p }
	as := func(p Party, r Role) Party { p.Role = r; return p }
	for name, e := range map[string]LinkEnds{
		"swapped roles":     {Designer: as(first.Implementer, RoleDesigner), Implementer: as(first.Designer, RoleImplementer)},
		"new implementer":   {Designer: first.Designer, Implementer: again(first.Implementer)},
		"renamed, new peer": {Designer: named(first.Designer, "c"), Implementer: again(first.Implementer)},
		"both new":          {Designer: again(first.Designer), Implementer: again(first.Implementer)},
	} {
		e.Server = testServerID
		s := newStore(t)
		l, _, err := s.CreateLink(user, first)
		if err != nil {
			t.Fatal(err)
		}
		pausedBy(user)(t, s, l)
		for _, by := range []Party{e.Designer, e.Implementer} {
			if _, _, err := s.CreateLink(by, e); !errors.Is(err, ErrRefused) {
				t.Errorf("%s by the %s: %v", name, by.Role, err)
			}
		}
		if _, made, err := s.CreateLink(user, e); err != nil || !made {
			t.Errorf("%s by the user: made %v, %v", name, made, err)
		}
	}
	// Another session is not held.
	s := newStore(t)
	l, _, _ := s.CreateLink(user, first)
	pausedBy(user)(t, s, l)
	other := first
	other.Implementer = named(again(first.Implementer), "other")
	if _, made, err := s.CreateLink(first.Designer, other); err != nil || !made {
		t.Errorf("link to another session: made %v, %v", made, err)
	}
}

// Damage that is found later must not open a link that was closed.
func TestDamageDoesNotOpenAClosedLink(t *testing.T) {
	type step = func(*testing.T, *Store, Link) string // returns the record to damage
	note := func(t *testing.T, s *Store, l Link) string {
		return mustAppend(t, s, Draft{Kind: KindMessage, Link: l.ID, From: designer, To: implementer, Body: "x"}).ID
	}
	resumed := func(t *testing.T, s *Store, l Link) string {
		pausedBy(user)(t, s, l)
		if _, err := s.ResumeLink(l.ID, user); err != nil {
			t.Fatal(err)
		}
		records := mustState(t, s).Records
		return records[len(records)-1].ID
	}
	for name, before := range map[string]step{
		"message":      note,
		"resume":       resumed,
		"both resumed": func(t *testing.T, s *Store, l Link) string { pausedBy(implementer)(t, s, l); return resumed(t, s, l) },
		"resume before a confirmation": func(t *testing.T, s *Store, l Link) string {
			id := resumed(t, s, l)
			corrupt(t, s, note(t, s, l))
			if _, err := s.ConfirmLink(l.ID, user, testEnds()); err != nil {
				t.Fatal(err)
			}
			return id
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			first := mustLink(t, s)
			bad := before(t, s, first)
			if _, err := s.CloseLink(first.ID, testServerID, designer); err != nil {
				t.Fatal(err)
			}
			second := mustLink(t, s)
			corrupt(t, s, bad)
			if got := linkNow(t, s, first.ID); got.State(testServerID) != LinkClosed {
				t.Errorf("the closed link is %s", got.State(testServerID))
			}
			if got, made, err := s.CreateLink(designer, testEnds()); err != nil || made || got.ID != second.ID {
				t.Errorf("create returned %s, made %v, %v; want %s", got.ID, made, err, second.ID)
			}
			if _, err := s.ConfirmLink(first.ID, user, testEnds()); !errors.Is(err, ErrConflict) {
				t.Errorf("confirm of the closed link: %v", err)
			}
		})
	}
}

// Confirming the first of two links must see the second one.
func TestConfirmSeesEveryOtherLink(t *testing.T) {
	s := newStore(t)
	first, second := mustLink(t, s), Link{}
	data, err := encode(testEnds())
	if err != nil {
		t.Fatal(err)
	}
	// No command makes a second one, but the fold accepts it.
	second.ID = mustAppend(t, s, Draft{Kind: KindLink, Link: Self, From: user, Data: data}).ID
	for _, l := range []Link{first, second} {
		corrupt(t, s, mustAppend(t, s, Draft{Kind: KindMessage, Link: l.ID, From: designer, To: implementer, Body: "x"}).ID)
	}
	for _, l := range []Link{first, second} {
		if _, err := s.ConfirmLink(l.ID, user, testEnds()); !errors.Is(err, ErrConflict) {
			t.Errorf("confirmed beside another open link: %v", err)
		}
	}
	if _, err := s.CloseLink(second.ID, testServerID, user); err != nil {
		t.Fatal(err)
	}
	if got, err := s.ConfirmLink(first.ID, user, testEnds()); err != nil || got.State(testServerID) != LinkActive {
		t.Errorf("confirm of the only one: %+v, %v", got, err)
	}
}

// Without the confirmation the log no longer knows the session that closed.
func TestCloseCountsWhenTheConfirmationIsDamaged(t *testing.T) {
	s := newStore(t)
	first := mustLink(t, s)
	now := testEnds()
	now.Server, now.Designer.ID, now.Implementer.ID = "200-1700000001", NewID(), NewID()
	if _, err := s.ConfirmLink(first.ID, user, now); err != nil {
		t.Fatal(err)
	}
	records := mustState(t, s).Records
	if _, err := s.CloseLink(first.ID, now.Server, now.Designer); err != nil {
		t.Fatal(err)
	}
	second, made, err := s.CreateLink(now.Designer, now)
	if err != nil || !made {
		t.Fatalf("made %v, %v", made, err)
	}
	corrupt(t, s, records[1].ID)
	if got := linkNow(t, s, first.ID); got.State(now.Server) != LinkClosed {
		t.Errorf("the closed link is %s", got.State(now.Server))
	}
	if got, made, err := s.CreateLink(now.Implementer, now); err != nil || made || got.ID != second.ID {
		t.Errorf("create returned %s, made %v, %v; want %s", got.ID, made, err, second.ID)
	}

	// Only the log is trusted that far: no other session can close a link now.
	corrupt(t, s, mustAppend(t, s, Draft{Kind: KindMessage, Link: second.ID, From: now.Designer, To: now.Implementer, Body: "x"}).ID)
	if _, err := s.ConfirmLink(second.ID, user, now); err != nil {
		t.Fatal(err)
	}
	stranger := Party{ID: NewID(), Role: RoleDesigner}
	if _, err := s.CloseLink(second.ID, now.Server, stranger); !errors.Is(err, ErrRefused) || linkNow(t, s, second.ID).Closed {
		t.Errorf("close by another session: %v", err)
	}
	mustAppend(t, s, Draft{Kind: KindLinkClose, Link: second.ID, From: Party{ID: now.Designer.ID, Role: RoleUser}})
	if linkNow(t, s, second.ID).Closed {
		t.Error("closed by a session that claims to be the user")
	}
}

// A pause after the damage was confirmed holds like any other.
func TestPauseAfterDamageHolds(t *testing.T) {
	s := newStore(t)
	l := mustLink(t, s)
	damagedPause(t, s, l)
	if _, err := s.ConfirmLink(l.ID, user, testEnds()); err != nil {
		t.Fatal(err)
	}
	pausedBy(user)(t, s, l)
	for _, by := range []Party{designer, implementer} {
		if _, err := s.CloseLink(l.ID, testServerID, by); !errors.Is(err, ErrRefused) {
			t.Errorf("close by the %s: %v", by.Role, err)
		}
		if got, made, err := s.CreateLink(by, testEnds()); err != nil || made || got.ID != l.ID || got.State(testServerID) != LinkPaused {
			t.Errorf("create by the %s: %+v, made %v, %v", by.Role, got, made, err)
		}
	}
}

// Damage to the first record of a paused link does not end the pause.
func TestPauseOutlivesTheFirstRecord(t *testing.T) {
	lost := func(t *testing.T, change func(*testing.T, *Store, Link)) *Store {
		s := newStore(t)
		l := mustLink(t, s)
		change(t, s, l)
		if err := os.Truncate(s.path("log", mustState(t, s).Records[0].logName()), 20); err != nil {
			t.Fatal(err)
		}
		return s
	}
	ok := func(t *testing.T, s *Store, by Party, ends LinkEnds) Link {
		t.Helper()
		l, made, err := s.CreateLink(by, ends)
		if err != nil || !made {
			t.Fatalf("create by the %s: made %v, %v", by.Role, made, err)
		}
		return l
	}
	refused := func(t *testing.T, s *Store, by Party, ends LinkEnds) {
		t.Helper()
		if _, _, err := s.CreateLink(by, ends); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "can link these sessions again") {
			t.Errorf("create by the %s: %v", by.Role, err)
		} else if own := strings.Contains(err.Error(), "the session that paused it"); own != strings.Contains(err.Error(), "paused by the designer:") {
			t.Errorf("wrong way out: %v", err)
		}
	}
	e := testEnds()

	s := lost(t, pausedBy(user))
	refused(t, s, designer, e)
	refused(t, s, implementer, e)
	other := e
	other.Implementer = Party{ID: NewID(), Name: "other", Role: RoleImplementer}
	ok(t, s, designer, other) // a link that has nothing to do with it
	refused(t, s, designer, e)
	l := ok(t, s, user, e)
	if _, err := s.CloseLink(l.ID, testServerID, designer); err != nil {
		t.Fatal(err)
	}
	l = ok(t, s, designer, e) // the user decided

	// That still holds after a restart, for a link that was confirmed and for one
	// that was not.
	again := e
	again.Server, again.Designer.ID, again.Implementer.ID = "200-1700000001", NewID(), NewID()
	if _, err := s.CloseLink(l.ID, testServerID, user); err != nil {
		t.Fatal(err)
	}
	l = ok(t, s, again.Designer, again)
	again.Server, again.Designer.ID, again.Implementer.ID = "300-1700000002", NewID(), NewID()
	if _, err := s.ConfirmLink(l.ID, user, again); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseLink(l.ID, again.Server, again.Implementer); err != nil {
		t.Fatal(err)
	}
	ok(t, s, again.Implementer, again)

	// The user may also decide only after the restart, for sessions with new IDs.
	s = lost(t, pausedBy(user))
	refused(t, s, again.Designer, again)
	l = ok(t, s, user, again)
	if _, err := s.CloseLink(l.ID, again.Server, user); err != nil {
		t.Fatal(err)
	}
	next := again
	next.Server, next.Designer.ID, next.Implementer.ID = "400-1700000003", NewID(), NewID()
	ok(t, s, next.Designer, next)

	// But the user can pause the first link again after that.
	s = lost(t, func(t *testing.T, s *Store, l Link) {
		pausedBy(user)(t, s, l)
		if _, err := s.ResumeLink(l.ID, user); err != nil {
			t.Fatal(err)
		}
		beside := ok(t, s, user, again)
		if _, err := s.CloseLink(beside.ID, again.Server, user); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ConfirmLink(l.ID, user, again); err != nil {
			t.Fatal(err)
		}
		pausedBy(user)(t, s, l)
	})
	refused(t, s, again.Designer, again)

	// A link from before the pause decides nothing.
	s = newStore(t)
	if _, err := s.CloseLink(mustLink(t, s).ID, testServerID, user); err != nil {
		t.Fatal(err)
	}
	l = mustLink(t, s)
	pausedBy(user)(t, s, l)
	if err := os.Truncate(s.path("log", mustState(t, s).Records[2].logName()), 20); err != nil {
		t.Fatal(err)
	}
	refused(t, s, implementer, e)

	s = lost(t, pausedBy(designer))
	refused(t, s, implementer, e)
	ok(t, s, designer, e) // its own pause

	for name, change := range map[string]func(*testing.T, *Store, Link){
		"never paused": func(*testing.T, *Store, Link) {},
		"resumed": func(t *testing.T, s *Store, l Link) {
			pausedBy(designer, user)(t, s, l)
			if _, err := s.ResumeLink(l.ID, user); err != nil {
				t.Fatal(err)
			}
		},
		"closed": func(t *testing.T, s *Store, l Link) {
			pausedBy(user)(t, s, l)
			if _, err := s.CloseLink(l.ID, testServerID, user); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) { ok(t, lost(t, change), implementer, e) })
	}

	// The pause stays with the sessions that the link was confirmed for.
	now := e
	now.Server = "200-1700000001"
	now.Designer = Party{ID: NewID(), Name: "x", Role: RoleDesigner}
	now.Implementer = Party{ID: NewID(), Name: "y", Role: RoleImplementer}
	s = lost(t, func(t *testing.T, s *Store, l Link) {
		pausedBy(user)(t, s, l)
		if _, err := s.ConfirmLink(l.ID, user, now); err != nil {
			t.Fatal(err)
		}
	})
	refused(t, s, now.Designer, now)
	ok(t, s, designer, e)
}

// The confirmation is damaged, but the pause after it names the ends too.
func TestPauseOutlivesTheConfirmation(t *testing.T) {
	now := testEnds()
	now.Server, now.Designer.ID, now.Implementer.ID = "200-1700000001", NewID(), NewID()
	for _, by := range []Party{user, now.Designer} {
		s := newStore(t)
		l := mustLink(t, s)
		if _, err := s.ConfirmLink(l.ID, user, now); err != nil {
			t.Fatal(err)
		}
		pausedBy(by)(t, s, l)
		corrupt(t, s, mustState(t, s).Records[1].ID)

		renamed := now
		renamed.Implementer.Name = "renamed"
		if got, made, err := s.CreateLink(renamed.Implementer, renamed); err != nil || made || got.ID != l.ID || got.State(now.Server) != LinkSuspended {
			t.Errorf("paused by the %s: create returned %+v, made %v, %v", by.Role, got, made, err)
		}
		if got, err := s.ConfirmLink(l.ID, user, now); err != nil || got.State(now.Server) != LinkPaused {
			t.Errorf("paused by the %s: confirmed %+v, %v", by.Role, got, err)
		}
		if got, err := s.ResumeLink(l.ID, by); err != nil || got.State(now.Server) != LinkActive {
			t.Errorf("resumed by the %s: %+v, %v", by.Role, got, err)
		}
	}
}

// A session closed the link rightly; its ID was in the damaged confirmation.
func TestClosedLinkIsNoLostPause(t *testing.T) {
	s := newStore(t)
	l := mustLink(t, s)
	pausedBy(designer)(t, s, l)
	now := testEnds()
	now.Server, now.Designer.ID, now.Implementer.ID = "200-1700000001", NewID(), NewID()
	if _, err := s.ConfirmLink(l.ID, user, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.CloseLink(l.ID, now.Server, now.Designer); err != nil {
		t.Fatal(err)
	}
	records := mustState(t, s).Records
	for _, i := range []int{0, 2} {
		if err := os.Truncate(s.path("log", records[i].logName()), 20); err != nil {
			t.Fatal(err)
		}
	}
	if _, made, err := s.CreateLink(now.Implementer, now); err != nil || !made {
		t.Errorf("made %v, %v", made, err)
	}
}

// A pause never names the ends from before a confirmation that came in between.
func TestPauseAgainstConfirm(t *testing.T) {
	s := newStore(t)
	l := mustLink(t, s)
	done := make(chan error, 1)
	go func() {
		for i := range 40 {
			ends := testEnds()
			ends.Server, ends.Designer.ID, ends.Implementer.ID = fmt.Sprintf("%d-1", 200+i), NewID(), NewID()
			if _, err := s.ConfirmLink(l.ID, user, ends); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for running := true; running; {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			running = false
		default:
		}
		pausedBy(user)(t, s, l)
		if _, err := s.ResumeLink(l.ID, user); err != nil {
			t.Fatal(err)
		}
	}
	var now LinkEnds
	for _, r := range mustState(t, s).Records {
		if r.Kind == KindLinkResume {
			continue
		}
		ends, err := decodeEnds(r.Data)
		if err != nil {
			t.Fatal(err)
		}
		if r.Kind == KindLinkPause && ends != now {
			t.Errorf("pause %d names %+v, the link joins %+v", r.Seq, ends, now)
		}
		now = ends
	}
}

func TestPlaceOfASession(t *testing.T) {
	s := newStore(t)
	link := func(e LinkEnds) error {
		data, err := encode(e)
		if err != nil {
			t.Fatal(err)
		}
		mustAppend(t, s, Draft{Kind: KindLink, Link: Self, From: user, Data: data})
		return e.validate()
	}
	at := func(want Place) {
		t.Helper()
		if got := mustState(t, s).Place(implementer.ID); got != want {
			t.Errorf("got %+v, want %+v", got, want)
		}
	}
	at(Place{})
	e := LinkEnds{Server: "1-1", Designer: designer, Implementer: implementer}
	for _, step := range []struct{ server, session, want string }{{"1-1", "", ""}, {"1-1", "$3", "$3"}, {"1-1", "$4", "$3"}, {"2-2", "$5", "$5"}} {
		e.Server, e.DesignerSession, e.ImplementerSession = step.server, "$1", step.session
		if err := link(e); err != nil {
			t.Error(err)
		}
		at(Place{Server: step.server, Session: step.want})
	}
	e.ImplementerSession = "=impl"
	if err := link(e); !errors.Is(err, ErrInvalid) {
		t.Errorf("err = %v, want ErrInvalid", err)
	}
}

func TestPlaceFromAPause(t *testing.T) {
	s := newStore(t)
	ends := LinkEnds{Server: "1-1", Designer: designer, Implementer: implementer, DesignerSession: "$1", ImplementerSession: "$2"}
	l, _, err := s.CreateLink(user, ends)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.PauseLink(l.ID, user); err != nil {
		t.Fatal(err)
	}
	st := mustState(t, s)
	st.Records = slices.DeleteFunc(st.Records, func(r Record) bool { return r.Kind == KindLink })
	if got := st.Place(implementer.ID); got != (Place{Server: "1-1", Session: "$2"}) {
		t.Errorf("got %+v", got)
	}
}
