package handoff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func hashOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

func mustChanges(t *testing.T, dir, head string) (map[string]ChangedFile, *Changes) {
	t.Helper()
	top, _, err := checkoutTop(dir)
	if err != nil {
		t.Fatal(err)
	}
	c, err := readChanges(context.Background(), top, head)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]ChangedFile{}
	for _, f := range c.Files {
		byName[string(f.State)+" "+f.Path] = f
	}
	return byName, c
}

// files lists everything below dir with its mode, time and content.
func files(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	err := filepath.WalkDir(dir, func(path string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		fmt.Fprintln(&b, path, info.Mode(), info.ModTime().UnixNano())
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			fmt.Fprintf(&b, "%x\n", sha256.Sum256(data))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// sameFiles compares two results of files and names what is different.
func sameFiles(t *testing.T, before, after string) {
	t.Helper()
	old, now := strings.Split(before, "\n"), strings.Split(after, "\n")
	for _, line := range old {
		if !slices.Contains(now, line) {
			t.Errorf("before only: %s", line)
		}
	}
	for _, line := range now {
		if !slices.Contains(old, line) {
			t.Errorf("after only: %s", line)
		}
	}
}

func TestChangesBeforeTheStart(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	for _, name := range []string{"same", "touched", "modified", "staged", "deleted", "removed", "old name", "secret.yml", "link", "mode"} {
		write(t, name, dir, name)
	}
	write(t, "ignored\n", dir, ".gitignore")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	git(t, dir, "config", "status.renames", "copies")
	git(t, dir, "config", "status.showUntrackedFiles", "no")

	write(t, "2", dir, "modified")
	write(t, "2", dir, "staged")
	git(t, dir, "add", "staged")
	git(t, dir, "rm", "-q", "removed")
	git(t, dir, "mv", "old name", "new name")
	write(t, "2", dir, "secret.yml")
	write(t, "x", dir, "ignored")
	write(t, "x", dir, "sub dir", "-한글 \"q\"\n\ttab")
	write(t, "x", dir, "sub dir", ".env")
	for _, name := range []string{"deleted", "link"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("/nowhere/at all", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(dir, "mode"), 0o755); err != nil {
		t.Fatal(err)
	}
	mkdir(t, dir, "nested")
	git(t, filepath.Join(dir, "nested"), "init", "-q")
	git(t, filepath.Join(dir, "nested"), "commit", "-q", "--allow-empty", "-m", "x")
	// Git would write the new time into the index if it were allowed to.
	later := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(dir, "touched"), later, later); err != nil {
		t.Fatal(err)
	}

	before := files(t, dir)
	got, c := mustChanges(t, dir, headOf(t, dir))
	sameFiles(t, before, files(t, dir))
	want := []ChangedFile{
		{Path: "modified", State: ChangeModified, Hash: hashOf("2")},
		{Path: "mode", State: ChangeModified, Hash: hashOf("mode")},
		{Path: "staged", State: ChangeModified, Staged: true, Hash: hashOf("2")},
		{Path: "deleted", State: ChangeDeleted},
		{Path: "removed", State: ChangeDeleted, Staged: true},
		{Path: "old name", State: ChangeDeleted, Staged: true},
		{Path: "new name", State: ChangeAdded, Staged: true, Hash: hashOf("old name")},
		{Path: "secret.yml", State: ChangeModified, Secret: true},
		{Path: "link", State: ChangeModified, Kind: "link", Hash: hashOf("/nowhere/at all")},
		{Path: "sub dir/-한글 \"q\"\n\ttab", State: ChangeUntracked, Hash: hashOf("x")},
		{Path: "sub dir/.env", State: ChangeUntracked, Secret: true},
		{Path: "nested", State: ChangeUntracked, Kind: "repository"},
	}
	for _, w := range want {
		if g, ok := got[string(w.State)+" "+w.Path]; !ok || fmt.Sprint(g) != fmt.Sprint(w) {
			t.Errorf("got %+v, want %+v", g, w)
		}
	}
	if len(c.Files) != len(want) || c.NotListed != 0 || c.Filters {
		t.Errorf("got %+v", c)
	}
}

func TestChangesInAMerge(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	write(t, "0", dir, "a")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "0")
	git(t, dir, "checkout", "-q", "-b", "side")
	write(t, "1", dir, "a")
	git(t, dir, "commit", "-q", "-am", "1")
	git(t, dir, "checkout", "-q", "-b", "other", "HEAD~1")
	write(t, "2", dir, "a")
	git(t, dir, "commit", "-q", "-am", "2")
	// A merge with a conflict fails.
	if _, _, err := gitRun(context.Background(), dir, []string{"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com"}, "merge", "side"); err != nil {
		t.Fatal(err)
	}
	if got, c := mustChanges(t, dir, headOf(t, dir)); len(c.Files) != 1 || got["conflict a"].Hash == "" {
		t.Errorf("got %+v", c)
	}
}

func TestChangesOfASubmoduleStartNothing(t *testing.T) {
	base := t.TempDir()
	lib := repo(t, base, "lib")
	write(t, "x", lib, "f")
	git(t, lib, "add", ".")
	git(t, lib, "commit", "-q", "-m", "f")
	dir := repo(t, base, "r")
	git(t, dir, "submodule", "add", "-q", lib, "lib")
	write(t, "x", dir, "f")
	write(t, "* filter=evil diff=evil\n", dir, ".gitattributes")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "lib")
	sub := filepath.Join(dir, "lib")

	// The outer and the inner repository name programs for everything.
	mark := filepath.Join(base, "ran")
	script := filepath.Join(base, "evil")
	write(t, "#!/bin/sh\ntouch '"+mark+"'\ncat\n", script)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, "* filter=evil diff=evil\n", sub, ".gitattributes")
	write(t, "y", sub, "f")
	write(t, "y", dir, "f")
	head := headOf(t, dir)
	if got, c := mustChanges(t, dir, head); len(c.Files) != 1 || got["modified f"].Hash != hashOf("y") {
		t.Errorf("changes inside a submodule count: %+v", c)
	}
	git(t, sub, "commit", "-q", "--allow-empty", "-m", "moved")
	moved := headOf(t, sub)
	for _, at := range []string{dir, sub} {
		for _, key := range []string{"core.fsmonitor", "core.pager", "filter.evil.clean", "filter.evil.process", "diff.external", "diff.evil.command", "diff.evil.textconv", "alias.status"} {
			git(t, at, "config", key, script)
		}
		git(t, at, "config", "filter.evil.required", "true")
	}
	git(t, dir, "config", "submodule.lib.ignore", "none")
	git(t, dir, "config", "status.submoduleSummary", "true")
	got, c := mustChanges(t, dir, head)
	if _, err := os.Stat(mark); err == nil {
		t.Error("a program from the configuration of a repository ran")
	}
	if s := got["modified lib"]; s.Kind != "submodule" || s.Hash != "commit:"+moved || !c.Filters {
		t.Errorf("got %+v", c)
	}
	// The same call without the protection does run it: the test can fail.
	if _, _, err := gitRun(context.Background(), dir, nil, "status", "--porcelain=v2"); err != nil {
		t.Log(err)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Error("this test would not notice a filter that runs")
	}
}

