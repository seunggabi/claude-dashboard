package handoff

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// startAt is the record of a start in dir as it is now.
func startAt(t *testing.T, dir string) (string, Start) {
	t.Helper()
	top, _, err := checkoutTop(dir)
	if err != nil {
		t.Fatal(err)
	}
	base, err := readGitBase(top)
	if err != nil {
		t.Fatal(err)
	}
	c, err := readChanges(context.Background(), top, base.Commit)
	if err != nil {
		t.Fatal(err)
	}
	return top, Start{Checkout: top, Git: base, Changes: c}
}

func filesSince(t *testing.T, top string, start Start, paths ...string) *ResultFiles {
	t.Helper()
	base, err := readGitBase(top)
	if err != nil {
		t.Fatal(err)
	}
	f, why, err := resultFiles(context.Background(), top, base.Commit, start, paths, MaxData)
	if err != nil || f == nil {
		t.Fatalf("no files: %q, %v", why, err)
	}
	return f
}

// short writes a list as "state path flags".
func short(files []ResultFile) []string {
	out := []string{}
	for _, f := range files {
		line := string(f.State) + " " + f.Path
		for _, flag := range []struct {
			set  bool
			name string
		}{{f.Committed, "c"}, {f.Uncommitted, "u"}, {f.Before, "before"}, {f.Unknown, "unknown"}, {f.Outside, "OUT"}} {
			if flag.set {
				line += " " + flag.name
			}
		}
		out = append(out, line)
	}
	return out
}

func sameList(t *testing.T, what string, files []ResultFile, want ...string) {
	t.Helper()
	got := short(files)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("%s:\n got %q\nwant %q", what, got, want)
	}
}

