package handoff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/seunggabi/claude-dashboard/internal/gitfilter"
)

// ChangeState is how a file differs from the commit that is checked out.
type ChangeState string

const (
	ChangeModified  ChangeState = "modified"
	ChangeAdded     ChangeState = "added"
	ChangeDeleted   ChangeState = "deleted"
	ChangeConflict  ChangeState = "conflict" // a merge has not been resolved
	ChangeUntracked ChangeState = "untracked"
	// ChangeDropped is only in a result: a file that was added since the start and
	// is gone from the checkout, but still in its commit or index.
	ChangeDropped ChangeState = "dropped"
)

// Changes are the files of a checkout that differ from its commit.
type Changes struct {
	Files []ChangedFile `json:"files"`
	// NotListed is how many more there are than one record has room for.
	NotListed int `json:"not_listed,omitempty"`
	// Filters is set when a git filter is configured for one of Files. It is not
	// run, so the file may be listed although it was not changed.
	Filters bool `json:"filters,omitempty"`
}

// ChangedFile is one of them. Its content is never stored.
type ChangedFile struct {
	Path  string      `json:"path"`          // from the top of the checkout; readable form if Raw is set
	Raw   []byte      `json:"raw,omitempty"` // the exact name when it is not UTF-8
	State ChangeState `json:"state"`
	// Staged is set when the index differs from the commit.
	Staged bool `json:"staged,omitempty"`
	// Kind is "" for a file, else "link", "submodule" or "repository" (an
	// untracked repository inside this one).
	Kind string `json:"kind,omitempty"`
	// Hash identifies what is there now: "sha256:" of a file or of the target of
	// a link, "commit:" of a submodule. It is empty when Secret is set, when
	// nothing is there, and for a file that is too large or cannot be read.
	Hash string `json:"hash,omitempty"`
	// Secret is set for a name that is excluded from attachments. Such a file is
	// not opened: the hash of a short secret would give it away.
	Secret bool `json:"secret,omitempty"`

	newInIndex bool // the commit does not have it
}

// maxHashed bounds how many bytes of files are read for one list. It is lowered
// in tests.
var maxHashed int64 = 512 << 20

// maxChanges is the room for the files in a record, as JSON.
const maxChanges = MaxData - 16*1024

// listChanges lists what differs in the checkout at top from the commit head,
// without looking at the files. It only reads: git takes no lock and does not
// refresh the index, and it starts no program that the repository names. env keeps
// the filters off, and drivers are their names: see anyFiltered.
func listChanges(ctx context.Context, top, head string) (files []ChangedFile, env, drivers []string, err error) {
	env, drivers, err = gitfilter.Off(func(args ...string) (string, bool, error) { return gitQuery(ctx, top, args...) })
	if err != nil {
		return nil, nil, nil, err
	}
	// A core.worktree in the configuration could name another directory.
	env = append(env, "GIT_WORK_TREE="+top)
	// Without renames, one is a deleted and an added file, whatever the
	// configuration says. With "dirty", git compares the commit of a submodule
	// but runs nothing inside it, where the filters would not be off.
	// The settings of -c are those that let git overlook a change: a file with the
	// size and time it had, or a new name that differs only in case.
	out, _, err := gitRun(ctx, top, env, "-c", "core.checkStat=default", "-c", "core.trustctime=true",
		"-c", "core.ignoreCase=false", "-c", "core.untrackedCache=false", "status", "--porcelain=v2", "--branch", "-z",
		"--untracked-files=all", "--no-renames", "--ignore-submodules=dirty")
	if err != nil {
		return nil, nil, nil, err
	}
	files, commit, err := parseStatus(out)
	if err != nil {
		return nil, nil, nil, err
	}
	if commit != head {
		return nil, nil, nil, fmt.Errorf("%w: the checkout moved to another commit meanwhile", ErrConflict)
	}
	return files, env, drivers, nil
}

// readChanges lists what differs in the checkout at top from the commit head, and
// what is there now.
func readChanges(ctx context.Context, top, head string) (*Changes, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	files, env, filters, err := listChanges(ctx, top, head)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(top)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	changes := &Changes{Files: []ChangedFile{}}
	room, left := maxChanges, maxHashed
	for i, f := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := f.identify(ctx, root, top, &left); err != nil {
			return nil, err
		}
		f.Path, f.Raw = readableName(f.Path)
		f.newInIndex = false // not part of the record
		data, err := encode(f)
		if err != nil {
			return nil, err
		}
		if room -= len(data); room < 0 {
			changes.NotListed = len(files) - i
			break
		}
		changes.Files = append(changes.Files, f)
	}
	changes.Filters, err = anyFiltered(ctx, top, env, changes.Files, filters)
	if err != nil {
		return nil, err
	}
	return changes, nil
}

// readableName returns the name of a file as valid text, and its exact bytes when
// that is not the same.
func readableName(name string) (path string, raw []byte) {
	if utf8.ValidString(name) {
		return name, nil
	}
	return strings.ToValidUTF8(name, "\uFFFD"), []byte(name)
}

