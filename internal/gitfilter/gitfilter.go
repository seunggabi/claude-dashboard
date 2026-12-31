// Package gitfilter keeps git from starting the filter drivers that the
// configuration of a repository names.
package gitfilter

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrVersion says that this git cannot be kept from running filters.
var ErrVersion = errors.New("this needs git 2.31 or newer to keep git filters from running")

// Off returns the environment that turns every filter driver off, and the names
// of the drivers. git status and git diff run them (git-lfs is one); with this
// each has empty commands, so none starts.
//
// git runs one git command in the repository and returns its output, with ok
// false for exit status 1. After any other failure, or with output that is not
// complete, it must return an error: then nothing may be run.
func Off(git func(args ...string) (out string, ok bool, err error)) (env, drivers []string, err error) {
	// Not ok means no filter at all.
	keys, _, err := git("config", "--includes", "--name-only", "-z", "--get-regexp", `^filter\.`)
	if err != nil {
		return nil, nil, fmt.Errorf("git config: could not list the filter drivers (%w)", err)
	}
	drivers = names(keys)
	if len(drivers) > 0 {
		// GIT_CONFIG_COUNT below is ignored by git before 2.31.
		version, _, _ := git("version")
		if !atLeast(version, 2, 31) {
			return nil, nil, fmt.Errorf("%w (found %q)", ErrVersion, strings.TrimSpace(version))
		}
	}
	// Passed in the environment, which keeps a key apart from its value
	// whatever characters the repository put in the driver's name.
	for _, d := range drivers {
		for _, kv := range [][2]string{{"clean", ""}, {"smudge", ""}, {"process", ""}, {"required", "false"}} {
			n := len(env) / 2
			env = append(env,
				fmt.Sprintf("GIT_CONFIG_KEY_%d=filter.%s.%s", n, d, kv[0]),
				fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", n, kv[1]))
		}
	}
	return append(env, fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(env)/2)), drivers, nil
}

// names returns the driver names in NUL-separated filter.NAME.VAR keys.
func names(keys string) []string {
	var out []string
	for _, key := range strings.Split(keys, "\x00") {
		name, ok := strings.CutPrefix(key, "filter.")
		// i == 0 is the driver with an empty name, [filter ""].
		if i := strings.LastIndex(name, "."); ok && i >= 0 && !slices.Contains(out, name[:i]) {
			out = append(out, name[:i])
		}
	}
	return out
}

// atLeast reports whether "git version X.Y..." is at least major.minor.
func atLeast(version string, major, minor int) bool {
	var x, y int
	if _, err := fmt.Sscanf(version, "git version %d.%d", &x, &y); err != nil {
		return false
	}
	return x > major || (x == major && y >= minor)
}
