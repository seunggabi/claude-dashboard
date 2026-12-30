package handoff

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	dir := filepath.Join(parts...)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func repo(t *testing.T, parts ...string) string {
	t.Helper()
	dir := mkdir(t, parts...)
	git(t, dir, "init", "-q")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", "x")
	return dir
}

func mailboxOf(t *testing.T, dir string) string {
	t.Helper()
	path, err := projectPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	return projectID(path)
}

func TestProjectIdentity(t *testing.T) {
	base := t.TempDir()
	one := repo(t, base, "one", "app")
	two := repo(t, base, "two", "app") // same name, other repository
	id := func(dir string) string { return mailboxOf(t, dir) }

	git(t, one, "worktree", "add", "-q", filepath.Join(base, "wt"))
	git(t, base, "clone", "-q", "--bare", one, "bare.git")
	git(t, filepath.Join(base, "bare.git"), "worktree", "add", "-q", filepath.Join(base, "bare-wt"), "-b", "w")
	git(t, two, "submodule", "add", "-q", one, "sub")
	if err := os.Symlink(one, filepath.Join(base, "alias")); err != nil {
		t.Fatal(err)
	}
	same := map[string][2]string{
		"subdirectory":         {one, mkdir(t, one, "a", "b")},
		"worktree":             {one, filepath.Join(base, "wt")},
		"below a worktree":     {one, mkdir(t, base, "wt", "c")},
		"symbolic link":        {one, filepath.Join(base, "alias")},
		"worktree of bare":     {filepath.Join(base, "bare.git"), filepath.Join(base, "bare-wt")},
		"unrelated .git below": {one, filepath.Dir(mkdir(t, one, "d", ".git"))},
	}
	if runtime.GOOS == "darwin" {
		if _, err := os.Stat(filepath.Join(base, "ONE")); err == nil {
			same["other case"] = [2]string{one, filepath.Join(base, "ONE", "App")}
		}
	}
	for name, d := range same {
		if id(d[0]) != id(d[1]) {
			t.Errorf("%s: two mailboxes, want one", name)
		}
	}
	plain := mkdir(t, base, "plain")
	different := []string{one, two, filepath.Join(two, "sub"), plain, mkdir(t, plain, "x")}
	seen := map[string]string{}
	for _, dir := range different {
		if other, ok := seen[id(dir)]; ok {
			t.Errorf("%s and %s share a mailbox", dir, other)
		}
		seen[id(dir)] = dir
	}
	if got := id(one); len(got) != 16 || !ValidID(got) {
		t.Errorf("project ID %q", got)
	}
}

func TestProjectIgnoresGitEnvironment(t *testing.T) {
	base := t.TempDir()
	one, two := repo(t, base, "one"), repo(t, base, "two")
	want := mailboxOf(t, one)
	t.Setenv("GIT_DIR", filepath.Join(two, ".git"))
	if got := mailboxOf(t, one); got != want {
		t.Error("GIT_DIR changed the project")
	}
}

func TestBrokenGitFileIsAnError(t *testing.T) {
	for _, content := range []string{"gitdir: /does/not/exist\n", "garbage"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".git"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if path, err := projectPath(dir); err == nil {
			t.Errorf("%q: found %s", content, path)
		}
	}
}
