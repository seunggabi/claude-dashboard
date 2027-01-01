package handoff

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"
)

// Snapshot is the mailbox of one project as it was read.
type Snapshot struct {
	ID    string
	Path  string
	State *State // the last one that could be read, or nil
	Store *Store
	Print string // tells this state of the log from later ones, "" if nothing does
	Err   error  // why there is no newer one
}

// Reader reads the mailboxes of projects again and again, and a log only after a change.
// It changes nothing in them. Only one Read may run at a time.
type Reader struct {
	Root string        // the handoff directory
	Wait time.Duration // how long one Read waits for a mailbox that is locked

	// Skip reports whether nothing is new since this print of a project; may be
	// nil. The project is then left out.
	Skip func(project, print string) bool

	last    map[string]known // by project ID
	running map[string]reading
}

// known is a state with the print of the log that was taken before it was read.
type known struct {
	state *State
	print string
}

type reading struct {
	print  string
	result chan stateResult
}

type stateResult struct {
	state *State
	err   error
}

// Read returns the mailbox of every project that has one of the directories and has it
// turned on, in the order of the directories.
func (r *Reader) Read(dirs []string) []Snapshot {
	if allOff(r.Root) {
		r.last = nil
		return nil
	}
	var projects []Snapshot
	seen := map[string]bool{}
	last := map[string]known{}
	for _, dir := range dirs {
		if seen[dir] {
			continue
		}
		seen[dir] = true
		store, err := Open(r.Root, dir)
		if err != nil || seen[store.ProjectID()] {
			continue // a directory that is gone has no project
		}
		id := store.ProjectID()
		seen[id] = true
		on, err := store.Enabled()
		if err == nil && !on {
			continue
		}
		before := r.last[id]
		p := Snapshot{ID: id, Path: store.ProjectPath(), State: before.state, Store: store, Err: err}
		if err == nil {
			print := logPrint(store.dir, time.Now())
			if print != "" && r.Skip != nil && r.Skip(id, print) {
				continue
			}
			if print == "" || print != before.print {
				if got := r.read(store, print); got.err != nil {
					p.Err = got.err
				} else {
					p.State = got.state
					if !readAgain(got.state) {
						p.Print = print
					}
				}
			} else {
				p.Print = print
			}
		}
		if p.State != nil {
			last[id] = known{p.State, p.Print}
		}
		projects = append(projects, p)
	}
	r.last = last
	return projects
}

// readAgain reports whether a file could not be read. That can end without a
// change to the file.
func readAgain(st *State) bool {
	return slices.ContainsFunc(st.Damaged, func(d Damaged) bool { return d.Reason == "cannot be read" })
}

// read is State with a limit on the wait. print was taken just before. A read that
// takes longer goes on, and the next look waits for it instead of starting another
// one. It takes the result only if the log is still the same.
func (r *Reader) read(store *Store, print string) stateResult {
	id := store.ProjectID()
	timeout := time.After(r.Wait)
	for {
		run, old := r.running[id]
		if !old {
			run = reading{print, make(chan stateResult, 1)}
			go func() {
				state, err := store.State()
				run.result <- stateResult{state, err}
			}()
		}
		select {
		case got := <-run.result:
			delete(r.running, id)
			if !old || print != "" && run.print == print {
				return got
			}
		case <-timeout:
			if r.running == nil {
				r.running = map[string]reading{}
			}
			r.running[id] = run
			return stateResult{err: ErrBusy}
		}
	}
}

// printAge is how old the files of a log must be before their times are trusted.
// Two changes within one tick of the clock of the file system leave the same
// time, and the coarsest ones tick every two seconds.
const printAge = 3 * time.Second

// logPrint tells whether a mailbox has changed without reading a record: it is
// the same as before only if no file came, went or was written to. It is "" when
// that cannot be told, and never equal then.
//
// Take it before the log is read. What is added in between is then in the state
// but not in the print, which costs one more read and hides nothing.
func logPrint(project string, now time.Time) string {
	hash := sha256.New()
	add := func(name string, info fs.FileInfo) bool {
		age := now.Sub(info.ModTime())
		var inode uint64
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			inode = st.Ino
		}
		fmt.Fprintf(hash, "%q %d %d %d %d\n", name, info.Size(), info.Mode(), info.ModTime().UnixNano(), inode)
		return age.Abs() > printAge
	}
	// While this file is there, the records it names do not count.
	switch info, err := os.Lstat(filepath.Join(project, "pruning")); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil || !add("pruning", info):
		return ""
	}
	entries, err := os.ReadDir(filepath.Join(project, "log"))
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if info, err := e.Info(); err != nil || !add(e.Name(), info) {
			return ""
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// allOff reports whether collaboration is certainly turned off in every project
// that has a mailbox. Then there is no need to find the project of each session.
func allOff(root string) bool {
	entries, err := os.ReadDir(root)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	for _, e := range entries {
		file := filepath.Join(root, e.Name(), "project.json")
		info, err := os.Lstat(file)
		if errors.Is(err, fs.ErrNotExist) && e.IsDir() {
			continue // never finished "enable"
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return false
		}
		var p struct {
			V       int
			Enabled bool
		}
		data, err := os.ReadFile(file)
		if err != nil || json.Unmarshal(data, &p) != nil || p.V != 1 || p.Enabled {
			return false
		}
	}
	return true
}
