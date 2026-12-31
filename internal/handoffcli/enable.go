package handoffcli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/seunggabi/claude-dashboard/internal/brand"
	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

// openHere opens the mailbox of the current directory.
func openHere() (*handoff.Store, error) {
	dir, err := os.Getwd()
	name := dir
	if err == nil {
		_, err = os.Stat(dir) // macOS still names a directory that was removed
	} else {
		name = os.Getenv("PWD") // the shell may still know it
	}
	if errors.Is(err, fs.ErrNotExist) {
		if name == "" {
			name = "its name is not known"
		}
		return nil, NotFound("the current directory was removed (%s): go to a checkout that exists with cd and run this again; if it was a git worktree with unfinished work, the user can add it again at the same path", cell(name))
	}
	if err != nil {
		return nil, err
	}
	return openStore(dir)
}

// openStore opens the mailbox of the project that holds dir. It writes nothing.
// An empty or relative dir is refused: it would mean the current directory,
// which has nothing to do with a session whose directory is not known.
func openStore(dir string) (*handoff.Store, error) {
	if !filepath.IsAbs(dir) {
		return nil, Invalid("%q is not an absolute directory", dir)
	}
	// config.ConfigPath goes on without a home directory; a mailbox must not end
	// up in the current one.
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return handoff.Open(brand.DataPath(home, "handoff"), dir)
}

// openEnabled opens the mailbox of the current directory for a command that
// works only after "handoff enable".
func openEnabled() (*handoff.Store, error) {
	s, err := openHere()
	if err != nil {
		return nil, err
	}
	on, err := s.Enabled()
	if err != nil {
		return nil, err
	}
	if !on {
		return nil, Refused("%v (%s): the user can turn it on with \"agent9s handoff enable\"", handoff.ErrNotEnabled, s.ProjectPath())
	}
	return s, nil
}

func runEnable(in invocation) (result, error)  { return setEnabled(in, true) }
func runDisable(in invocation) (result, error) { return setEnabled(in, false) }

func setEnabled(in invocation, on bool) (result, error) {
	if err := noArgs(in); err != nil {
		return result{}, err
	}
	who, err := currentActor(in.ctx)
	if err != nil {
		return result{}, err
	}
	if !who.user {
		return result{}, userOnly("turn handoff on or off")
	}
	s, err := openHere()
	if err != nil {
		return result{}, err
	}
	change, word := s.Disable, "off"
	if on {
		change, word = s.Enable, "on"
	}
	if err := change(); err != nil {
		return result{}, err
	}
	return result{
		data: map[string]any{"project": s.ProjectID(), "path": s.ProjectPath(), "enabled": on},
		text: func(w io.Writer) { fmt.Fprintf(w, "Handoff is %s for %s\n", word, cell(s.ProjectPath())) },
	}, nil
}
