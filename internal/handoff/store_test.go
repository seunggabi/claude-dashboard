package handoff

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test binary starts itself again to get real writer processes.
const helperEnv = "HANDOFF_TEST_HELPER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		if err := helper(mode, os.Args[1:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	// The git configuration of whoever runs the tests must not matter. The code
	// under test drops GIT_*, so only the home directory reaches its git.
	for name, value := range map[string]string{
		"HOME": "/nonexistent", "XDG_CONFIG_HOME": "/nonexistent",
		"GIT_CONFIG_NOSYSTEM": "1", "GIT_CONFIG_GLOBAL": os.DevNull,
	} {
		os.Setenv(name, value)
	}
	os.Exit(m.Run())
}

// pause is how long a helper waits before it asks again. The lock goes to whoever
// asks at the right moment, so processes that ask without a break can keep it from
// the others until they give up.
const pause = 20 * time.Millisecond

func helper(mode string, args []string) error {
	s, err := Open(args[0], args[1])
	if err != nil {
		return err
	}
	switch mode {
	case "send": // args: name, count
		count, _ := strconv.Atoi(args[3])
		fmt.Println("ready")
		bufio.NewReader(os.Stdin).ReadString('\n') // all start together
		for i := range count {
			if _, err := s.Append(message(fmt.Sprintf("%s/%d", args[2], i)), nil); err != nil {
				return err
			}
		}
	case "send-design": // args: version, count; until this process made that many tasks
		count, _ := strconv.Atoi(args[3])
		time.AfterFunc(time.Minute, func() { os.Exit(2) })
		st, err := s.State()
		if err != nil {
			return err
		}
		l := st.Links()[0]
		fmt.Println("ready")
		bufio.NewReader(os.Stdin).ReadString('\n')
		for count > 0 {
			_, made, err := s.SendDesign(args[2], l.ID, l.Server, l.Designer, l.Implementer)
			if err != nil {
				return err
			}
			if made {
				count--
			} else {
				time.Sleep(pause)
			}
		}
	case "cancel-tasks": // args: count; until there are that many tasks and all are cancelled
		count, _ := strconv.Atoi(args[2])
		time.AfterFunc(time.Minute, func() { os.Exit(2) })
		st, err := s.State()
		if err != nil {
			return err
		}
		l := st.Links()[0]
		fmt.Println("ready")
		bufio.NewReader(os.Stdin).ReadString('\n')
		for cancelled := 0; cancelled < count; {
			st, err := s.State()
			if err != nil {
				return err
			}
			cancelled = 0
			for _, t := range st.Tasks() {
				if t.State == StateSent {
					if _, err := s.CancelSent(t.ID, l.Server, l.Designer); err != nil {
						return err
					}
				}
				cancelled++
			}
			time.Sleep(pause)
		}
	case "hang": // stop in the middle of a write
		s.write = func(f *os.File, data []byte) error {
			f.Write(data[:len(data)/2])
			fmt.Println("ready")
			select {}
		}
		go func() { time.Sleep(time.Minute); os.Exit(2) }() // never outlive a failed test for long
		_, err = s.Append(message(args[2]), nil)
	case "hang-prune": // stop after the plan is stored, before the files go
		s.write = func(f *os.File, data []byte) error {
			if err := writeAll(f, data); err != nil || !strings.HasPrefix(string(data), "[") {
				return err
			}
			if err := os.Rename(f.Name(), s.path("pruning")); err != nil {
				return err
			}
			fmt.Println("ready")
			select {}
		}
		go func() { time.Sleep(time.Minute); os.Exit(2) }()
		var plan Plan
		if plan, err = s.PrunePlan(time.Now().Add(time.Hour)); err == nil {
			err = s.Prune(plan)
		}
	}
	return err
}

// process starts a helper and waits until it is ready.
type process struct {
	cmd    *exec.Cmd
	start  func()
	stderr *strings.Builder
}