func TestFilesChangedSinceTheStart(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	for _, name := range []string{"same", "modified", "committed", "both", "deleted", "removed", "untracked again", "untracked", "back", "secret.yml",
		"old same", "old more", "old undone", "old deleted", "old committed", "old.key", "old restored"} {
		write(t, name, dir, name)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	for _, name := range []string{"old same", "old more", "old undone", "old committed", "old.key", "old new same", "old new gone", "old new ignored"} {
		write(t, "earlier", dir, name)
	}
	remove := func(names ...string) {
		t.Helper()
		for _, name := range names {
			if err := os.Remove(filepath.Join(dir, name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	remove("old deleted", "old restored")
	top, start := startAt(t, dir)

	write(t, "2", dir, "modified")
	write(t, "2", dir, "both")
	write(t, "2", dir, "committed")
	write(t, "2", dir, "back")
	write(t, "2", dir, "short lived")
	write(t, "x", dir, "added")
	write(t, "x", dir, "a dir", "한글\n")
	git(t, dir, "rm", "-q", "removed")
	git(t, dir, "rm", "-q", "--cached", "untracked again")
	git(t, dir, "add", "both", "committed", "back", "short lived", "added", "old committed")
	git(t, dir, "commit", "-q", "-m", "work")
	write(t, "3", dir, "both")
	write(t, "back", dir, "back")
	write(t, "x", dir, "secret.yml")
	write(t, "more", dir, "old more")
	write(t, "old undone", dir, "old undone")
	write(t, "old restored", dir, "old restored")
	write(t, "old new ignored\n", dir, ".git", "info", "exclude")
	remove("deleted", "short lived", "old new gone")

	git(t, dir, "rm", "-q", "--cached", "untracked")
	write(t, "x", dir, "staged only")
	git(t, dir, "add", "staged only")
	remove("staged only")

	before := files(t, dir)
	f := filesSince(t, top, start, "a dir", "back", "same", "modified", "committed", "both", "deleted", "removed")
	if files(t, dir) != before {
		t.Error("the comparison changed the checkout or its repository")
	}
	sameList(t, "changed", f.Changed,
		"modified modified u", "modified committed c", "modified both c u", "deleted deleted u", "deleted removed c",
		"modified untracked again c u OUT", "modified untracked u OUT", "modified back c u", "dropped short lived c u OUT", "dropped staged only u OUT", "added added c OUT",
		"added a dir/한글\n u", "modified secret.yml u OUT",
		"modified old more u before OUT", "modified old undone before OUT", "added old restored before OUT", "deleted old new gone before OUT")
	sameList(t, "earlier", f.Earlier,
		"modified old same u before", "deleted old deleted u before", "modified old committed c before OUT",
		"modified old.key u before unknown OUT", "untracked old new same u before", "untracked old new ignored before")
	if f.Base != start.Git.Commit || f.Outside != 12 || f.NotListed != 0 {
		t.Errorf("got %+v", f)
	}
	for i, r := range append(slices.Clone(f.Changed), f.Earlier...) {
		if want := r.State != ChangeDeleted && r.State != ChangeDropped && !r.Secret; (r.Hash != "") != want {
			t.Errorf("%s: hash %q", r.Path, r.Hash)
		}
		if i > 0 && i < len(f.Changed) && r.Outside && !f.Changed[i-1].Outside {
			t.Errorf("%s stands behind a file that is allowed", r.Path)
		}
	}

	// The same work on another branch, and with the commit amended.
	git(t, dir, "checkout", "-q", "-b", "other")
	git(t, dir, "commit", "-q", "--amend", "--only", "-m", "amended")
	if again := filesSince(t, top, start, "a dir", "back", "same", "modified", "committed", "both", "deleted", "removed"); !reflect.DeepEqual(again, f) {
		t.Errorf("after the commit was amended: %+v", again)
	}
}

// A commit holds something else, although the checkout is as it was at the start.
func TestEarlierFileThatACommitChanged(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	for _, name := range []string{"a", "x.key"} {
		write(t, "1", dir, name)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	for _, name := range []string{"a", "x.key"} {
		write(t, "2", dir, name)
	}
	top, start := startAt(t, dir)
	for _, name := range []string{"a", "x.key"} {
		write(t, "3", dir, name)
	}
	git(t, dir, "commit", "-q", "-a", "-m", "other content")
	for _, name := range []string{"a", "x.key"} {
		write(t, "2", dir, name)
	}
	f := filesSince(t, top, start, "**")
	sameList(t, "changed", f.Changed, "modified a c u before", "modified x.key c u before")
	sameList(t, "earlier", f.Earlier)
}

func TestFilesThatGitDoesNotLookAt(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	for _, name := range []string{"assumed", "assumed gone", "skipped", "left out", "both", "seen"} {
		write(t, "1", dir, name)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	top, start := startAt(t, dir)
	git(t, dir, "update-index", "--assume-unchanged", "assumed", "assumed gone", "both")
	git(t, dir, "update-index", "--skip-worktree", "skipped", "left out", "both")
	for _, name := range []string{"assumed gone", "left out"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	write(t, "2", dir, "assumed")
	if f := filesSince(t, top, start); f.Hidden != 5 || len(f.Changed) != 0 {
		t.Errorf("got %+v", f)
	}
}

// A sparse checkout leaves out what its patterns say, and nothing else.
func TestHiddenFilesOfASparseCheckout(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	write(t, "1", dir, "in", "a")
	write(t, "1", dir, "in", "b")
	write(t, "1", dir, "out", "a")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	git(t, dir, "sparse-checkout", "set", "in")
	top, start := startAt(t, dir)
	left := 0 // git before 2.41 cannot tell, so they count
	if _, _, err := gitRunInput(context.Background(), dir, nil, "in/a\x00", "sparse-checkout", "check-rules", "-z"); err != nil {
		left = 1
	}
	if f := filesSince(t, top, start); f.Hidden != left {
		t.Errorf("%d hidden files", f.Hidden)
	}
	git(t, dir, "update-index", "--skip-worktree", "in/a")
	if err := os.Remove(filepath.Join(dir, "in", "a")); err != nil {
		t.Fatal(err)
	}
	if f := filesSince(t, top, start); f.Hidden != left+1 {
		t.Errorf("%d hidden files", f.Hidden)
	}
}

func TestHiddenFilesWithAnotherWorkTree(t *testing.T) {
	base := t.TempDir()
	dir := repo(t, base, "r")
	write(t, "1", dir, "a")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	top, start := startAt(t, dir)
	git(t, dir, "update-index", "--assume-unchanged", "a")
	write(t, "2", dir, "a")
	git(t, dir, "config", "core.worktree", base)
	if f := filesSince(t, top, start); f.Hidden != 1 {
		t.Errorf("got %+v", f)
	}
}

// A commit deletes files that stay in the checkout, where git ignores them.
func TestCommittedDeletionOfAFileThatStays(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	for _, name := range []string{"dirty", "clean"} {
		write(t, "1", dir, name)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	write(t, "2", dir, "dirty")
	top, start := startAt(t, dir)
	git(t, dir, "rm", "-q", "--cached", "dirty", "clean")
	git(t, dir, "commit", "-q", "-m", "gone")
	write(t, "dirty\nclean\n", dir, ".git", "info", "exclude")
	f := filesSince(t, top, start, "**")
	sameList(t, "changed", f.Changed, "deleted clean c", "deleted dirty c before")
	for _, r := range f.Changed {
		if !r.Kept || r.Hash == "" {
			t.Errorf("got %+v", r)
		}
	}
}

// The same without a commit, and with one that was so at the start.
func TestFileThatStaysOnlyOutOfTheIndex(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	for _, name := range []string{"before", "dirty", "clean"} {
		write(t, "1", dir, name)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	write(t, "before\ndirty\nclean\n", dir, ".git", "info", "exclude")
	git(t, dir, "rm", "-q", "--cached", "before")
	write(t, "2", dir, "dirty")
	top, start := startAt(t, dir)
	git(t, dir, "rm", "-q", "-f", "--cached", "dirty")
	git(t, dir, "rm", "-q", "--cached", "clean")
	f := filesSince(t, top, start, "**")
	sameList(t, "changed", f.Changed, "deleted clean u", "deleted dirty u before")
	sameList(t, "earlier", f.Earlier, "deleted before u before unknown")
	for _, r := range slices.Concat(f.Changed, f.Earlier) {
		if !r.Kept || r.Hash == "" {
			t.Errorf("got %+v", r)
		}
	}
}

// Settings and references that make git overlook a change.
func TestChangesThatSettingsHide(t *testing.T) {
	base := t.TempDir()
	lib := repo(t, base, "lib")
	dir := repo(t, base, "r")
	write(t, "1", dir, "a")
	// Older than the index, or git looks at the content anyway.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "a"), old, old); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "submodule", "--quiet", "add", lib, "sub")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	top, start := startAt(t, dir)
	git(t, dir, "config", "core.checkStat", "minimal")
	git(t, dir, "config", "core.trustctime", "false")
	git(t, dir, "config", "submodule.sub.ignore", "all")
	time.Sleep(1100 * time.Millisecond) // git compares whole seconds
	write(t, "2", dir, "a")             // with the same size and time
	if err := os.Chtimes(filepath.Join(dir, "a"), old, old); err != nil {
		t.Fatal(err)
	}
	git(t, filepath.Join(dir, "sub"), "commit", "-q", "--allow-empty", "-m", "x")
	f := filesSince(t, top, start, "**")
	sameList(t, "changed", f.Changed, "modified a u", "modified sub u")
	write(t, "three", dir, "a")
	git(t, dir, "add", "a")
	git(t, dir, "commit", "-q", "-m", "x")
	git(t, dir, "replace", "HEAD", "HEAD~1")
	f = filesSince(t, top, start, "**")
	sameList(t, "with a replaced commit", f.Changed, "modified a c", "modified sub u")
}

func TestFiltersOfAResult(t *testing.T) {
	userFilter(t)
	dir := repo(t, t.TempDir(), "r")
	write(t, "*.bin filter=lfs\n", dir, ".gitattributes")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "attributes")
	top, start := startAt(t, dir)
	write(t, "1", dir, "a.txt")
	if f := filesSince(t, top, start); f.Filters {
		t.Error("no file uses a filter")
	}
	write(t, "1", dir, "a.bin")
	if f := filesSince(t, top, start); !f.Filters {
		t.Error("a file uses a filter")
	}
}

func TestSubmoduleAndDirectoryReplacedByAFile(t *testing.T) {
	base := t.TempDir()
	lib := repo(t, base, "lib")
	dir := repo(t, base, "r")
	for _, name := range []string{"now", "later"} {
		git(t, dir, "submodule", "--quiet", "add", lib, name)
	}
	git(t, dir, "commit", "-q", "-m", "sub")
	write(t, "x", dir, "d", "f")
	top, start := startAt(t, dir)
	for _, name := range []string{"now", "later", "d"} {
		if err := os.Rename(filepath.Join(dir, name), filepath.Join(base, "old "+name)); err != nil {
			t.Fatal(err)
		}
		write(t, "file", dir, name)
	}
	git(t, dir, "rm", "-q", "--cached", "now")
	git(t, dir, "add", "now")
	git(t, dir, "commit", "-q", "-m", "a file", "--", "now")
	f := filesSince(t, top, start, "**")
	sameList(t, "changed", f.Changed, "modified now c", "modified later u", "added d u", "deleted d/f before")
	for _, r := range f.Changed {
		if r.State != ChangeDeleted && (r.Kind != "" || r.Hash != hashOf("file")) {
			t.Errorf("got %+v", r)
		}
	}
}

func TestFilesSinceAStartWithoutACommit(t *testing.T) {
	dir := mkdir(t, t.TempDir(), "fresh")
	git(t, dir, "init", "-q")
	write(t, "x", dir, "old")
	top, start := startAt(t, dir)
	write(t, "x", dir, "new")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "first")
	f := filesSince(t, top, start, "new")
	sameList(t, "changed", f.Changed, "added new c")
	sameList(t, "earlier", f.Earlier, "untracked old c before OUT")

	top, start = startAt(t, dir)
	git(t, dir, "checkout", "-q", "--orphan", "empty")
	git(t, dir, "rm", "-q", "-r", "--cached", ".")
	if err := os.Remove(filepath.Join(dir, "new")); err != nil {
		t.Fatal(err)
	}
	// The other one is in the checkout, but not in the repository any more.
	sameList(t, "without a commit now", filesSince(t, top, start, "**").Changed, "deleted new c", "modified old c u")
}

func TestFilesThatCannotBeCompared(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	top, start := startAt(t, dir)
	for name, tc := range map[string]struct {
		change func(*Start)
		want   string
	}{
		"start outside git": {func(s *Start) { s.Git, s.Changes = nil, nil }, NoFilesOutsideGit},
		"unknown commit":    {func(s *Start) { s.Git = &GitBase{Commit: strings.Repeat("a", 40)} }, NoFilesNoCommit},
		"not a commit ID":   {func(s *Start) { s.Git = &GitBase{Commit: "HEAD"} }, NoFilesNoCommit},
	} {
		at := start
		tc.change(&at)
		f, why, err := resultFiles(context.Background(), top, headOf(t, dir), at, nil, MaxData)
		if f != nil || why != tc.want || err != nil {
			t.Errorf("%s: %+v, %q, %v", name, f, why, err)
		}
	}
	if _, _, err := resultFiles(context.Background(), top, strings.Repeat("a", 40), start, nil, MaxData); err == nil {
		t.Error("another commit is checked out: no error")
	}
}

func TestSubmoduleInAResult(t *testing.T) {
	base := t.TempDir()
	lib := repo(t, base, "lib")
	dir := repo(t, base, "r")
	git(t, dir, "submodule", "--quiet", "add", lib, "sub")
	git(t, dir, "config", "-f", ".gitmodules", "submodule.sub.ignore", "all")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "sub")
	top, start := startAt(t, dir)
	git(t, filepath.Join(dir, "sub"), "commit", "-q", "--allow-empty", "-m", "y")
	git(t, dir, "add", "-f", "sub")
	git(t, dir, "commit", "-q", "-m", "bump")
	f := filesSince(t, top, start, "**")
	if len(f.Changed) != 1 || f.Changed[0].Kind != "submodule" || f.Changed[0].Hash != "commit:"+headOf(t, filepath.Join(dir, "sub")) {
		t.Errorf("got %+v", f)
	}
}
