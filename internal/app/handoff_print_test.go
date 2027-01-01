package app

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/seunggabi/agent9s/internal/config"
	"github.com/seunggabi/agent9s/internal/handoff"
	"github.com/seunggabi/agent9s/internal/session"
	"github.com/seunggabi/agent9s/internal/ui"
)

// state is what the loader knows about the log after one more look.
func (o *office) state() *handoff.State {
	o.t.Helper()
	msg := o.loader.load(context.Background(), o.sessions)
	check(o.t, msg.Err)
	if len(msg.Handoff.Notices) > 0 {
		o.t.Fatalf("notices: %q", msg.Handoff.Notices)
	}
	return o.loader.projects[0].State
}

func TestLogIsReadAgainOnlyAfterAChange(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	l := o.link(d, i)
	log := filepath.Join(o.root, o.store.ProjectID(), "log")

	// The clock of the file system may not have moved since: look again.
	if o.state() == o.state() {
		t.Error("the times of new files were trusted")
	}

	age(t, o.root)
	before := o.state()
	if o.state() != before {
		t.Error("an unchanged log was read again")
	}

	// Each one gets the time that all others have.
	for n := range 2 {
		o.message(l, d, i, fmt.Sprint("message ", n))
		age(t, o.root)
		st := o.state()
		if len(st.Records) != len(before.Records)+1 {
			t.Fatalf("%d records are known, want %d", len(st.Records), len(before.Records)+1)
		}
		if msg := o.loader.load(context.Background(), o.sessions); msg.Handoff.Rows["cd-i"].Unread != n+1 {
			t.Errorf("%d unread, want %d", msg.Handoff.Rows["cd-i"].Unread, n+1)
		}
		before = st
	}

	// Sessions may change while the log does not.
	o.live.Sessions = map[string]string{d.ID: "cd-d", i.ID: "renamed"}
	if msg := o.loader.load(context.Background(), o.sessions); msg.Handoff.Rows["renamed"].Unread != 2 {
		t.Error("a new session name is not shown")
	}

	// A record is written to, and one goes away.
	entries, err := os.ReadDir(log)
	check(t, err)
	last := filepath.Join(log, entries[len(entries)-1].Name())
	check(t, os.WriteFile(last, []byte("{"), 0o600))
	age(t, o.root)
	msg := o.loader.load(context.Background(), o.sessions)
	if len(msg.Handoff.Notices) != 1 {
		t.Errorf("notices about a damaged record: %q", msg.Handoff.Notices)
	}
	check(t, os.Remove(last))
	if st := o.state(); len(st.Records) != len(before.Records)-1 {
		t.Errorf("%d records after one went, want %d", len(st.Records), len(before.Records)-1)
	}
}

// The times of files are trusted when they are more than 3 seconds from now.
func TestAgeOfATrustedLog(t *testing.T) {
	o := newOffice(t)
	o.link(o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer))
	for by, trusted := range map[time.Duration]bool{time.Second: false, 4 * time.Second: true, -time.Hour: true} {
		ageBy(t, o.root, by)
		first := o.state()
		if same := o.state() == first; same != trusted {
			t.Errorf("files that are %v old: read once is %v, want %v", by, same, trusted)
		}
	}
}

// Each project comes once, where its first session is. A session outside tmux, without
// a directory or with one that is gone has none.
func TestProjectsComeInTheOrderOfTheSessions(t *testing.T) {
	w := newBenchWorld(t, 3, 100)
	l := w.loader()
	ids := func(sessions []session.Session) (got []string) {
		t.Helper()
		if msg := l.load(context.Background(), sessions); msg.Err != nil {
			t.Fatal(msg.Err)
		}
		for _, p := range l.projects {
			got = append(got, p.ID)
		}
		return got
	}
	var want []string
	for _, s := range w.stores {
		want = append(want, s.ProjectID())
	}
	sessions := slices.Clone(w.sessions)
	slices.SortStableFunc(sessions, func(a, b session.Session) int { return strings.Compare(a.Path, b.Path) })
	byPath := ids(sessions)
	if len(byPath) != 3 || !slices.Equal(slices.Sorted(slices.Values(byPath)), slices.Sorted(slices.Values(want))) {
		t.Fatalf("projects %q, want each of %q once", byPath, want)
	}
	slices.Reverse(sessions)
	back := ids(sessions)
	slices.Reverse(back)
	if !slices.Equal(back, byPath) {
		t.Errorf("sessions the other way round: %q, want %q", back, byPath)
	}
	first := sessions[0]
	outside, none, gone := first, first, first
	outside.Managed, none.Path, gone.Path = false, "", first.Path+"-gone"
	last := sessions[len(sessions)-1]
	if got := ids([]session.Session{outside, none, gone, last}); !slices.Equal(got, byPath[:1]) {
		t.Errorf("projects %q, want only %q", got, byPath[:1])
	}
}

