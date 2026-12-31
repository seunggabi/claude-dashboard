package handoff

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Every operation, with the syncs it must do, in order. "tmp/*" is the content
// of a new file; a directory stands for the names in it.
var syncCases = []struct {
	name  string
	setup func(*testing.T, *Store)
	run   func(*Store) error
	want  []string
	again []string // when it is repeated
}{
	{
		name:  "Enable",
		run:   (*Store).Enable,
		want:  []string{"../../..", "../..", "..", ".", ".", "tmp/*", "."},
		again: []string{"../../..", "../..", "..", ".", ".", "."},
	},
	{
		name:  "Disable",
		setup: enable,
		run:   (*Store).Disable,
		want:  []string{"tmp/*", "."},
		again: []string{"."},
	},
	{
		name:  "Append",
		setup: enable,
		run: func(s *Store) error {
			d := message("x")
			d.Key = "k"
			_, err := s.Append(d, nil)
			return err
		},
		want:  []string{"tmp/*", "log"},
		again: []string{"log"},
	},
	{
		name: "Append without tmp",
		setup: func(t *testing.T, s *Store) {
			enable(t, s)
			if err := os.Remove(s.path("tmp")); err != nil {
				t.Fatal(err)
			}
		},
		run: func(s *Store) error {
			d := message("x")
			d.Key = "k"
			_, err := s.Append(d, nil)
			return err
		},
		want:  []string{"tmp/*", "log"},
		again: []string{"log"},
	},
	{
		name: "Prune",
		setup: func(t *testing.T, s *Store) {
			enable(t, s)
			mustAppend(t, s, Draft{Kind: KindMessage, From: designer})
		},
		run: func(s *Store) error {
			plan, err := s.PrunePlan(time.Now().Add(time.Hour))
			if err != nil {
				return err
			}
			return s.Prune(plan)
		},
		// seq, the list, the list again before files go, the log, the list gone
		want: []string{"tmp/*", ".", "tmp/*", ".", ".", "log", "."},
	},
}

func enable(t *testing.T, s *Store) {
	t.Helper()
	if err := s.Enable(); err != nil {
		t.Fatal(err)
	}
}

func syncStore(t *testing.T, setup func(*testing.T, *Store)) *Store {
	t.Helper()
	s := openAt(t, filepath.Join(t.TempDir(), "home", "handoff"), t.TempDir())
	if setup != nil {
		setup(t, s)
	}
	return s
}

func syncName(s *Store, f *os.File) string {
	name, _ := filepath.Rel(s.dir, f.Name())
	if strings.HasPrefix(name, "tmp/") {
		return "tmp/*"
	}
	return name
}

func TestSyncOrder(t *testing.T) {
	for _, tc := range syncCases {
		t.Run(tc.name, func(t *testing.T) {
			s := syncStore(t, tc.setup)
			for i, want := range [][]string{tc.want, tc.again} {
				var got []string
				s.sync = func(f *os.File) error {
					got = append(got, syncName(s, f))
					return f.Sync()
				}
				if err := tc.run(s); err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(got, want) {
					t.Errorf("run %d synced %q, want %q", i+1, got, want)
				}
			}
		})
	}
}

// The content is synced before the name appears, the name before Append returns.
func TestAppendSyncsAroundTheRename(t *testing.T) {
	s := newStore(t)
	var visible []int
	s.sync = func(f *os.File) error {
		visible = append(visible, len(dirNames(t, s.path("log"))))
		if info, err := f.Stat(); err != nil || !info.IsDir() && info.Size() == 0 {
			t.Errorf("synced before the content was written: %v", err)
		}
		return f.Sync()
	}
	mustAppend(t, s, message("x"))
	if !slices.Equal(visible, []int{0, 1}) {
		t.Errorf("records in the log at each sync: %v, want [0 1]", visible)
	}
}

// Files of a prune go only after the list of them is on disk, and the list only
// after the files.
func TestPruneSyncsAroundTheRemoval(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, Draft{Kind: KindMessage, From: designer})
	plan := mustPlan(t, s, time.Now().Add(time.Hour))
	var got []string
	s.sync = func(f *os.File) error {
		state := syncName(s, f)
		if len(dirNames(t, s.path("log"))) > 0 {
			state += " files"
		}
		if _, err := os.Lstat(s.path("pruning")); err == nil {
			state += " list"
		}
		got = append(got, state)
		return f.Sync()
	}
	if err := s.Prune(plan); err != nil {
		t.Fatal(err)
	}
	want := []string{"tmp/* files", ". files", "tmp/* files", ". files list", ". files list", "log list", "."}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// Whichever sync fails, the operation reports it, and a retry syncs what the
// first call could not.
func TestFailedSyncIsReportedAndRepeated(t *testing.T) {
	for _, tc := range syncCases {
		t.Run(tc.name, func(t *testing.T) {
			for fail := range tc.want {
				s := syncStore(t, tc.setup)
				dirty := map[string]bool{} // directories whose last sync failed
				n := 0
				s.sync = func(f *os.File) error {
					name := syncName(s, f)
					if n++; n-1 == fail {
						dirty[name] = name != "tmp/*" // that file is thrown away
						return syscall.EIO
					}
					delete(dirty, name)
					return f.Sync()
				}
				if err := tc.run(s); !errors.Is(err, syscall.EIO) {
					t.Errorf("sync %d fails: err = %v, want EIO", fail+1, err)
				}
				if err := tc.run(s); err != nil {
					t.Errorf("retry after sync %d: %v", fail+1, err)
				}
				for name, bad := range dirty {
					// The last step of a prune only removes its list. If that
					// comes back after a crash, it names files that are gone.
					if bad && !(tc.name == "Prune" && fail == len(tc.want)-1) {
						t.Errorf("the retry after sync %d did not sync %s", fail+1, name)
					}
				}
			}
		})
	}
}

// When the last sync fails the record is in its place already. The request is
// repeated: with a key it finds that record, without one it must not store a second.
func TestRepeatedAfterTheLastSyncFailed(t *testing.T) {
	for _, key := range []string{"", "k"} {
		s := newStore(t)
		d := message("x")
		d.Key = key
		s.sync = func(f *os.File) error {
			if syncName(s, f) == "log" {
				return syscall.EIO
			}
			return f.Sync()
		}
		if _, err := s.Append(d, nil); !errors.Is(err, syscall.EIO) {
			t.Errorf("key %q: %v", key, err)
		}
		s.sync = (*os.File).Sync
		if n := len(mustState(t, s).Records); n != len(key) {
			t.Errorf("key %q: %d records after the failure", key, n)
		}
		mustAppend(t, s, d)
		if n := len(mustState(t, s).Records); n != 1 {
			t.Errorf("key %q: %d records", key, n)
		}
	}
}

// Neither stored for sure nor taken back: the error names the record.
func TestRecordThatCannotBeTakenBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Log("running as root: modes stop no removal")
		return
	}
	s := newStore(t)
	s.sync = func(f *os.File) error {
		if syncName(s, f) != "log" {
			return f.Sync()
		}
		if err := os.Chmod(s.path("log"), 0o500); err != nil {
			t.Error(err)
		}
		return syscall.EIO
	}
	_, err := s.Append(message("x"), nil)
	if e := os.Chmod(s.path("log"), 0o700); e != nil {
		t.Fatal(e)
	}
	all := mustState(t, s).Records
	if len(all) != 1 || !errors.Is(err, syscall.EIO) || !strings.Contains(err.Error(), "record "+all[0].ID+" may be stored") {
		t.Errorf("%d records, %v", len(all), err)
	}
}
