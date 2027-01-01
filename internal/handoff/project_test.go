package handoff

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	// Commands such as commit start "git maintenance run --auto --detach", which
	// still removes its lock from .git/objects when the command has returned. A test
	// that compares .git before and after would blame that on this program.
	cmd := exec.Command("git", append([]string{"-c", "maintenance.auto=false", "-c", "gc.auto=0", "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir(), "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestGitLeavesNothingRunning(t *testing.T) {
	trace := filepath.Join(t.TempDir(), "trace")
	t.Setenv("GIT_TRACE", trace)
	repo(t, t.TempDir(), "r")
	out, err := os.ReadFile(trace)
	if err != nil {
		t.Fatal(err)
	}
	if text := string(out); !strings.Contains(text, "commit") || strings.Contains(text, "git maintenance") || strings.Contains(text, "git gc") {
		t.Errorf("git started:\n%s", text)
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
	return projectID(mailboxPath(t, dir))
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

// write creates a file, with the directories above it.
func write(t *testing.T, content string, parts ...string) {
	t.Helper()
	path := filepath.Join(parts...)
	mkdir(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestProjectFollowsRealGitLinks(t *testing.T) {
	base := t.TempDir()
	one, two := repo(t, base, "one"), repo(t, base, "two")
	at := func(name string) string { return filepath.Join(base, name) }

	git(t, one, "worktree", "add", "-q", at("wt"))
	if err := os.Rename(at("wt"), at("moved")); err != nil {
		t.Fatal(err)
	}
	if mailboxOf(t, at("moved")) == mailboxOf(t, one) {
		t.Error("a moved worktree is joined before git worktree repair")
	}
	git(t, one, "worktree", "repair", at("moved"))
	if mailboxOf(t, at("moved")) != mailboxOf(t, one) {
		t.Error("a repaired worktree has its own mailbox")
	}

	// A name that git has to quote in the configuration.
	git(t, two, "submodule", "add", "-q", one, "sub;# x")
	sub := filepath.Join(two, "sub;# x")
	path := mailboxPath(t, sub)
	if want := filepath.Join(mailboxPath(t, two), "modules", "sub;# x"); path != want {
		t.Errorf("submodule: %s, want %s", path, want)
	}
	git(t, sub, "worktree", "add", "-q", at("subwt"))
	if mailboxOf(t, at("subwt")) != mailboxOf(t, sub) {
		t.Error("the worktree of a submodule has its own mailbox")
	}
	git(t, sub, "sparse-checkout", "set", "x") // moves core.worktree
	if mailboxOf(t, at("subwt")) != mailboxOf(t, sub) {
		t.Error("worktree settings changed the mailbox of a submodule")
	}
}

func mailboxPath(t *testing.T, dir string) string {
	t.Helper()
	path, err := projectPath(dir)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// A checkout with hostile content must get a mailbox of its own.
func TestUnconfirmedGitDirIsNotJoined(t *testing.T) {
	base := t.TempDir()
	victim := repo(t, base, "victim")
	git(t, victim, "worktree", "add", "-q", filepath.Join(base, "wt"))
	git(t, victim, "submodule", "add", "-q", repo(t, base, "lib"), "sub")
	victimGit := filepath.Join(victim, ".git")
	for name, make := range map[string]func(dir string){
		"git directory":  func(dir string) { write(t, "gitdir: "+victimGit+"\n", dir, ".git") },
		"relative":       func(dir string) { write(t, "gitdir: ../victim/.git\n", dir, ".git") },
		"worktree":       func(dir string) { write(t, "gitdir: "+victimGit+"/worktrees/wt\n", dir, ".git") },
		"submodule":      func(dir string) { write(t, "gitdir: "+victimGit+"/modules/sub\n", dir, ".git") },
		"missing target": func(dir string) { write(t, "gitdir: /does/not/exist\n", dir, ".git") },
		"garbage":        func(dir string) { write(t, "garbage", dir, ".git") },
		"huge":           func(dir string) { write(t, "gitdir: "+victimGit+strings.Repeat("\n", 2<<20), dir, ".git") },
		"own registration": func(dir string) {
			// Everything the checkout can bring along points at the victim.
			fake := filepath.Join(dir, "x", "worktrees", "y")
			write(t, filepath.Join(dir, ".git"), fake, "gitdir")
			write(t, victimGit, fake, "commondir")
			write(t, "ref: x", fake, "HEAD")
			write(t, "gitdir: x/worktrees/y", dir, ".git")
		},
		"commondir": func(dir string) {
			write(t, "ref: x", dir, ".git", "HEAD")
			write(t, victimGit, dir, ".git", "commondir")
		},
		"symbolic link": func(dir string) {
			if err := os.Symlink(victimGit, filepath.Join(dir, ".git")); err != nil {
				t.Fatal(err)
			}
		},
		"FIFO": func(dir string) {
			if err := syscall.Mkfifo(filepath.Join(dir, ".git"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"FIFO in target": func(dir string) {
			write(t, "gitdir: x", dir, ".git")
			if err := syscall.Mkfifo(filepath.Join(mkdir(t, dir, "x"), "gitdir"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := mkdir(t, base, strings.ReplaceAll(name, " ", "-"))
			make(dir)
			real, err := realPath(dir)
			if err != nil {
				t.Fatal(err)
			}
			got := mailboxPath(t, mkdir(t, dir, "below"))
			want := real
			if name == "commondir" { // a plain repository but for that file
				want = filepath.Join(real, ".git")
			}
			if got != want {
				t.Errorf("project %s, want %s", got, want)
			}
		})
	}
}

// Layouts in which the git directory does not name its checkout: the top
// directory stands for itself, while linked worktrees share the git directory.
// ProjectPath tells which one a mailbox belongs to, also before Enable.
func TestLayoutsWithTwoMailboxes(t *testing.T) {
	base := t.TempDir()
	at := func(parts ...string) string { return filepath.Join(append([]string{base}, parts...)...) }
	source := repo(t, base, "source")

	git(t, mkdir(t, base, "separate"), "init", "-q", "--separate-git-dir", at("separate.git"))
	git(t, at("separate"), "commit", "-q", "--allow-empty", "-m", "x")
	git(t, base, "clone", "-q", "--bare", source, filepath.Join(mkdir(t, base, "bare"), ".bare"))
	write(t, "gitdir: ./.bare\n", base, "bare", ".git")
	repo(t, base, "link")
	if err := os.Rename(at("link", ".git"), at("link.git")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(at("link.git"), at("link", ".git")); err != nil {
		t.Fatal(err)
	}
	for top, gitDir := range map[string]string{
		at("separate"): at("separate.git"),
		at("bare"):     at("bare", ".bare"),
		at("link"):     at("link.git"),
	} {
		git(t, top, "worktree", "add", "-q", top+"-wt", "-b", "w")
		for dir, want := range map[string]string{top: top, top + "-wt": gitDir} {
			want, err := realPath(want)
			if err != nil {
				t.Fatal(err)
			}
			if got := openAt(t, t.TempDir(), dir).ProjectPath(); got != want {
				t.Errorf("%s: project path %s, want %s", dir, got, want)
			}
		}
	}
}

// git takes a boolean written without a value as true; other keys are not booleans.
func TestIsBareWithoutAValue(t *testing.T) {
	for name, c := range map[string]struct {
		config, worktree string
		want             bool
	}{
		"bare":                 {config: "[core]\n\tbare\n", want: true},
		"with comment":         {config: "[core]\r\n\tBare # yes\r\n"},
		"CRLF and case":        {config: "[core]\r\n\tBare\r\n", want: true},
		"last line wins":       {config: "[core]\n\tbare\n\tbare = false\n"},
		"other section":        {config: "[other]\n\tbare\n"},
		"worktreeConfig":       {config: "[extensions]\n\tworktreeConfig\n", worktree: "[core]\n\tbare = true\n", want: true},
		"bare in the worktree": {config: "[extensions]\n\tworktreeConfig\n[core]\n\tbare = false\n", worktree: "[core]\n\tbare\n", want: true},
	} {
		dir := t.TempDir()
		write(t, c.config, dir, "config")
		write(t, c.worktree, dir, "config.worktree")
		if got := isBare(dir); got != c.want {
			t.Errorf("%s: isBare = %v", name, got)
		}
	}
	// A path without a value stays unset: where the mailbox is must not change.
	if got := coreValue("[core]\n\tworktree\n", "worktree"); got != "" {
		t.Errorf("worktree = %q", got)
	}
}