// Why a file cannot be read may pass without a trace in the directory.
func TestUnreadableFileIsTriedAgain(t *testing.T) {
	o := newOffice(t)
	o.link(o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer))
	t.Chdir(filepath.Join(o.root, o.store.ProjectID(), "log")) // the path of a socket is limited
	socket, err := net.Listen("unix", "000000000099-"+handoff.NewID()+"--.json")
	check(t, err)
	defer socket.Close()
	age(t, o.root)
	look := func() *handoff.State {
		o.loader.load(context.Background(), o.sessions)
		return o.loader.projects[0].State
	}
	first := look()
	if len(first.Damaged) != 1 || first.Damaged[0].Reason != "cannot be read" {
		t.Fatalf("damaged: %+v", first.Damaged)
	}
	if look() == first {
		t.Error("the file was not tried again")
	}
}

// A read that was started before the log changed says nothing about it now.
func TestLateReadOfAnOlderLogIsDropped(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	l := o.link(d, i)
	age(t, o.root)
	id := o.store.ProjectID()
	late := reading{logPrint(filepath.Join(o.root, id), time.Now()), make(chan stateResult, 1)}
	late.result <- stateResult{state: o.state()}
	o.message(l, d, i, "new")
	age(t, o.root)
	o.loader = &handoffLoader{root: o.root, wait: 5 * time.Second, live: o.loader.live, running: map[string]reading{id: late}}
	if st := o.state(); len(st.Records) != 2 {
		t.Errorf("%d records, want 2", len(st.Records))
	}
}

func TestNothingIsLookedUpWhileAllIsOff(t *testing.T) {
	o := newOffice(t)
	o.hire("cd-d", handoff.RoleDesigner)
	if allOff(o.root) {
		t.Error("off while a project is on")
	}
	check(t, o.store.Disable())
	check(t, os.Mkdir(filepath.Join(o.root, "unfinished"), 0o700))
	if !allOff(o.root) || !allOff(o.root+"-missing") {
		t.Error("not off")
	}
	o.loader.live = func(context.Context) (ui.HandoffLive, error) {
		t.Error("tmux was asked")
		return ui.HandoffLive{}, nil
	}
	o.loader.load(context.Background(), o.sessions)
	for _, text := range []string{"{", `{"v":99,"enabled":false}`} {
		check(t, os.WriteFile(filepath.Join(o.root, o.store.ProjectID(), "project.json"), []byte(text), 0o600))
		if allOff(o.root) {
			t.Errorf("%s was taken for off", text)
		}
	}
}

// Each "status" is a new process. It knows only what is noted in the cache.
func TestStatusSkipsALogWithoutNews(t *testing.T) {
	o := newOffice(t)
	d, i := o.hire("cd-d", handoff.RoleDesigner), o.hire("cd-i", handoff.RoleImplementer)
	task := o.task(o.link(d, i), designText)
	dir := t.TempDir()
	step := func(asked bool, want ...string) {
		t.Helper()
		var got []string
		reads := false
		l := &handoffLoader{root: o.root, wait: 5 * time.Second, skip: announcedIn(dir)}
		l.live = func(context.Context) (ui.HandoffLive, error) { reads = true; return o.live, nil }
		l.tell = func(h ui.Handoff) {
			announce(h, config.DefaultConfig(), dir, func(s string) { got = append(got, s) })
		}
		l.load(context.Background(), o.sessions)
		if reads != asked || !slices.Equal(got, want) {
			t.Errorf("read: %v, sent %q; want %v, %q", reads, got, asked, want)
		}
	}
	const question = "cd-i has a question for cd-d"
	step(true)
	step(true) // too new to trust
	age(t, o.root)
	step(true)
	step(false)
	for range 2 {
		o.ask(task, "?")
		age(t, o.root)
		step(true, question)
		step(false)
	}

	// The note of an earlier version has no print.
	check(t, os.WriteFile(filepath.Join(dir, "handoff-"+o.store.ProjectID()), []byte("1"), 0o600))
	step(true, question)
	step(false)
}
