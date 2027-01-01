package handoff

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Store is the mailbox of one project. It holds no open files and no cached
// state, so it may be used by several goroutines and never needs closing.
type Store struct {
	root    string
	dir     string
	project string

	// Replaced in tests.
	write func(*os.File, []byte) error
	sync  func(*os.File) error
	read  func(path string) ([]byte, error)
}

// project is the content of project.json.
type project struct {
	V       int    `json:"v"`
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
}

// Open returns the store of the project that contains dir. Worktrees of one
// repository share a store. root is the handoff directory, normally
// ~/.agent9s/handoff. Nothing is created before Enable.
func Open(root, dir string) (*Store, error) {
	path, err := projectPath(dir)
	if err != nil {
		return nil, fmt.Errorf("find project: %w", err)
	}
	if root, err = filepath.Abs(root); err != nil {
		return nil, err
	}
	return &Store{root: root, dir: filepath.Join(root, projectID(path)), project: path,
		write: writeAll, sync: (*os.File).Sync, read: readPrivate}, nil
}

// ProjectID names the project; worktrees of a repository have the same one.
func (s *Store) ProjectID() string { return filepath.Base(s.dir) }

// ProjectPath is the directory the mailbox belongs to: the resolved git common
// directory, the top of a checkout that its git directory does not confirm, or
// the directory itself outside git. It is known before Enable. Show it to the
// user there: in some layouts a checkout and its worktrees have different ones.
func (s *Store) ProjectPath() string { return s.project }

// ShownPath is ProjectPath as a person knows it: of an ordinary checkout, and of its
// linked worktrees, the directory that holds .git.
func (s *Store) ShownPath() string {
	if filepath.Base(s.project) != ".git" || isBare(s.project) {
		return s.project
	}
	return filepath.Dir(s.project)
}

func (s *Store) path(parts ...string) string {
	return filepath.Join(append([]string{s.dir}, parts...)...)
}

// exists reports whether the project has a mailbox, enabled or not. A symbolic
// link in place of a directory is an error.
func (s *Store) exists() (bool, error) {
	for _, dir := range []string{s.root, s.dir} {
		if err := checkDir(dir); errors.Is(err, fs.ErrNotExist) {
			return false, nil
		} else if err != nil {
			return false, err
		}
	}
	return true, nil
}

