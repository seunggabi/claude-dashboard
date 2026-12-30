package gitfilter

import (
	"errors"
	"strings"
	"testing"
)

func TestNames(t *testing.T) {
	got := names("filter.lfs.clean\x00filter.lfs.process\x00filter.a.b.smudge\x00filter..clean\x00filter.x\x00other.k\x00")
	if strings.Join(got, "|") != "lfs|a.b|" {
		t.Errorf("names = %q, want [lfs a.b \"\"]", got)
	}
	for version, want := range map[string]bool{
		"git version 2.56.1": true, "git version 2.31.0": true, "git version 3.0.0": true,
		"git version 2.30.9": false, "git version 2.39.5 (Apple Git-154)": true, "": false, "nonsense": false,
	} {
		if atLeast(version, 2, 31) != want {
			t.Errorf("atLeast(%q) != %v", version, want)
		}
	}
}

func TestOff(t *testing.T) {
	git := func(keys, version string, err error) func(...string) (string, bool, error) {
		return func(args ...string) (string, bool, error) {
			if args[0] == "version" {
				return version, true, nil
			}
			return keys, keys != "", err
		}
	}
	if env, drivers, err := Off(git("", "", nil)); err != nil || len(drivers) != 0 || strings.Join(env, " ") != "GIT_CONFIG_COUNT=0" {
		t.Errorf("no filter: %q, %q, %v", env, drivers, err)
	}
	env, _, err := Off(git("filter.a=b.clean\x00", "git version 2.40.0", nil))
	if err != nil || len(env) != 9 || env[0] != "GIT_CONFIG_KEY_0=filter.a=b.clean" || env[8] != "GIT_CONFIG_COUNT=4" {
		t.Errorf("one filter: %q, %v", env, err)
	}
	if _, _, err := Off(git("filter.a.clean\x00", "git version 2.30.0", nil)); !errors.Is(err, ErrVersion) {
		t.Errorf("an old git: %v", err)
	}
	if _, _, err := Off(git("filter.a.clean\x00", "git version 2.40.0", errors.New("cut"))); err == nil {
		t.Error("an incomplete list was used")
	}
}
