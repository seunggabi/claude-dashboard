package handoff

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// makeOld makes the files of a log older than the time in which a change could go unseen.
func makeOld(t *testing.T, s *Store) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	for _, name := range dirNames(t, s.path("log")) {
		if err := os.Chtimes(s.path("log", name), old, old); err != nil {
			t.Fatal(err)
		}
	}
}

// A read that was started before the log changed says nothing about it now.
func TestLateReadOfAnOlderLogIsDropped(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, message("old"))
	makeOld(t, s)
	late := reading{logPrint(s.dir, time.Now()), make(chan stateResult, 1)}
	late.result <- stateResult{state: mustState(t, s)}
	mustAppend(t, s, message("new"))
	makeOld(t, s)
	r := &Reader{Root: s.root, Wait: 5 * time.Second, running: map[string]reading{s.ProjectID(): late}}
	if got := r.Read([]string{s.ProjectPath()}); len(got) != 1 || got[0].Err != nil || len(got[0].State.Records) != 2 {
		t.Errorf("read %+v, want both records", got)
	}
}

// A locked log ends the look in time, and the next one goes on with the same read.
func TestReadOfALockedLog(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, message("one"))
	lock, err := os.OpenFile(s.path("lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	r := &Reader{Root: s.root, Wait: 50 * time.Millisecond}
	for range 2 {
		if got := r.Read([]string{s.ProjectPath()}); len(got) != 1 || !errors.Is(got[0].Err, ErrBusy) {
			t.Errorf("read %+v, want ErrBusy", got)
		}
		if len(r.running) != 1 {
			t.Errorf("%d reads are waiting, want 1", len(r.running))
		}
	}
	lock.Close()
	r.Wait = 5 * time.Second
	if got := r.Read([]string{s.ProjectPath()}); len(got) != 1 || got[0].Err != nil || len(r.running) != 0 {
		t.Errorf("read %+v with %d waiting", got, len(r.running))
	}
}

func TestAllOff(t *testing.T) {
	s := newStore(t)
	if allOff(s.root) {
		t.Error("off while a project is on")
	}
	if err := errors.Join(s.Disable(), os.Mkdir(filepath.Join(s.root, "unfinished"), 0o700)); err != nil {
		t.Fatal(err)
	}
	if !allOff(s.root) || !allOff(s.root+"-missing") {
		t.Error("not off")
	}
	for _, text := range []string{"{", `{"v":99,"enabled":false}`} {
		if err := os.WriteFile(s.path("project.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if allOff(s.root) {
			t.Errorf("%s was taken for off", text)
		}
	}
}
