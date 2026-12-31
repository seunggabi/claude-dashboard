package handoff

import (
	"fmt"
	"maps"
	"slices"
)

// ResultDiff is what changed from one result of a task to the next one.
type ResultDiff struct {
	From string `json:"from"`
	To   string `json:"to"`
	// Files are those that are not the same in both, or where that is not known.
	Files []FileDiff `json:"files"`
	Tests []TestDiff `json:"reported_tests"`
	// NoFiles is as in the result that does not know its changed files.
	NoFiles string `json:"no_files,omitempty"`
	// NotListed is set when a result had no room for all its files: others may
	// have changed, and one that is in Files only for one side may be the same.
	NotListed bool `json:"not_listed,omitempty"`
	// Unchanged is as in Result.
	Unchanged bool `json:"unchanged,omitempty"`
	// OtherStart is set when the results are compared with different starts.
	OtherStart bool `json:"other_start,omitempty"`
}

// FileDiff is one file in both results; nil stands for one that did not list it,
// so there it was as at the start.
type FileDiff struct {
	Path   string      `json:"path"`
	Before *ResultFile `json:"before"`
	After  *ResultFile `json:"after"`
	// Unknown is set when there is no hash to tell whether it changed.
	Unknown bool `json:"unknown,omitempty"`
}

// TestDiff is a command whose reported outcome differs; nil stands for a result
// that did not name it.
type TestDiff struct {
	Command string   `json:"command"`
	Before  *TestRun `json:"before"`
	After   *TestRun `json:"after"`
}

// CompareResult compares a result with the one before it.
func (s *State) CompareResult(id string) (ResultDiff, error) {
	task, err := s.ResultTask(id)
	if err != nil {
		return ResultDiff{}, err
	}
	results := s.Results(task)
	i := slices.IndexFunc(results, func(r Result) bool { return r.ID == id })
	switch {
	case i < 0:
		return ResultDiff{}, fmt.Errorf("%w: result %s cannot be read", ErrDamaged, id)
	case i == 0:
		return ResultDiff{}, fmt.Errorf("%w: result %s is the first one of task %s: there is none to compare it with", ErrNotFound, id, task)
	}
	return diffResults(results[i-1], results[i]), nil
}

func diffResults(a, b Result) ResultDiff {
	d := ResultDiff{From: a.ID, To: b.ID, Files: []FileDiff{}, Unchanged: b.sameFiles(a.resultData), Tests: diffTests(a.Tests, b.Tests), OtherStart: a.Start != b.Start}
	if a.Files == nil || b.Files == nil {
		if d.NoFiles = a.NoFiles; b.Files == nil {
			d.NoFiles = b.NoFiles
		}
		return d
	}
	d.NotListed = a.Files.NotListed+b.Files.NotListed > 0
	d.Files = diffFiles(a.Files, b.Files)
	return d
}

func diffFiles(a, b *ResultFiles) []FileDiff {
	before, after := a.byName(), b.byName()
	out := []FileDiff{}
	names := maps.Clone(before)
	maps.Copy(names, after)
	for _, name := range slices.Sorted(maps.Keys(names)) {
		x, y := before[name], after[name]
		f := FileDiff{Path: names[name].Path, Before: x, After: y}
		if x != nil && y != nil {
			f.Unknown = x.exists() && y.exists() && (x.Hash == "" || y.Hash == "")
			if !f.Unknown && x.exists() == y.exists() && x.Hash == y.Hash && x.Kind == y.Kind && (x.State == ChangeConflict) == (y.State == ChangeConflict) {
				continue
			}
		}
		out = append(out, f)
	}
	return out
}

func (f *ResultFiles) byName() map[string]*ResultFile {
	out := map[string]*ResultFile{}
	for _, list := range [][]ResultFile{f.Changed, f.Earlier} {
		for i := range list {
			name := list[i].Path
			if list[i].Raw != nil {
				name = string(list[i].Raw)
			}
			out[name] = &list[i]
		}
	}
	return out
}

// exists reports whether the file was in the checkout.
func (f *ResultFile) exists() bool { return f.State != ChangeDeleted && f.State != ChangeDropped }

func diffTests(a, b []TestRun) []TestDiff {
	out := []TestDiff{}
	find := func(list []TestRun, command string) *TestRun {
		if i := slices.IndexFunc(list, func(t TestRun) bool { return t.Command == command }); i >= 0 {
			return &list[i]
		}
		return nil
	}
	for i := range b {
		old := find(a, b[i].Command)
		if old == nil || (old.Run == nil) != (b[i].Run == nil) || old.Run != nil && old.Run.ExitCode != b[i].Run.ExitCode {
			out = append(out, TestDiff{b[i].Command, old, &b[i]})
		}
	}
	for i := range a {
		if find(b, a[i].Command) == nil {
			out = append(out, TestDiff{a[i].Command, &a[i], nil})
		}
	}
	return out
}
