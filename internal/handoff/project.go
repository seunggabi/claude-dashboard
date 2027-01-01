package handoff

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
)

// projectPath returns the directory that stands for the project of dir: the
// git common directory, which all worktrees of a repository share, or dir
// itself outside git. Symbolic links are resolved.
//
// The files in a checkout may come from someone hostile, and a .git file can
// name any directory. So a checkout joins another git directory only when that
// directory points back at the checkout. If it does not, the checkout stands
// for itself. The files are read directly: git is not run, because it would
// obey the configuration of the repository, and GIT_* variables have no effect.
func projectPath(dir string) (string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if dir, err = realPath(dir); err != nil {
		return "", err
	}
	if info, err := os.Stat(dir); err != nil {
		return "", err
	} else if !info.IsDir() {
		return "", fmt.Errorf("%w: %s is not a directory", ErrInvalid, dir)
	}
	for at := dir; ; at = filepath.Dir(at) {
		dotGit := filepath.Join(at, ".git")
		info, err := os.Lstat(dotGit)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return "", err
		case info.IsDir():
			if _, err := os.Lstat(filepath.Join(dotGit, "HEAD")); err == nil {
				return dotGit, nil // a commondir file in it is not followed
			} else if !errors.Is(err, fs.ErrNotExist) {
				return "", err
			}
			// An unrelated directory of that name; git goes on as well.
		default:
			if common := linkedGitDir(at); common != "" {
				return common, nil
			}
			return at, nil
		}
		if at == filepath.Dir(at) {
			return dir, nil
		}
	}
}

// linkedGitDir returns the common directory of the worktree or submodule at
// top, whose .git is not a directory, or "" when the git directory it names
// does not confirm that it belongs to top.
func linkedGitDir(top string) string {
	content, err := readSmall(filepath.Join(top, ".git"))
	target, ok := strings.CutPrefix(content, "gitdir:")
	if err != nil || !ok {
		return ""
	}
	gitDir, err := realPath(against(top, strings.TrimSpace(target)))
	if err != nil {
		return ""
	}
	// A linked worktree is registered at <common>/worktrees/<name>, and the
	// file gitdir there names its .git file.
	if back, err := readSmall(filepath.Join(gitDir, "gitdir")); err == nil {
		back = against(gitDir, strings.TrimSpace(back))
		common := filepath.Dir(filepath.Dir(gitDir))
		if filepath.Base(filepath.Dir(gitDir)) == "worktrees" && filepath.Base(back) == ".git" && isDir(filepath.Dir(back), top) &&
			isGitDir(common) {
			return common
		}
		return ""
	}
	// The git directory of a submodule has its checkout in core.worktree. Git
	// moves that to config.worktree when worktrees have their own settings.
	for _, name := range []string{"config", "config.worktree"} {
		config, err := readSmall(filepath.Join(gitDir, name))
		if err != nil {
			continue
		}
		if tree := coreValue(config, "worktree"); tree != "" && isDir(against(gitDir, tree), top) && isGitDir(gitDir) {
			return gitDir
		}
	}
	return ""
}

// isDir reports whether path leads to the resolved directory want.
func isDir(path, want string) bool {
	got, err := realPath(path)
	return err == nil && got == want
}

func isGitDir(path string) bool {
	_, err := os.Lstat(filepath.Join(path, "HEAD"))
	return err == nil
}

// readSmall reads a git file. A FIFO or device in its place must not block.
func readSmall(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return "", err
	} else if !info.Mode().IsRegular() {
		return "", ErrUnsafePath
	}
	const limit = 1 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && len(data) > limit {
		err = ErrTooLarge
	}
	return string(data), err
}

// git takes a boolean written without a value as true. Only for isBare: a path
// such as core.worktree stays unset then.
var valueless = regexp.MustCompile(`(?im)^([ \t]*(?:bare|worktreeConfig))[ \t\r]*(?:[#;].*)?$`)

// isBare reports whether the configuration of a git directory says that it has no
// checkout. With extensions.worktreeConfig, git keeps that in config.worktree.
func isBare(gitDir string) bool {
	isTrue := func(value string) bool {
		// A comment may follow the value.
		if i := strings.IndexAny(value, "#;"); i >= 0 {
			value = strings.TrimSpace(value[:i])
		}
		return slices.Contains([]string{"true", "yes", "on", "1"}, strings.ToLower(value))
	}
	read := func(name string) string {
		config, err := readSmall(filepath.Join(gitDir, name))
		if err != nil {
			return ""
		}
		return valueless.ReplaceAllString(config, "$1 = true")
	}
	config := read("config")
	value := coreValue(config, "bare")
	if isTrue(configValue(config, "extensions", "worktreeConfig")) {
		value = cmp.Or(coreValue(read("config.worktree"), "bare"), value)
	}
	return isTrue(value)
}

// coreValue returns a value of the section core of a git configuration, or "".
// Includes are not followed.
func coreValue(config, name string) string {
	return configValue(config, "core", name)
}

// configValue is coreValue for any section without a subsection.
func configValue(config, section, name string) string {
	var value string
	inSection := false
	for _, line := range strings.Split(config, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			inSection = strings.EqualFold(line, "["+section+"]")
			continue
		}
		key, raw, ok := strings.Cut(line, "=")
		if inSection && ok && strings.EqualFold(strings.TrimSpace(key), name) {
			value = unquote(strings.TrimSpace(raw))
		}
	}
	return value
}

// unquote removes the quotes and escapes git puts around unusual values.
func unquote(raw string) string {
	var out strings.Builder
	for i := 0; i < len(raw); i++ {
		switch {
		case raw[i] == '"':
			continue
		case raw[i] == '\\' && i+1 < len(raw):
			i++
		}
		out.WriteByte(raw[i])
	}
	return out.String()
}

func against(base, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(base, path)
}

// realPath resolves symbolic links. On macOS it also gives every part the
// spelling it has on disk: "cd ~/Work" and "cd ~/work" open the same directory
// there and must not lead to two mailboxes.
func realPath(path string) (string, error) {
	path, err := filepath.EvalSymlinks(path)
	if err != nil || runtime.GOOS != "darwin" {
		return path, err
	}
	out := "/"
	for _, part := range strings.Split(strings.Trim(path, "/"), "/") {
		out = filepath.Join(out, spelling(out, part))
	}
	return out, nil
}

// spelling returns the name under which parent lists the entry name.
func spelling(parent, name string) string {
	entries, err := os.ReadDir(parent)
	if err != nil {
		return name // not listable: keep what we were given
	}
	for _, e := range entries {
		if e.Name() == name {
			return name
		}
	}
	want, err := os.Lstat(filepath.Join(parent, name))
	if err != nil {
		return name
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && os.SameFile(info, want) {
			return e.Name()
		}
	}
	return name
}

// projectID names the mailbox of a resolved project path.
func projectID(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:8])
}