func startHelper(t *testing.T, mode string, s *Store, args ...string) process {
	t.Helper()
	dir := s.project
	cmd := exec.Command(os.Args[0], append([]string{s.root, dir}, args...)...)
	cmd.Env = append(os.Environ(), helperEnv+"="+mode)
	stderr := &strings.Builder{}
	cmd.Stderr = stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		cmd.Wait()
		t.Fatalf("helper said %q, %v: %s", line, err, stderr)
	}
	return process{cmd, func() { fmt.Fprintln(in) }, stderr}
}

func (p process) kill() {
	p.cmd.Process.Kill()
	p.cmd.Wait()
}

func newStore(t *testing.T) *Store {
	t.Helper()
	s := openAt(t, filepath.Join(t.TempDir(), "home", "handoff"), t.TempDir())
	if err := s.Enable(); err != nil {
		t.Fatal(err)
	}
	return s
}

func openAt(t *testing.T, root, dir string) *Store {
	t.Helper()
	s, err := Open(root, dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustAppend(t *testing.T, s *Store, d Draft) Record {
	t.Helper()
	r, err := s.Append(d, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func mustState(t *testing.T, s *Store) *State {
	t.Helper()
	st, err := s.State()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func bodies(records []Record) []string {
	var out []string
	for _, r := range records {
		out = append(out, r.Body)
	}
	return out
}

// logFile returns the path of a record.
func logFile(t *testing.T, s *Store, id string) string {
	t.Helper()
	names, err := filepath.Glob(s.path("log", "*-"+id+"-*"))
	if err != nil || len(names) != 1 {
		t.Fatalf("files of %s: %v, %v", id, names, err)
	}
	return names[0]
}

func corrupt(t *testing.T, s *Store, id string) {
	t.Helper()
	if err := os.Truncate(logFile(t, s, id), 20); err != nil {
		t.Fatal(err)
	}
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func checkModes(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		want := fs.FileMode(0o600)
		if d.IsDir() {
			want = 0o700
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s has mode %o, want %o", path, info.Mode().Perm(), want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestOffByDefaultWritesNothing(t *testing.T) {
	home := t.TempDir()
	s := openAt(t, filepath.Join(home, ".claude-dashboard", "handoff"), t.TempDir())
	if on, err := s.Enabled(); on || err != nil {
		t.Errorf("Enabled = %v, %v", on, err)
	}
	if _, err := s.Append(message("x"), nil); !errors.Is(err, ErrNotEnabled) {
		t.Errorf("Append: %v", err)
	}
	if page, err := s.List(Query{}); err != nil || len(page.Records) != 0 {
		t.Errorf("List: %+v, %v", page, err)
	}
	if st, err := s.State(); err != nil || len(st.Records) != 0 {
		t.Errorf("State: %+v, %v", st, err)
	}
	plan, err := s.PrunePlan(time.Now())
	if err != nil || s.Prune(plan) != nil {
		t.Errorf("Prune: %+v, %v", plan, err)
	}
	if err := s.Disable(); err != nil {
		t.Errorf("Disable: %v", err)
	}
	if names := dirNames(t, home); len(names) != 0 {
		t.Errorf("created %v", names)
	}
}

func TestEnableAndDisable(t *testing.T) {
	root, dir := filepath.Join(t.TempDir(), "handoff"), t.TempDir()
	s := openAt(t, root, dir)
	other := openAt(t, root, t.TempDir())
	for range 2 {
		if err := s.Enable(); err != nil {
			t.Fatal(err)
		}
	}
	if on, err := openAt(t, root, dir).Enabled(); !on || err != nil {
		t.Errorf("Enabled = %v, %v", on, err)
	}
	if on, err := other.Enabled(); on || err != nil {
		t.Errorf("other project: Enabled = %v, %v", on, err)
	}
	mustAppend(t, s, message("kept"))
	for range 2 {
		if err := s.Disable(); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Append(message("x"), nil); !errors.Is(err, ErrNotEnabled) {
		t.Errorf("Append after Disable: %v", err)
	}
	if err := s.Enable(); err != nil {
		t.Fatal(err)
	}
	if got := bodies(mustState(t, s).Records); !slices.Equal(got, []string{"kept"}) {
		t.Errorf("records = %q", got)
	}
}

func TestModes(t *testing.T) {
	old := syscall.Umask(0) // the umask must not be what makes them private
	defer syscall.Umask(old)
	s := newStore(t)
	mustAppend(t, s, Draft{Kind: KindMessage, From: designer})
	plan, err := s.PrunePlan(time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Prune(plan); err != nil {
		t.Fatal(err)
	}
	mustAppend(t, s, message("x"))
	checkModes(t, s.root)

	// Directories and files that are too open are tightened on the next use.
	filepath.WalkDir(s.root, func(path string, d fs.DirEntry, err error) error {
		if d.IsDir() {
			return os.Chmod(path, 0o755)
		}
		return os.Chmod(path, 0o644)
	})
	mustAppend(t, s, message("y"))
	checkModes(t, s.root)
}

func TestManyProcessesSendAtOnce(t *testing.T) {
	const senders, each = 16, 10
	s := newStore(t)
	var procs []process
	for i := range senders {
		procs = append(procs, startHelper(t, "send", s, fmt.Sprint(i), fmt.Sprint(each)))
	}
	for _, p := range procs {
		p.start()
	}
	// A reader pages through the log while they write.
	done := make(chan error, 1)
	go func() {
		var err error
		for _, p := range procs {
			if e := p.cmd.Wait(); e != nil {
				err = fmt.Errorf("%w: %s", e, p.stderr)
			}
		}
		done <- err
	}()
	var paged []Record
	var cursor uint64
	for running := true; running; {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			running = false
		default:
		}
		for more := true; more; {
			page, err := s.List(Query{After: cursor, Limit: 7})
			if err != nil {
				t.Fatal(err)
			}
			if len(page.Damaged) > 0 {
				t.Fatalf("damaged: %+v", page.Damaged)
			}
			paged = append(paged, page.Records...)
			cursor, more = page.Next, page.More
		}
	}
	next := map[string]int{}
	for i, r := range paged {
		if r.Seq != uint64(i+1) {
			t.Fatalf("record %d has sequence %d", i, r.Seq)
		}
		sender, n, _ := strings.Cut(r.Body, "/")
		if n != fmt.Sprint(next[sender]) {
			t.Errorf("sender %s: message %s, want %d", sender, n, next[sender])
		}
		next[sender]++
	}
	if len(paged) != senders*each {
		t.Errorf("paged %d records, want %d", len(paged), senders*each)
	}
}

// A reader must not answer while a writer holds a sequence that is not in the
// log yet, and a second writer must not pass it.
func TestReaderWaitsForWriter(t *testing.T) {
	s := newStore(t)
	inWrite, release := make(chan struct{}), make(chan struct{})
	slow := *s
	slow.write = func(f *os.File, data []byte) error {
		close(inWrite)
		<-release
		return writeAll(f, data)
	}
	results := make(chan error, 2)
	go func() { _, err := slow.Append(message("first"), nil); results <- err }()
	<-inWrite
	go func() { _, err := s.Append(message("second"), nil); results <- err }()
	listed := make(chan Page, 1)
	go func() { page, _ := s.List(Query{}); listed <- page; close(listed) }()
	select {
	case page := <-listed:
		t.Errorf("listed %d records while a write was open", len(page.Records))
	case err := <-results:
		t.Errorf("a writer passed the open one: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	for range listed { // the reader must not outlive the test
	}
	if got := bodies(mustState(t, s).Records); !slices.Equal(got, []string{"first", "second"}) {
		t.Errorf("order = %q", got)
	}
}

func TestLockTimeout(t *testing.T) {
	s := newStore(t)
	defer func(d time.Duration) { lockTimeout = d }(lockTimeout)
	lockTimeout = 50 * time.Millisecond
	unlock, err := s.lock(syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(message("x"), nil); !errors.Is(err, ErrBusy) {
		t.Errorf("err = %v, want ErrBusy", err)
	}
	unlock()
	mustAppend(t, s, message("x"))
}

func TestKilledWriterLeavesNoRecord(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, message("before"))
	p := startHelper(t, "hang", s, "lost")
	if names := dirNames(t, s.path("tmp")); len(names) != 1 {
		t.Fatalf("tmp = %v, want the half-written file", names)
	}
	p.kill()
	st := mustState(t, s)
	if got := bodies(st.Records); !slices.Equal(got, []string{"before"}) || len(st.Damaged) != 0 {
		t.Errorf("records %q, damaged %v", got, st.Damaged)
	}
	if r := mustAppend(t, s, message("after")); r.Seq != 2 {
		t.Errorf("sequence %d, want 2", r.Seq)
	}
	if names := dirNames(t, s.path("tmp")); len(names) != 0 {
		t.Errorf("left in tmp: %v", names)
	}
}

func TestFailedWriteCanBeRetried(t *testing.T) {
	d := message("important")
	d.Key = "k1"
	check := func(t *testing.T, s *Store, err, want error) {
		t.Helper()
		if !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}
		if err != nil && strings.Contains(err.Error(), d.Body) {
			t.Errorf("the error quotes the body: %v", err)
		}
		if n := len(mustState(t, s).Records); n != 0 {
			t.Errorf("%d records after a failed write", n)
		}
		if names := dirNames(t, s.path("tmp")); len(names) != 0 {
			t.Errorf("left in tmp: %v", names)
		}
	}
	retry := func(t *testing.T, s *Store) {
		t.Helper()
		first := mustAppend(t, s, d)
		if again := mustAppend(t, s, d); again.ID != first.ID {
			t.Error("the retry made a second record")
		}
		if got := bodies(mustState(t, s).Records); !slices.Equal(got, []string{d.Body}) {
			t.Errorf("records = %q", got)
		}
	}
	t.Run("full disk", func(t *testing.T) {
		s := newStore(t)
		s.write = func(f *os.File, data []byte) error {
			f.Write(data[:10])
			return syscall.ENOSPC
		}
		_, err := s.Append(d, nil)
		check(t, s, err, syscall.ENOSPC)
		s.write = writeAll
		retry(t, s)
	})
	for _, dir := range []string{"tmp", "log"} {
		t.Run("read-only "+dir, func(t *testing.T) {
			if os.Geteuid() == 0 {
				// Root ignores modes. A directory in the way of the rename or
				// the open gives the same kind of failure, but needs the name.
				t.Log("running as root: only the full disk case applies")
				return
			}
			s := newStore(t)
			if err := os.Chmod(s.path(dir), 0o500); err != nil {
				t.Fatal(err)
			}
			_, err := s.Append(d, nil)
			if err := os.Chmod(s.path(dir), 0o700); err != nil {
				t.Fatal(err)
			}
			check(t, s, err, fs.ErrPermission)
			retry(t, s)
		})
	}
}

func TestRequestKey(t *testing.T) {
	s := newStore(t)
	d := Draft{Key: "send-1", Kind: "task", Link: linkA, Task: Self, State: StateSent, From: designer, To: implementer, Body: "a", Data: []byte(`{ "n": 1 }`)}
	first := mustAppend(t, s, d)
	mustAppend(t, s, move(first.ID, StateAccepted))

	// Renamed since, and the state has moved on: still the same request.
	d.From.Name = "renamed"
	d.Data = []byte(`{"n":1}`)
	again, err := s.Append(d, func(*State) error { return errors.New("check must not run for a retry") })
	if err != nil || again.ID != first.ID || again.Seq != first.Seq || again.Task != first.ID {
		t.Errorf("retry: %+v, %v", again, err)
	}
	// The transition of a retry is no longer legal by itself.
	block := move(first.ID, StateBlocked)
	block.Key = "block-1"
	blocked := mustAppend(t, s, block)
	if again := mustAppend(t, s, block); again.ID != blocked.ID {
		t.Error("the retried transition made a second record")
	}
	for name, edit := range map[string]func(*Draft){
		"body":     func(d *Draft) { d.Body = "b" },
		"data":     func(d *Draft) { d.Data = []byte(`{"n":2}`) },
		"receiver": func(d *Draft) { d.To.ID = NewID() },
		"kind":     func(d *Draft) { d.Kind = "design" },
		"link":     func(d *Draft) { d.Link = linkB },
	} {
		changed := d
		edit(&changed)
		if _, err := s.Append(changed, nil); !errors.Is(err, ErrConflict) {
			t.Errorf("other %s: err = %v, want ErrConflict", name, err)
		}
	}
	if n := len(mustState(t, s).Records); n != 3 {
		t.Errorf("%d records, want 3", n)
	}
	// Without a key equal messages are two messages.
	if mustAppend(t, s, message("x")).ID == mustAppend(t, s, message("x")).ID {
		t.Error("two messages became one")
	}
}

func TestCheckSeesCurrentState(t *testing.T) {
	s := newStore(t)
	no := errors.New("no")
	// Only one of many may win a rule such as "no link yet".
	const n = 8
	errs := make(chan error, n)
	for range n {
		go func() {
			_, err := s.Append(Draft{Kind: "link", Link: Self, From: designer}, func(st *State) error {
				for _, r := range st.Records {
					if r.Kind == "link" {
						return no
					}
				}
				return nil
			})
			errs <- err
		}()
	}
	won := 0
	for range n {
		if err := <-errs; err == nil {
			won++
		} else if !errors.Is(err, no) {
			t.Error(err)
		}
	}
	st := mustState(t, s)
	if won != 1 || len(st.Records) != 1 || st.Records[0].Link != st.Records[0].ID {
		t.Errorf("%d won, records %+v", won, st.Records)
	}
}

func TestDamagedFilesAreIsolated(t *testing.T) {
	s := newStore(t)
	var ids []string
	for i := range 5 {
		ids = append(ids, mustAppend(t, s, message(fmt.Sprint(i))).ID)
	}
	corrupt(t, s, ids[1])
	corrupt(t, s, ids[4])
	for _, name := range []string{"notes.json", ".DS_Store"} {
		if err := os.WriteFile(s.path("log", name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	var bad []Damaged
	var cursor uint64
	for more := true; more; {
		page, err := s.List(Query{After: cursor, Limit: 1})
		if err != nil {
			t.Fatal(err)
		}
		got, bad = append(got, bodies(page.Records)...), append(bad, page.Damaged...)
		cursor, more = page.Next, page.More
	}
	if !slices.Equal(got, []string{"0", "2", "3"}) || cursor != 5 {
		t.Errorf("records %q, cursor %d", got, cursor)
	}
	var badIDs []string
	for _, d := range bad {
		badIDs = append(badIDs, d.ID)
	}
	slices.Sort(badIDs)
	want := []string{"", ids[1], ids[4]} // "" is notes.json
	slices.Sort(want)
	if !slices.Equal(badIDs, want) {
		t.Errorf("damaged %+v, want IDs %q", bad, want)
	}
	if _, err := mustState(t, s).Thread(ids[1]); !errors.Is(err, ErrDamaged) {
		t.Errorf("Thread: %v", err)
	}
	// The newest file is damaged; its sequence is still taken.
	if r := mustAppend(t, s, message("next")); r.Seq != 6 {
		t.Errorf("sequence %d, want 6", r.Seq)
	}
}

func TestNewerVersionStopsWrites(t *testing.T) {
	t.Run("record", func(t *testing.T) {
		s := newStore(t)
		r := mustAppend(t, s, message("x"))
		mustAppend(t, s, message("y"))
		data, _ := os.ReadFile(logFile(t, s, r.ID))
		data = []byte(strings.Replace(string(data), `"v":1`, `"v":2`, 1))
		if err := os.WriteFile(logFile(t, s, r.ID), data, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Append(message("z"), nil); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Append: %v", err)
		}
		if err := s.Prune(Plan{}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Prune: %v", err)
		}
		page, err := s.List(Query{})
		if err != nil || len(page.Records) != 1 || len(page.Damaged) != 1 || !page.Damaged[0].Blocking || page.Damaged[0].ID != r.ID {
			t.Errorf("List: %+v, %v", page, err)
		}
	})
	t.Run("project", func(t *testing.T) {
		s := newStore(t)
		if err := os.WriteFile(s.path("project.json"), []byte(`{"v":2,"enabled":true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Append(message("z"), nil); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Append: %v", err)
		}
		if err := s.Disable(); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Disable: %v", err)
		}
	})
}

func TestSymbolicLinksAreRefused(t *testing.T) {
	// Every directory of the mailbox, replaced by a link to a real one.
	for _, name := range []string{"root", "project", "log", "tmp"} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			mustAppend(t, s, message("x"))
			path := map[string]string{"root": s.root, "project": s.dir, "log": s.path("log"), "tmp": s.path("tmp")}[name]
			outside := filepath.Join(t.TempDir(), "outside")
			if err := os.Rename(path, outside); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, path); err != nil {
				t.Fatal(err)
			}
			before := dirNames(t, outside)
			if _, err := s.Append(message("y"), nil); !errors.Is(err, ErrUnsafePath) {
				t.Errorf("Append: %v", err)
			}
			// A reader has no business in tmp.
			if _, err := s.List(Query{}); !errors.Is(err, ErrUnsafePath) && name != "tmp" {
				t.Errorf("List: %v", err)
			}
			if err := s.Enable(); !errors.Is(err, ErrUnsafePath) {
				t.Errorf("Enable: %v", err)
			}
			if err := s.Prune(Plan{}); !errors.Is(err, ErrUnsafePath) {
				t.Errorf("Prune: %v", err)
			}
			if after := dirNames(t, outside); !slices.Equal(before, after) {
				t.Errorf("outside changed: %v, was %v", after, before)
			}
		})
	}
	for _, name := range []string{"project.json", "lock", "seq", "pruning"} {
		t.Run(name, func(t *testing.T) {
			s := newStore(t)
			mustAppend(t, s, message("x"))
			outside := filepath.Join(t.TempDir(), "outside")
			content := map[string]string{"project.json": `{"v":1,"enabled":true}`, "seq": "9", "pruning": "[]"}[name]
			if err := os.WriteFile(outside, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			os.Remove(s.path(name))
			if err := os.Symlink(outside, s.path(name)); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Append(message("y"), nil); !errors.Is(err, ErrUnsafePath) {
				t.Errorf("Append: %v", err)
			}
			info, err := os.Stat(outside)
			data, _ := os.ReadFile(outside)
			if err != nil || string(data) != content || info.Mode().Perm() != 0o644 {
				t.Errorf("outside changed: %q, %v, %v", data, info.Mode(), err)
			}
		})
	}
	t.Run("record", func(t *testing.T) {
		s := newStore(t)
		linked, fifo := mustAppend(t, s, message("linked")), mustAppend(t, s, message("fifo"))
		mustAppend(t, s, message("fine"))
		// The link leads to a perfectly valid record outside.
		path, outside := logFile(t, s, linked.ID), filepath.Join(t.TempDir(), "outside")
		if err := os.Rename(path, outside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, path); err != nil {
			t.Fatal(err)
		}
		path = logFile(t, s, fifo.ID)
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(path, 0o600); err != nil {
			t.Fatal(err)
		}
		st := mustState(t, s)
		if got := bodies(st.Records); !slices.Equal(got, []string{"fine"}) {
			t.Errorf("records = %q", got)
		}
		if len(st.Damaged) != 2 || st.Damaged[0].ID != linked.ID || st.Damaged[1].ID != fifo.ID {
			t.Errorf("damaged = %+v", st.Damaged)
		}
	})
	t.Run("above the root", func(t *testing.T) {
		// ~/.claude-dashboard itself may be a link, as dotfile managers do.
		base := t.TempDir()
		if err := os.Symlink(mkdir(t, base, "real"), filepath.Join(base, "link")); err != nil {
			t.Fatal(err)
		}
		s := openAt(t, filepath.Join(base, "link", "handoff"), t.TempDir())
		if err := s.Enable(); err != nil {
			t.Fatal(err)
		}
		mustAppend(t, s, message("x"))
	})
}

// A sender that waits for the lock while the user turns handoff off must not
// get its record in.
func TestDisableStopsWaitingWriter(t *testing.T) {
	s := newStore(t)
	unlock, err := s.lock(syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { _, err := s.Append(message("x"), nil); result <- err }()
	time.Sleep(50 * time.Millisecond)
	if err := s.writeFile(s.path("project.json"), []byte(`{"v":1,"enabled":false}`)); err != nil {
		t.Fatal(err)
	}
	unlock()
	if err := <-result; !errors.Is(err, ErrNotEnabled) {
		t.Errorf("err = %v, want ErrNotEnabled", err)
	}
}

func TestSequenceUsedTwiceIsReported(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, message("one"))
	twin := Record{V: Version, ID: NewID(), Seq: 1, Time: time.Now().UTC(), Draft: message("two")}
	data, err := encode(twin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.path("log", twin.logName()), data, 0o600); err != nil {
		t.Fatal(err)
	}
	page, err := s.List(Query{})
	if err != nil || len(page.Records) != 1 || len(page.Damaged) != 1 {
		t.Errorf("page = %+v, %v", page, err)
	}
}

func TestProjectsDoNotMix(t *testing.T) {
	base, root := t.TempDir(), t.TempDir()
	one := openAt(t, root, repo(t, base, "one", "app"))
	two := openAt(t, root, repo(t, base, "two", "app"))
	for _, s := range []*Store{one, two} {
		if err := s.Enable(); err != nil {
			t.Fatal(err)
		}
	}
	mustAppend(t, one, message("for one"))
	mustAppend(t, two, message("for two"))
	for s, want := range map[*Store]string{one: "for one", two: "for two"} {
		page, err := s.List(Query{To: implementer.ID})
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Records) != 1 || page.Records[0].Body != want {
			t.Errorf("%s: got %+v", want, page.Records)
		}
	}
	data, err := os.ReadFile(one.path("project.json"))
	if err != nil || !strings.Contains(string(data), one.ProjectPath()) {
		t.Errorf("project.json = %s, %v", data, err)
	}
}

func TestFilesOfALaterVersionStopWrites(t *testing.T) {
	const name = "000000000002-abcdefghijklmnop--.json"
	for what, data := range map[string]string{
		"version":            `{"v":2}`,
		"size":               `{"v":1,"body":"` + strings.Repeat("x", maxFile) + `"}`,
		"version and fields": `{"v":3,"seq":"2"}`,
	} {
		s := newStore(t)
		mustAppend(t, s, message("a"))
		if err := os.WriteFile(s.path("log", name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Append(message("b"), nil); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), name) {
			t.Errorf("Append with another %s: %v", what, err)
		}
		if err := s.Prune(Plan{}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("Prune with another %s: %v", what, err)
		}
		page, err := s.List(Query{})
		if err != nil || !slices.Equal(bodies(page.Records), []string{"a"}) || len(page.Damaged) != 1 || page.Damaged[0].File != name {
			t.Errorf("List with another %s: %+v, %v", what, page, err)
		}
	}
}

// Editors, file managers and sync tools leave files behind. They are reported,
// but the mailbox goes on.
func TestLeftoverFilesDoNotStopWrites(t *testing.T) {
	s := newStore(t)
	record := filepath.Base(logFile(t, s, mustAppend(t, s, message("a")).ID))
	base := strings.TrimSuffix(record, ".json")
	names := []string{
		record + "~", base + " 2.json", base + ".sync-conflict-20260101-120000-ABCDEFG.json", record + ".icloud",
		"Icon\r", "4913", "notes.json",
	}
	data, err := os.ReadFile(s.path("log", record))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range append(names, ".DS_Store") {
		if err := os.WriteFile(s.path("log", name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if r := mustAppend(t, s, message("b")); r.Seq != 2 {
		t.Errorf("sequence %d, want 2", r.Seq)
	}
	st := mustState(t, s)
	var got []string
	for _, d := range st.Damaged {
		got = append(got, d.File)
		if d.Blocking {
			t.Errorf("%q blocks", d.File)
		}
	}
	slices.Sort(names)
	if !slices.Equal(got, names) || !slices.Equal(bodies(st.Records), []string{"a", "b"}) {
		t.Errorf("reported %q, want %q; records %q", got, names, bodies(st.Records))
	}
}

func TestMissingDirectories(t *testing.T) {
	remove := func(t *testing.T, s *Store, name string) {
		t.Helper()
		if err := os.Rename(s.path(name), filepath.Join(t.TempDir(), name)); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("tmp", func(t *testing.T) {
		s := newStore(t)
		mustAppend(t, s, message("a"))
		remove(t, s, "tmp")
		page, err := s.List(Query{})
		if err != nil || len(page.Records) != 1 || len(mustState(t, s).Records) != 1 {
			t.Errorf("List: %+v, %v", page, err)
		}
		if r := mustAppend(t, s, message("b")); r.Seq != 2 {
			t.Errorf("sequence %d", r.Seq)
		}
		checkModes(t, s.root)
	})
	t.Run("log", func(t *testing.T) {
		s := newStore(t)
		mustAppend(t, s, message("a"))
		remove(t, s, "log")
		_, list := s.List(Query{})
		_, state := s.State()
		_, add := s.Append(message("b"), nil)
		for what, err := range map[string]error{"List": list, "State": state, "Append": add, "Enable": s.Enable()} {
			if !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), s.path("log")) {
				t.Errorf("%s: err = %v, want ErrDamaged with the path", what, err)
			}
		}
		if err := s.Disable(); err != nil {
			t.Errorf("Disable must still work: %v", err)
		}
	})
	t.Run("log of an unfinished Enable", func(t *testing.T) {
		s := newStore(t)
		remove(t, s, "log")
		remove(t, s, "project.json")
		if page, err := s.List(Query{}); err != nil || len(page.Records) != 0 {
			t.Errorf("List: %+v, %v", page, err)
		}
		if err := s.Enable(); err != nil {
			t.Fatal(err)
		}
		mustAppend(t, s, message("a"))
	})
}

func TestTooManyOpenFilesIsNotDamage(t *testing.T) {
	for _, limit := range []error{syscall.EMFILE, syscall.ENFILE} {
		s := newStore(t)
		mustAppend(t, s, message("a"))
		s.read = func(path string) ([]byte, error) { return nil, &fs.PathError{Op: "open", Path: path, Err: limit} }
		if _, err := s.List(Query{}); !errors.Is(err, limit) {
			t.Errorf("List: err = %v, want %v", err, limit)
		}
		if _, err := s.Append(message("b"), nil); !errors.Is(err, limit) {
			t.Errorf("Append: err = %v, want %v", err, limit)
		}
	}
}

// The sequence of a renamed record must not be given to another one.
func TestRenamedRecordKeepsItsSequence(t *testing.T) {
	s := newStore(t)
	mustAppend(t, s, message("first"))
	newest := mustAppend(t, s, message("second"))
	path := s.path("log", newest.logName())
	if err := os.Rename(path, path+".bak"); err != nil {
		t.Fatal(err)
	}
	if r := mustAppend(t, s, message("third")); r.Seq != newest.Seq+1 {
		t.Errorf("sequence %d after a renamed %d", r.Seq, newest.Seq)
	}
	// Digits without the "-" are no sequence.
	if err := os.WriteFile(s.path("log", "000000000900.txt"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := mustAppend(t, s, message("fourth")); r.Seq != newest.Seq+2 {
		t.Errorf("sequence %d, want %d", r.Seq, newest.Seq+2)
	}
	const full = "999999999999-x"
	if err := os.WriteFile(s.path("log", full), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Append(message("fifth"), nil); !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), full) {
		t.Errorf("no sequence left: %v", err)
	}
}