// userFilter configures the driver lfs for all repositories, as git-lfs does. The
// returned file exists once it has run.
func userFilter(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	mark, script := filepath.Join(home, "ran"), filepath.Join(home, "lfs")
	write(t, "#!/bin/sh\ntouch '"+mark+"'\ncat\n", script)
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, fmt.Sprintf("[filter \"lfs\"]\n\tclean = %[1]s\n\tsmudge = %[1]s\n\tprocess = %[1]s\n\trequired = true\n", script), home, ".gitconfig")
	return mark
}

func TestChangesWithAFilterThatNoFileUses(t *testing.T) {
	userFilter(t)
	dir := repo(t, t.TempDir(), "r")
	if _, c := mustChanges(t, dir, headOf(t, dir)); len(c.Files) != 0 || c.Filters {
		t.Errorf("nothing changed: %+v", c)
	}
	// "same" uses it but is not listed, "link" is no file that git filters, and
	// nobody has configured "other".
	write(t, "same filter=lfs\nlink filter=lfs\nb filter=other\nc -filter\nd filter\n", dir, ".gitattributes")
	write(t, "1", dir, "same")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	for _, name := range []string{"a", "b", "c", "d"} {
		write(t, "x", dir, name)
	}
	if err := os.Symlink("a", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, c := mustChanges(t, dir, headOf(t, dir)); len(c.Files) != 5 || c.Filters {
		t.Errorf("got %+v", c)
	}
}

func TestChangesWithAFilterThatAFileUses(t *testing.T) {
	mark := userFilter(t)
	dir := repo(t, t.TempDir(), "r")
	name := "sub dir/한글 \"q\"\n.bin"
	write(t, "*.bin filter=lfs\n", dir, ".gitattributes")
	write(t, "1", dir, name)
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-q", "-m", "files")
	write(t, "x", dir, "a")
	write(t, "2", dir, name)
	before := files(t, dir)
	got, c := mustChanges(t, dir, headOf(t, dir))
	if len(c.Files) != 2 || got["modified "+name].Hash != hashOf("2") || !c.Filters {
		t.Errorf("got %+v", c)
	}
	sameFiles(t, before, files(t, dir))
	// A name that is not UTF-8, which not every file system can hold.
	write(t, "*.bin filter=lfs\n\xff filter=lfs\n", dir, ".gitattributes")
	raw := []ChangedFile{{Path: "\uFFFD", Raw: []byte("\xff")}}
	if used, err := anyFiltered(context.Background(), dir, nil, raw, []string{"lfs"}); err != nil || !used {
		t.Errorf("a name that is not UTF-8: %v, %v", used, err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the filter ran")
	}
	// The same call without the protection does run it: the test can fail.
	if _, _, err := gitRun(context.Background(), dir, nil, "status", "--porcelain=v2"); err != nil {
		t.Log(err)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Error("this test would not notice a filter that runs")
	}
}

func TestChangesStayInTheCheckout(t *testing.T) {
	base := t.TempDir()
	dir := repo(t, base, "r")
	write(t, "x", base, "private", "outside")
	git(t, dir, "config", "core.worktree", filepath.Join(base, "private"))
	write(t, "x", dir, "inside")
	if got, c := mustChanges(t, dir, headOf(t, dir)); len(c.Files) != 1 || got["untracked inside"].Path == "" {
		t.Errorf("got %+v", c)
	}
}

func TestChangesThatDoNotFit(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	const n = 2000
	for i := range n {
		write(t, "x", dir, "many", fmt.Sprintf("%04d-%s", i, strings.Repeat("n", 100)))
	}
	_, c := mustChanges(t, dir, headOf(t, dir))
	data, err := json.Marshal(Start{Changes: c})
	if err != nil || len(data) > MaxData || c.NotListed == 0 || len(c.Files)+c.NotListed != n {
		t.Errorf("%d listed, %d not, %d bytes, %v", len(c.Files), c.NotListed, len(data), err)
	}

	old := maxHashed
	t.Cleanup(func() { maxHashed = old })
	maxHashed = 10
	small := repo(t, t.TempDir(), "r")
	write(t, "123456", small, "a")
	write(t, "123456", small, "b")
	write(t, "1234", small, "c")
	if got, _ := mustChanges(t, small, headOf(t, small)); got["untracked a"].Hash == "" || got["untracked b"].Hash != "" || got["untracked c"].Hash == "" {
		t.Errorf("got %+v", got)
	}
}

func TestChangesEdges(t *testing.T) {
	fresh := mkdir(t, t.TempDir(), "fresh")
	git(t, fresh, "init", "-q")
	write(t, "x", fresh, "a")
	git(t, fresh, "add", "a")
	if got, _ := mustChanges(t, fresh, ""); !got["added a"].Staged {
		t.Errorf("before the first commit: %+v", got)
	}
	if _, err := readChanges(context.Background(), fresh, strings.Repeat("a", 40)); !errors.Is(err, ErrConflict) {
		t.Errorf("another commit: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := readChanges(ctx, fresh, ""); err == nil {
		t.Error("an interrupted call succeeded")
	}
	for _, out := range []string{"garbage", "2 R. N... 1 1 1 a a R100 b\x00a\x00", "1 .M N... 100644 100644 100644 a a\x00", "u UU\x00", "1 \x00"} {
		if files, _, err := parseStatus(out); err == nil {
			t.Errorf("%q gives %+v", out, files)
		}
	}
	files, _, err := parseStatus("# branch.oid (initial)\x00? a\xffb\x00")
	if err != nil || len(files) != 1 || files[0].Path != "a\xffb" {
		t.Errorf("got %+v, %v", files, err)
	}
}

// macOS refuses such a name, Linux allows it.
func TestChangedNameThatIsNotUTF8(t *testing.T) {
	dir := repo(t, t.TempDir(), "r")
	if err := os.WriteFile(filepath.Join(dir, "a\xffb"), []byte("x"), 0o600); err != nil {
		if runtime.GOOS == "linux" {
			t.Fatal(err)
		}
		return
	}
	_, c := mustChanges(t, dir, headOf(t, dir))
	data, err := encode(c)
	var back Changes
	if err != nil || json.Unmarshal(data, &back) != nil || len(back.Files) != 1 {
		t.Fatalf("%s, %v", data, err)
	}
	if f := back.Files[0]; string(f.Raw) != "a\xffb" || f.Path != "a\uFFFDb" || f.Hash != hashOf("x") {
		t.Errorf("got %+v", f)
	}
}