// anyFiltered reports whether the attributes of one of the files name one of the
// filter drivers. The drivers alone say little: git-lfs sets one for all
// repositories of a user.
func anyFiltered(ctx context.Context, top string, env []string, files []ChangedFile, drivers []string) (bool, error) {
	var names strings.Builder
	for _, f := range files {
		if f.Kind != "" {
			continue // git filters only files
		}
		name := f.Path
		if f.Raw != nil {
			name = string(f.Raw)
		}
		names.WriteString(name + "\x00")
	}
	if len(drivers) == 0 || names.Len() == 0 {
		return false, nil
	}
	out, _, err := gitRunInput(ctx, top, env, names.String(), "check-attr", "-z", "--stdin", "filter")
	if err != nil {
		return false, err
	}
	// Each file has three fields: its name, "filter" and the value.
	fields := strings.Split(out, "\x00")
	for i := 2; i < len(fields); i += 3 {
		if slices.Contains(drivers, fields[i]) {
			return true, nil
		}
	}
	return false, nil
}

// parseStatus reads the output of git status --porcelain=v2 --branch -z without
// renames. commit is empty before the first one.
func parseStatus(out string) (files []ChangedFile, commit string, err error) {
	for _, line := range strings.Split(strings.TrimSuffix(out, "\x00"), "\x00") {
		kind, rest, _ := strings.Cut(line, " ")
		// The name comes last and may hold spaces.
		field := func(n int) []string {
			if parts := strings.SplitN(rest, " ", n); len(parts) == n && len(parts[0]) == 2 && parts[n-1] != "" {
				return parts
			}
			return nil
		}
		switch kind {
		case "#":
			if oid, ok := strings.CutPrefix(rest, "branch.oid "); ok && oid != "(initial)" {
				commit = oid
			}
			continue
		case "?":
			f := ChangedFile{Path: rest, State: ChangeUntracked}
			// With all untracked files listed, only a repository is a directory.
			if name, ok := strings.CutSuffix(rest, "/"); ok {
				f.Path, f.Kind = name, "repository"
			}
			files = append(files, f)
			continue
		case "1": // XY sub mH mI mW hH hI path
			if p := field(8); p != nil {
				f := ChangedFile{Path: p[7], State: ChangeModified, Staged: p[0][0] != '.', newInIndex: p[2] == "000000"}
				switch {
				case strings.Contains(p[0], "D"):
					f.State = ChangeDeleted
				case strings.Contains(p[0], "A"):
					f.State = ChangeAdded
				}
				if p[1][0] == 'S' {
					f.Kind = "submodule"
				}
				files = append(files, f)
				continue
			}
		case "u": // XY sub m1 m2 m3 mW h1 h2 h3 path
			if p := field(10); p != nil {
				files = append(files, ChangedFile{Path: p[9], State: ChangeConflict})
				continue
			}
		}
		return nil, "", errors.New("git status: unexpected output")
	}
	return files, commit, nil
}

// identify fills in what is there now under the name of the file. left is how
// many bytes may still be read.
func (f *ChangedFile) identify(ctx context.Context, root *os.Root, top string, left *int64) error {
	if f.Secret = secretName(f.Path); f.Secret || f.State == ChangeDeleted || f.Kind == "repository" {
		return nil
	}
	info, err := root.Lstat(f.Path)
	if err != nil {
		return nil // gone since, or unreadable: it is still listed, without a hash
	}
	if f.Kind == "submodule" && !info.IsDir() {
		f.Kind = "" // a file took its place
	}
	switch {
	case f.Kind == "submodule":
		sub := filepath.Join(top, f.Path)
		// Without its own .git, git would answer for the outer repository.
		if _, err := os.Lstat(filepath.Join(sub, ".git")); err != nil {
			return nil
		}
		base, err := readGitBase(sub)
		if err == nil && base.Commit != "" {
			f.Hash = "commit:" + base.Commit
		}
	case info.Mode()&fs.ModeSymlink != 0:
		f.Kind = "link"
		if target, err := os.Readlink(filepath.Join(top, f.Path)); err == nil {
			sum := sha256.Sum256([]byte(target))
			f.Hash = "sha256:" + hex.EncodeToString(sum[:])
		}
	case info.Mode().IsRegular() && info.Size() <= *left:
		hash, n, err := hashFile(ctx, root, f.Path, *left)
		*left -= n
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == nil {
			f.Hash = hash
		}
	}
	return nil
}

// hashFile reads at most limit bytes. n is how many it has read.
func hashFile(ctx context.Context, root *os.Root, name string, limit int64) (hash string, n int64, err error) {
	// It may have become a pipe, which must not be waited for.
	file, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	if info, err := file.Stat(); err != nil || !info.Mode().IsRegular() {
		return "", 0, ErrUnsafePath
	}
	sum := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return "", n, err
		}
		got, err := io.CopyN(sum, file, min(1<<20, limit-n+1))
		if n += got; n > limit {
			return "", limit, ErrTooLarge
		}
		if err == io.EOF {
			return "sha256:" + hex.EncodeToString(sum.Sum(nil)), n, nil
		}
		if err != nil {
			return "", n, err
		}
	}
}
