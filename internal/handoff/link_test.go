package handoff

import (
	"errors"
	"os"
	"slices"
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
	if _, err := s.CloseLink(ids[0], user); err != nil {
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
	}{{"pause", s.PauseLink}, {"close", s.CloseLink}} {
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
	for _, f := range []func(string, Party) (Link, error){s.PauseLink, s.ResumeLink, s.CloseLink} {
		if _, err := f(l.ID, stranger); !errors.Is(err, ErrRefused) {
			t.Errorf("stranger: %v", err)
		}
	}
	do(s.CloseLink, implementer, LinkClosed)
	do(s.CloseLink, designer, LinkClosed)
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
	if _, err := s.CloseLink(old.ID, user); err != nil {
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
	for _, change := range []func(string, Party) (Link, error){s.PauseLink, s.ResumeLink, s.CloseLink} {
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
