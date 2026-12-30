package handoff

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"
)

func TestPagingWhileRecordsArrive(t *testing.T) {
	s := newStore(t)
	for i := range 5 {
		mustAppend(t, s, message(fmt.Sprint(i)))
	}
	var got []string
	var cursor uint64
	for i := 5; ; i++ {
		page, err := s.List(Query{After: cursor, Limit: 2, To: implementer.ID})
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, bodies(page.Records)...)
		cursor = page.Next
		if !page.More {
			break
		}
		if i < 8 { // new ones come in between the pages
			mustAppend(t, s, message(fmt.Sprint(i)))
		}
	}
	if want := []string{"0", "1", "2", "3", "4", "5", "6", "7"}; !slices.Equal(got, want) {
		t.Errorf("paged %q, want %q", got, want)
	}
	page, err := s.List(Query{After: cursor})
	if err != nil || len(page.Records) != 0 || page.Next != cursor || page.More {
		t.Errorf("at the end: %+v, %v", page, err)
	}
	mustAppend(t, s, message("late"))
	if page, _ := s.List(Query{After: cursor}); !slices.Equal(bodies(page.Records), []string{"late"}) {
		t.Errorf("after the end: %+v", page)
	}
}

func TestListFilters(t *testing.T) {
	s := newStore(t)
	task := newTask(t, s, StateAccepted)
	d := message("b")
	d.Link, d.To = linkB, designer
	mustAppend(t, s, d)
	for name, tc := range map[string]struct {
		q    Query
		want int
	}{
		"all":      {Query{}, 3},
		"receiver": {Query{To: implementer.ID}, 1},
		"link":     {Query{Link: linkB}, 1},
		"task":     {Query{Task: task}, 2},
		"kind":     {Query{Kind: KindMessage}, 1},
		"both":     {Query{Task: task, To: designer.ID}, 1},
	} {
		page, err := s.List(tc.q)
		if err != nil || len(page.Records) != tc.want || page.Next != 3 {
			t.Errorf("%s: %d records, next %d, %v; want %d", name, len(page.Records), page.Next, err, tc.want)
		}
	}
}

func TestListDoesNotMarkAsRead(t *testing.T) {
	s := newStore(t)
	a, b := mustAppend(t, s, message("a")), mustAppend(t, s, message("b"))
	unread := func() []string {
		t.Helper()
		if _, err := s.List(Query{To: implementer.ID}); err != nil {
			t.Fatal(err)
		}
		return bodies(mustState(t, s).Unread(implementer.ID))
	}
	files := dirNames(t, s.path("log"))
	for range 2 {
		if got := unread(); !slices.Equal(got, []string{"a", "b"}) {
			t.Errorf("unread = %q", got)
		}
	}
	if !slices.Equal(files, dirNames(t, s.path("log"))) || mustState(t, s).Read(a.ID) {
		t.Error("a listing changed the state")
	}
	for _, who := range []string{designer.ID, "", NewID()} {
		if err := s.Ack(a.ID, who); !errors.Is(err, ErrRefused) {
			t.Errorf("ack by %q: %v", who, err)
		}
	}
	// Also when the mark does not go through Ack.
	forged := Draft{Kind: KindRead, Link: linkA, From: designer, ReplyTo: a.ID}
	if _, err := s.Append(forged, nil); !errors.Is(err, ErrRefused) {
		t.Errorf("forged mark: %v", err)
	}
	for range 2 {
		if err := s.Ack(a.ID, implementer.ID); err != nil {
			t.Fatal(err)
		}
	}
	st := mustState(t, s)
	if !st.Read(a.ID) || st.Read(b.ID) || len(st.Records) != 3 {
		t.Errorf("read a %v, b %v, %d records", st.Read(a.ID), st.Read(b.ID), len(st.Records))
	}
	if got := unread(); !slices.Equal(got, []string{"b"}) {
		t.Errorf("unread = %q", got)
	}
	if got := mustState(t, s).Unread(""); len(got) != 0 {
		t.Errorf("unread of nobody = %q", bodies(got))
	}
	if err := s.Ack(NewID(), implementer.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("ack of nothing: %v", err)
	}
	if _, err := os.Stat(logFile(t, s, a.ID)); err != nil {
		t.Error(err)
	}
}

func TestListReadsOnlyItsPage(t *testing.T) {
	s := newStore(t)
	for i := range 12 {
		mustAppend(t, s, message(fmt.Sprint(i)))
	}
	reads := 0
	s.read = func(path string) ([]byte, error) { reads++; return readPrivate(path) }
	var cursor uint64
	pages := 0
	for more := true; more; pages++ {
		page, err := s.List(Query{After: cursor, Limit: 3})
		if err != nil {
			t.Fatal(err)
		}
		cursor, more = page.Next, page.More
	}
	// Each page but the last reads one record more, to know that it is there.
	if pages != 4 || reads != 12+3 {
		t.Errorf("%d pages with %d reads, want 4 with 15", pages, reads)
	}
}

func TestDamagedFilesFollowTheFilter(t *testing.T) {
	s := newStore(t)
	one, two := newTask(t, s), newTask(t, s)
	d := message("b")
	d.Link = linkB
	other := mustAppend(t, s, d)
	for _, id := range []string{one, two, other.ID} {
		corrupt(t, s, id)
	}
	for name, tc := range map[string]struct {
		q    Query
		want []string
	}{
		"all":      {Query{}, []string{one, two, other.ID}},
		"task":     {Query{Task: two}, []string{two}},
		"link":     {Query{Link: linkB}, []string{other.ID}},
		"receiver": {Query{To: designer.ID}, []string{one, two, other.ID}}, // not known
	} {
		page, err := s.List(tc.q)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range page.Damaged {
			got = append(got, d.ID)
		}
		if !slices.Equal(got, tc.want) || page.Next != 3 {
			t.Errorf("%s: %q, next %d, want %q", name, got, page.Next, tc.want)
		}
	}
}