func (s *Store) readProject() (project, error) {
	var p project
	data, err := readPrivate(s.path("project.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(data, &p); err != nil || p.V < 1 {
		return p, fmt.Errorf("%w: %s", ErrDamaged, s.path("project.json"))
	}
	if p.V > Version {
		return p, fmt.Errorf("%w: %s", ErrUnsupported, s.path("project.json"))
	}
	return p, nil
}

// Enabled reports whether the user turned handoff on for this project. It only
// reads.
func (s *Store) Enabled() (bool, error) {
	if ok, err := s.exists(); err != nil || !ok {
		return false, err
	}
	p, err := s.readProject()
	return p.Enabled, err
}

// Enable turns handoff on and creates the mailbox if there is none.
func (s *Store) Enable() error {
	home := filepath.Dir(s.root)
	if err := os.MkdirAll(home, dirMode); err != nil {
		return err
	}
	if err := s.syncDir(filepath.Dir(home)); err != nil {
		return err
	}
	for _, dir := range []string{s.root, s.dir, s.path("tmp"), s.path("log")} {
		if dir == s.path("log") {
			if err := s.checkLost(); err != nil {
				return err
			}
		}
		if err := s.makeDir(dir); err != nil {
			return err
		}
	}
	return s.setEnabled(true)
}

// Disable turns handoff off and keeps the records. When it returns, no writer
// can add a record any more.
func (s *Store) Disable() error {
	if ok, err := s.exists(); err != nil || !ok {
		return err
	}
	return s.setEnabled(false)
}

func (s *Store) setEnabled(on bool) error {
	return s.exclusive(func(p project) error {
		if p.Enabled == on {
			// The call that wrote it may have failed on exactly this sync.
			return s.syncDir(s.dir)
		}
		data, err := encode(project{V: Version, Path: s.project, Enabled: on})
		if err != nil {
			return err
		}
		return s.writeFile(s.path("project.json"), data)
	})
}

// exclusive runs fn as the only writer, after finishing what a killed writer
// left undone.
func (s *Store) exclusive(fn func(project) error) error {
	for _, dir := range []string{s.root, s.dir} {
		if err := checkDir(dir); err != nil {
			return err
		}
	}
	// A backup may have dropped tmp as an empty directory.
	if err := checkDir(s.path("tmp")); errors.Is(err, fs.ErrNotExist) {
		// No sync: if it is lost again, it is created again.
		if err := os.Mkdir(s.path("tmp"), dirMode); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	} else if err != nil {
		return err
	}
	// A missing log is for scan to report. Disable works without it.
	if err := checkDir(s.path("log")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	unlock, err := s.lock(syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer unlock()
	p, err := s.readProject()
	if err != nil {
		return err
	}
	if err := s.cleanTmp(); err != nil {
		return err
	}
	if err := s.finishPrune(); err != nil {
		return err
	}
	return fn(p)
}

// scan calls fn for each file of the log with a sequence above after, in order,
// until fn returns false. Exactly one of its arguments is set. Files with an
// unknown name have no place in the order and come first, when after is 0. The
// caller holds the lock.
func (s *Store) scan(after uint64, fn func(*Record, *Damaged) bool) error {
	pruned, err := s.pendingPrune()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(s.path("log")) // sorted by name, so by sequence
	if errors.Is(err, fs.ErrNotExist) {
		return s.checkLost()
	}
	if err != nil {
		return err
	}
	gone := map[string]bool{}
	for _, name := range pruned {
		gone[name] = true
	}
	if after == 0 {
		for _, e := range entries {
			d, ok := parseName(e.Name())
			if ok || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			d.Reason = "unexpected file name"
			if !fn(nil, &d) {
				return nil
			}
		}
	}
	first := fmt.Sprintf("%012d", after+1)
	var last uint64
	for _, e := range entries {
		name := e.Name()
		if name < first || gone[name] {
			continue
		}
		d, ok := parseName(name)
		if !ok {
			continue
		}
		switch {
		case d.Seq == last:
			d.Reason = "the sequence is used twice"
		default:
			last = d.Seq
			data, err := s.read(s.path("log", name))
			switch {
			case errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE):
				return err // our problem, not the record's
			case errors.Is(err, ErrUnsafePath):
				d.Reason = "not a regular file"
			case errors.Is(err, ErrTooLarge):
				d.Reason, d.Blocking = "larger than any record of this version", true
			case err != nil:
				d.Reason = "cannot be read"
			default:
				r, bad := decode(name, data)
				if bad == nil {
					if !fn(&r, nil) {
						return nil
					}
					continue
				}
				d = *bad
			}
		}
		if !fn(nil, &d) {
			return nil
		}
	}
	return nil
}

// checkLost returns an error when the log directory of a finished mailbox is
// missing. That is never taken for an empty log, and Enable does not make a new
// one: its sequences would start again below the cursors of the readers. Someone
// who knows that it was empty can create it.
func (s *Store) checkLost() error {
	if _, err := os.Lstat(s.path("log")); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if p, err := s.readProject(); err != nil || p.V == 0 {
		return err // Enable has not finished yet
	}
	return fmt.Errorf("%w: the directory %s is missing", ErrDamaged, s.path("log"))
}

// readLog returns the whole log. The caller holds the lock.
func (s *Store) readLog() (records []Record, damaged []Damaged, err error) {
	err = s.scan(0, func(r *Record, d *Damaged) bool {
		if r != nil {
			records = append(records, *r)
		} else {
			damaged = append(damaged, *d)
		}
		return true
	})
	return records, damaged, err
}

// view runs fn under the shared lock, or not at all when there is no mailbox.
// The lock is needed: a directory that is listed while files are added may show
// a new file and miss an older one, and a page cursor would then pass the older
// one for ever. Under the lock no writer is between choosing a sequence and the
// rename, so every sequence up to the highest one seen is final. It also keeps a
// prune from running halfway through a read.
func (s *Store) view(fn func() error) error { return s.viewWithin(context.Background(), fn) }

// viewWithin is view that waits for the lock no longer than ctx lasts.
func (s *Store) viewWithin(ctx context.Context, fn func() error) error {
	if ok, err := s.exists(); err != nil || !ok {
		return err
	}
	if err := checkDir(s.path("log")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	unlock, err := s.lockWithin(ctx, syscall.LOCK_SH)
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

// State restores the current state from the log.
func (s *Store) State() (*State, error) { return s.stateWithin(context.Background()) }

func (s *Store) stateWithin(ctx context.Context) (*State, error) {
	var records []Record
	var damaged []Damaged
	err := s.viewWithin(ctx, func() (err error) {
		records, damaged, err = s.readLog()
		return err
	})
	if err != nil {
		return nil, err
	}
	return fold(records, damaged), nil
}

// current folds the log for a writer, and refuses to go on when a newer program
// may have written to it.
func (s *Store) current() (*State, error) {
	records, damaged, err := s.readLog()
	if err != nil {
		return nil, err
	}
	for _, d := range damaged {
		if d.Blocking {
			return nil, fmt.Errorf("%w: %q in %s: %s", ErrUnsupported, d.File, s.path("log"), d.Reason)
		}
	}
	return fold(records, damaged), nil
}

// Append adds one record and returns it once it is on disk. check may be nil.
// It sees the state just before the record and can refuse it by returning an
// error, which Append passes on.
//
// If a record with the same key and content exists, that one is returned and
// check does not run: the first request may have changed the state already. The
// same key with other content is ErrConflict. After any error the call can be
// repeated with the same key.
func (s *Store) Append(d Draft, check func(*State) error) (Record, error) {
	if err := d.validate(); err != nil {
		return Record{}, err
	}
	if on, err := s.Enabled(); err != nil {
		return Record{}, err
	} else if !on {
		return Record{}, ErrNotEnabled
	}
	var out Record
	err := s.exclusive(func(p project) error {
		if !p.Enabled {
			return ErrNotEnabled
		}
		st, err := s.current()
		if err != nil {
			return err
		}
		if d.Key != "" {
			for _, r := range st.Records {
				if r.Key != d.Key {
					continue
				}
				if !r.sameContent(d) {
					return fmt.Errorf("%w: the request key was used for record %s with other content", ErrConflict, r.ID)
				}
				out = r
				// The first call may have failed on exactly this sync.
				return s.syncDir(s.path("log"))
			}
		}
		if err := st.admit(d); err != nil {
			return err
		}
		if check != nil {
			if err := check(st); err != nil {
				return err
			}
		}
		seq, err := s.lastSeq(st)
		if err != nil {
			return err
		}
		id := NewID()
		r := Record{V: Version, ID: id, Seq: seq + 1, Time: time.Now().UTC().Round(0), Draft: d.resolve(id)}
		data, err := encode(r)
		if err != nil {
			return err
		}
		// Return what a reader will get, and never store what it would refuse.
		var bad *Damaged
		if out, bad = decode(r.logName(), data); bad != nil {
			return fmt.Errorf("%w: %s", ErrInvalid, bad.Reason)
		}
		err = s.writeFile(s.path("log", r.logName()), data)
		if err != nil && d.Key == "" {
			// The last sync may have failed with the record in its place. It is
			// reported as not stored, and without a key a repeated request would
			// store it twice. No reader has seen it: they wait for the lock.
			if e := os.Remove(s.path("log", r.logName())); e != nil && !errors.Is(e, fs.ErrNotExist) {
				err = fmt.Errorf("%w; record %s may be stored all the same, since it could not be removed either (%v): look for it before you repeat this", err, r.ID, e)
			}
		}
		return err
	})
	if err != nil {
		return Record{}, err
	}
	return out, nil
}

// lastSeq returns the highest sequence ever used: that of the newest file, or
// the one saved by the last prune. A renamed record still counts while its name
// starts with its sequence.
func (s *Store) lastSeq(st *State) (uint64, error) {
	var last uint64
	data, err := readPrivate(s.path("seq"))
	if err == nil {
		// Guessing here could use a sequence twice.
		if last, err = strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64); err != nil {
			return 0, fmt.Errorf("%w: %s", ErrDamaged, s.path("seq"))
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	for _, r := range st.Records {
		last = max(last, r.Seq)
	}
	for _, d := range st.Damaged {
		seq := d.Seq
		if m := seqPattern.FindStringSubmatch(d.File); m != nil {
			seq, _ = strconv.ParseUint(m[1], 10, 64)
		}
		if seq >= maxSeq {
			return 0, fmt.Errorf("%w: %q in %s leaves no sequence for a new record", ErrDamaged, d.File, s.path("log"))
		}
		last = max(last, seq)
	}
	return last, nil
}
