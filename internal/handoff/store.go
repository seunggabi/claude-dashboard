package handoff

import (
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

	write func(*os.File, []byte) error // replaced in tests
}

// project is the content of project.json.
type project struct {
	V       int    `json:"v"`
	Path    string `json:"path"`
	Enabled bool   `json:"enabled"`
}

// Open returns the store of the project that contains dir. Worktrees of one
// repository share a store. root is the handoff directory, normally
// ~/.claude-dashboard/handoff. Nothing is created before Enable.
func Open(root, dir string) (*Store, error) {
	path, err := projectPath(dir)
	if err != nil {
		return nil, fmt.Errorf("find project: %w", err)
	}
	if root, err = filepath.Abs(root); err != nil {
		return nil, err
	}
	return &Store{root: root, dir: filepath.Join(root, projectID(path)), project: path, write: writeAll}, nil
}

// ProjectID names the project; worktrees of a repository have the same one.
func (s *Store) ProjectID() string { return filepath.Base(s.dir) }

// ProjectPath is the resolved git common directory, or the directory itself
// outside git.
func (s *Store) ProjectPath() string { return s.project }

func (s *Store) path(parts ...string) string {
	return filepath.Join(append([]string{s.dir}, parts...)...)
}

// checkDirs refuses a mailbox with a symbolic link in place of a directory.
func (s *Store) checkDirs() error {
	for _, dir := range []string{s.root, s.dir, s.path("tmp"), s.path("log")} {
		if err := checkDir(dir); err != nil {
			return err
		}
	}
	return nil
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
	for _, dir := range []string{s.root, s.dir} {
		if err := checkDir(dir); errors.Is(err, fs.ErrNotExist) {
			return false, nil
		} else if err != nil {
			return false, err
		}
	}
	p, err := s.readProject()
	return p.Enabled, err
}

// Enable turns handoff on and creates the mailbox if there is none.
func (s *Store) Enable() error {
	if err := os.MkdirAll(filepath.Dir(s.root), dirMode); err != nil {
		return err
	}
	for _, dir := range []string{s.root, s.dir, s.path("tmp"), s.path("log")} {
		if err := makeDir(dir); err != nil {
			return err
		}
	}
	return s.setEnabled(true)
}

// Disable turns handoff off and keeps the records. When it returns, no writer
// can add a record any more.
func (s *Store) Disable() error {
	if on, err := s.Enabled(); err != nil || !on {
		return err
	}
	return s.setEnabled(false)
}

func (s *Store) setEnabled(on bool) error {
	return s.exclusive(func(p project) error {
		if p.V != 0 && p.Enabled == on {
			return nil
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
	if err := s.checkDirs(); err != nil {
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

// readLog returns the log records with a sequence above after, in order. The
// caller holds the lock.
func (s *Store) readLog(after uint64) ([]Record, []Damaged, error) {
	pruned, err := s.pendingPrune()
	if err != nil {
		return nil, nil, err
	}
	entries, err := os.ReadDir(s.path("log")) // sorted by name, so by sequence
	if err != nil {
		return nil, nil, err
	}
	gone := map[string]bool{}
	for _, name := range pruned {
		gone[name] = true
	}
	var records []Record
	var damaged []Damaged
	var last uint64
	for _, e := range entries {
		name := e.Name()
		d, ok := parseName(name)
		if strings.HasPrefix(name, ".") || gone[name] || d.Seq <= after && (ok || after > 0) {
			continue
		}
		switch {
		case !ok:
			d.Reason = "unexpected file name"
		case d.Seq == last:
			d.Reason = "the sequence is used twice"
		default:
			last = d.Seq
			data, err := readPrivate(s.path("log", name))
			switch {
			case errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE):
				return nil, nil, err // our problem, not the record's
			case errors.Is(err, ErrUnsafePath):
				d.Reason = "not a regular file"
			case err != nil:
				d.Reason = "cannot be read"
			default:
				r, bad := decode(name, data)
				if bad == nil {
					records = append(records, r)
					continue
				}
				d = *bad
			}
		}
		damaged = append(damaged, d)
	}
	return records, damaged, nil
}

// view reads the log under the shared lock. The lock is needed: a directory
// that is listed while files are added may show a new file and miss an older
// one, and a page cursor would then pass the older one for ever. Under the lock
// no writer is between choosing a sequence and the rename, so every sequence up
// to the highest one seen is final. It also keeps a prune from running halfway
// through a read.
func (s *Store) view(after uint64) ([]Record, []Damaged, error) {
	err := s.checkDirs()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil // never enabled
	}
	if err != nil {
		return nil, nil, err
	}
	unlock, err := s.lock(syscall.LOCK_SH)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	return s.readLog(after)
}

// State restores the current state from the log.
func (s *Store) State() (*State, error) {
	records, damaged, err := s.view(0)
	if err != nil {
		return nil, err
	}
	return fold(records, damaged), nil
}

// current folds the log for a writer, and refuses to go on when a newer program
// has written to it.
func (s *Store) current() (*State, error) {
	records, damaged, err := s.readLog(0)
	if err != nil {
		return nil, err
	}
	for _, d := range damaged {
		if d.Newer {
			return nil, fmt.Errorf("%w: record %s", ErrUnsupported, d.ID)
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
				return syncDir(s.path("log"))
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
		return s.writeFile(s.path("log", r.logName()), data)
	})
	if err != nil {
		return Record{}, err
	}
	return out, nil
}

// lastSeq returns the highest sequence ever used: that of the newest file, or
// the one saved by the last prune.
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
		last = max(last, d.Seq)
	}
	return last, nil
}
