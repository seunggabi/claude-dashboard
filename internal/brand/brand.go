// Package brand holds what this program is called, now and before the rename. What an
// older version wrote or was told under the old name keeps working.
package brand

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
)

const (
	// Command is the program.
	Command = "agent9s"
	// Old is what it was called up to v0.27.1. The command still exists.
	Old = "claude-dashboard"
)

// Installed is the name to write into the configuration of other programs: the old one
// where only that can be found, as after "go install" of the old path.
func Installed() string {
	if _, err := exec.LookPath(Command); err != nil {
		if _, err := exec.LookPath(Old); err == nil {
			return Old
		}
	}
	return Command
}

// Env returns the environment variable AGENT9S_<key>, or CLAUDE_DASHBOARD_<key>.
func Env(key string) string {
	return cmp.Or(os.Getenv("AGENT9S_"+key), os.Getenv("CLAUDE_DASHBOARD_"+key))
}

// DataPath returns where item, such as "config.yaml", is below the home directory. It
// stays where it is: nothing is moved or copied, since a program of an older version
// that still runs would go on in the old place. A new item goes to ~/.agent9s, or to
// ~/.claude-dashboard for a user who has only that.
func DataPath(home, item string) string {
	now, old := filepath.Join(home, "."+Command), filepath.Join(home, "."+Old)
	for _, dir := range []string{now, old} {
		if exists(filepath.Join(dir, item)) {
			return filepath.Join(dir, item)
		}
	}
	if !exists(now) && exists(old) {
		return filepath.Join(old, item)
	}
	return filepath.Join(now, item)
}

// exists is also true for what cannot be looked at: then its user has to report the
// error, and not start again somewhere else.
func exists(path string) bool {
	_, err := os.Lstat(path)
	return !errors.Is(err, fs.ErrNotExist)
}
