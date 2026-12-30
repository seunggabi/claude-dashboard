package handoff

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// projectPath returns the directory that stands for the project of dir: the
// git common directory, which all worktrees of a repository share, or dir
// itself outside git. Symbolic links are resolved.
//
// It reads the .git files directly, so the result does not depend on GIT_*
// variables or on a git program. A broken .git is an error: falling back to
// dir would silently open another mailbox.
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
		common, err := gitCommonDir(at)
		if err != nil {
			return "", err
		}
		if common != "" {
			return realPath(common)
		}
		if at == filepath.Dir(at) {
			return dir, nil
		}
	}
}

// gitCommonDir returns the common directory of a checkout whose top is dir, or
// "" when dir is not the top of a checkout.
func gitCommonDir(dir string) (string, error) {
	gitDir := filepath.Join(dir, ".git")
	info, err := os.Stat(gitDir)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		// Worktrees and submodules: .git is a file "gitdir: <path>".
		data, err := os.ReadFile(gitDir)
		if err != nil {
			return "", err
		}
		target, ok := strings.CutPrefix(string(data), "gitdir:")
		if !ok {
			return "", fmt.Errorf("%s does not name a git directory", gitDir)
		}
		gitDir = against(dir, strings.TrimSpace(target))
	}
	if _, err := os.Lstat(filepath.Join(gitDir, "HEAD")); err != nil {
		if info.IsDir() && errors.Is(err, fs.ErrNotExist) {
			return "", nil // an unrelated .git directory; git skips it too
		}
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if errors.Is(err, fs.ErrNotExist) {
		return gitDir, nil
	}
	if err != nil {
		return "", err
	}
	return against(gitDir, strings.TrimSpace(string(data))), nil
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
