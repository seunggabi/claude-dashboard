package handoff

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Start is where the work on a task began. It is the data of the record that
// accepted the task.
type Start struct {
	Checkout string   `json:"checkout"`      // top directory of the implementer's checkout
	Git      *GitBase `json:"git,omitempty"` // nil outside git
	// OtherBase is set when the design was written on another commit, and the
	// start on this one was confirmed.
	OtherBase bool `json:"other_base,omitempty"`
	// Changes are the files that were changed already, nil outside git.
	Changes *Changes `json:"changes,omitempty"`
}

// TaskStart returns how the work on a task was last started, or false.
func (s *State) TaskStart(task string) (Start, bool) {
	t, _ := s.Task(task)
	for i := len(t.Events) - 1; i >= 0; i-- {
		r, ok := s.Record(t.Events[i].ID)
		if !ok || r.Kind != KindTaskAccept {
			continue
		}
		var start Start
		return start, json.Unmarshal(r.Data, &start) == nil
	}
	return Start{}, false
}

// maxNamed is how many files the message about another base names.
const maxNamed = 10

// readStart looks at the checkout before the work begins. The design was written
// on base. If the checkout is on another commit, that is ErrRefused with the
// difference, unless confirmed names exactly the commit it is on.
func readStart(ctx context.Context, task, top string, inGit bool, v DesignVersion, confirmed string) (Start, error) {
	start := Start{Checkout: top}
	if inGit {
		var err error
		if start.Git, err = readGitBase(top); err != nil {
			return Start{}, fmt.Errorf("task %s: %w", task, err)
		}
	}
	head := ""
	if start.Git != nil {
		head = start.Git.Commit
	}
	if confirmed != "" && confirmed != head {
		return Start{}, fmt.Errorf("%w: task %s was not started: the checkout is on %s, not on the confirmed commit", ErrConflict, task, commitName(head))
	}
	start.OtherBase = v.Git != nil && v.Git.Commit != head
	if !start.OtherBase || confirmed != "" {
		if inGit {
			var err error
			if start.Changes, err = readChanges(ctx, top, head); err != nil {
				return Start{}, fmt.Errorf("task %s was not started: list the files that are changed already: %w", task, err)
			}
		}
		return start, nil
	}
	diff, err := baseDiff(ctx, top, v.Git.Commit, head, v.Paths)
	if err != nil {
		return Start{}, fmt.Errorf("task %s: compare with the commit of the design: %w", task, err)
	}
	next := "check out a commit first"
	if head != "" {
		next = "bring this checkout to the commit of the design or, if the user agrees to start here, repeat the command with --head " + head
	}
	return Start{}, fmt.Errorf("%w: task %s was not started: the design was written on %s, but the checkout is on %s%s; %s",
		ErrRefused, task, commitName(v.Git.Commit), commitName(head), diff, next)
}

func commitName(commit string) string {
	if commit == "" {
		return "no commit yet"
	}
	return "commit " + commit
}

var commitPattern = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// baseDiff says what lies between two commits: how many commits, and which files
// of the design differ. It reads commits and trees only, so no file of the
// checkout and no filter is involved.
func baseDiff(ctx context.Context, top, base, head string, paths []string) (string, error) {
	if base == "" || head == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	known := false
	if commitPattern.MatchString(base) { // it comes from a record and must not be an option
		var err error
		if _, known, err = gitQuery(ctx, top, "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
			return "", err
		}
	}
	if !known {
		return ", and this repository does not have the commit of the design", nil
	}
	count, _, err := gitQuery(ctx, top, "rev-list", "--left-right", "--count", base+"..."+head)
	if err != nil {
		return "", err
	}
	missing, added, _ := strings.Cut(count, "\t")
	names, _, err := gitQuery(ctx, top, "diff-tree", "-r", "-z", "--name-only", "--no-renames", "--no-ext-diff", base, head)
	if err != nil {
		return "", err
	}
	var files []string
	if names != "" {
		files = strings.Split(strings.TrimSuffix(names, "\x00"), "\x00")
	}
	outside := map[string]bool{}
	for _, f := range OutsidePaths(paths, files) {
		outside[f] = true
	}
	var named []string
	inside := 0
	for _, f := range files {
		if !outside[f] {
			if inside++; inside <= maxNamed {
				named = append(named, fmt.Sprintf("%q", f))
			}
		}
	}
	text := fmt.Sprintf(", which has %s commits more and lacks %s; %d files differ", added, missing, len(files))
	switch {
	case inside > maxNamed:
		text += fmt.Sprintf(", %d of them files of the design: %s and %d more", inside, strings.Join(named, ", "), inside-maxNamed)
	case inside > 0:
		text += fmt.Sprintf(", %d of them files of the design: %s", inside, strings.Join(named, ", "))
	case len(files) > 0:
		text += ", none of them a file of the design"
	}
	return text, nil
}
