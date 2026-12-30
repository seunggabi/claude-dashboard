package handoff

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strconv"
	"syscall"
	"time"
)

// Plan is what a prune removes.
type Plan struct {
	Before  time.Time `json:"before"`
	Records []Record  `json:"records"` // in sequence order
}

// PrunePlan returns what a prune of records older than before would remove. It
// changes nothing.
//
// Removed are finished tasks with all their records, and plain messages that
// were read or had no receiver. A task or thread goes as a whole, once its
// newest record is old enough. Kept are tasks in progress, unread messages,
// damaged files, and every other kind of record (links, designs).
func (s *Store) PrunePlan(before time.Time) (Plan, error) {
	st, err := s.State()
	if err != nil {
		return Plan{}, err
	}
	return st.prunePlan(before), nil
}

// Prune removes exactly the records of plan. If the log has changed so that the
// plan is no longer right, it removes nothing and returns ErrConflict.
func (s *Store) Prune(plan Plan) error {
	if err := s.checkDirs(); errors.Is(err, fs.ErrNotExist) && len(plan.Records) == 0 {
		return nil // never enabled
	}
	return s.exclusive(func(project) error {
		st, err := s.current()
		if err != nil {
			return err
		}
		now := st.prunePlan(plan.Before)
		sameID := func(a, b Record) bool { return a.ID == b.ID }
		if !slices.EqualFunc(now.Records, plan.Records, sameID) {
			return fmt.Errorf("%w: the records to remove have changed", ErrConflict)
		}
		if len(now.Records) == 0 {
			return nil
		}
		// The sequence must outlive the files it was worked out from.
		last, err := s.lastSeq(st)
		if err != nil {
			return err
		}
		if err := s.writeFile(s.path("seq"), []byte(strconv.FormatUint(last, 10)+"\n")); err != nil {
			return err
		}
		names := make([]string, len(now.Records))
		for i, r := range now.Records {
			names[i] = r.logName()
		}
		data, err := encode(names)
		if err != nil {
			return err
		}
		// From here on the records are gone for every reader, also if this
		// process dies before the last file is removed.
		if err := s.writeFile(s.path("pruning"), data); err != nil {
			return err
		}
		return s.finishPrune()
	})
}

// pendingPrune returns the file names of a prune that has not finished.
func (s *Store) pendingPrune() ([]string, error) {
	data, err := readPrivate(s.path("pruning"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var names []string
	if json.Unmarshal(data, &names) != nil {
		return nil, fmt.Errorf("%w: %s", ErrDamaged, s.path("pruning"))
	}
	for _, name := range names {
		if _, ok := parseName(name); !ok { // it becomes a path
			return nil, fmt.Errorf("%w: %s", ErrDamaged, s.path("pruning"))
		}
	}
	return names, nil
}

// finishPrune removes the files of a pending prune. The caller holds the lock.
func (s *Store) finishPrune() error {
	names, err := s.pendingPrune()
	if err != nil || names == nil {
		return err
	}
	for _, name := range names {
		if err := syscall.Unlink(s.path("log", name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("remove record: %w", err)
		}
	}
	if err := syncDir(s.path("log")); err != nil {
		return err
	}
	if err := os.Remove(s.path("pruning")); err != nil {
		return err
	}
	return syncDir(s.dir)
}

func (s *State) prunePlan(before time.Time) Plan {
	// Records that must go together form a group, named by one of its IDs.
	parent := map[string]string{}
	root := func(id string) string {
		for parent[id] != "" {
			id = parent[id]
		}
		return id
	}
	join := func(a, b string) {
		if a, b = root(a), root(b); a != b {
			parent[a] = b
		}
	}
	threaded := func(r Record) bool {
		return r.Task != "" || r.Kind == KindMessage || r.Kind == KindRead
	}
	for _, r := range s.Records {
		if r.Task != "" {
			join(r.ID, r.Task)
		}
		// A reply to a link or design record does not hold on to the reply; a
		// reply from one keeps what it answers. A read mark always stays with its
		// target, or the target would be unread again.
		if target, ok := s.Record(r.ReplyTo); ok && (threaded(target) || r.Kind == KindRead) {
			join(r.ID, target.ID)
		}
	}
	keep := map[string]bool{}
	for _, r := range s.Records {
		var finished bool
		switch {
		case r.Task != "":
			t := s.tasks[r.Task]
			finished = t.State.Final() && !t.Damaged
		case r.Kind == KindMessage:
			finished = r.To.ID == "" || s.Read(r.ID)
		default:
			finished = r.Kind == KindRead
		}
		if !finished || !r.Time.Before(before) {
			keep[root(r.ID)] = true
		}
	}
	plan := Plan{Before: before, Records: []Record{}}
	for _, r := range s.Records {
		if !keep[root(r.ID)] {
			plan.Records = append(plan.Records, r)
		}
	}
	return plan
}
