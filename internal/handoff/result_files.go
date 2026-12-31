package handoff

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
)

// Reasons why the changed files of a result are not known.
const (
	NoFilesOutsideGit = "outside_git"  // at the start or now
	NoFilesNoCommit   = "start_commit" // the repository does not have the commit of the start
)

// ResultFiles compares the checkout with how it was when the work started.
type ResultFiles struct {
	Base string `json:"base,omitempty"` // the commit of the start, empty before the first one
	// Changed are the files that differ from the start, those outside the paths of
	// the design first.
	Changed []ResultFile `json:"changed"`
	// Earlier are files that were changed before the start and, as far as can be
	// told, not since.
	Earlier []ResultFile `json:"earlier"`
	// NotListed is how many more there are in both lists than there is room for.
	NotListed int `json:"not_listed,omitempty"`
	// Outside counts all files that are marked so, also those not listed.
	Outside int `json:"outside,omitempty"`
	// EarlierUnknown is how many files that were changed before the start were not
	// recorded then. They may be among Changed.
	EarlierUnknown int `json:"earlier_unknown,omitempty"`
	// Digest stands for the names and contents in both lists, also those not listed.
	Digest string `json:"digest"`
	// LastChange is the newest time of a file in Changed that is there, as the file
	// system tells it.
	LastChange time.Time `json:"last_change,omitzero"`
	// Hidden is how many files git was told not to look at (assume-unchanged,
	// skip-worktree). They are not in the lists, changed or not. A file that the
	// patterns of a sparse checkout leave out does not count.
	Hidden int `json:"hidden,omitempty"`
	// HiddenDigest stands for the names and contents of these files.
	HiddenDigest string `json:"hidden_digest,omitempty"`
	hiddenNoHash bool   // one has no hash, so it may have changed
	// Filters is as in Changes.
	Filters bool `json:"filters,omitempty"`
}

// ResultFile is one file of a result. Its content is never stored.
type ResultFile struct {
	Path string `json:"path"` // as in ChangedFile, like Raw, Kind, Hash and Secret
	Raw  []byte `json:"raw,omitempty"`
	// State is added, modified, deleted, dropped or conflict, compared with the start. In
	// ResultFiles.Earlier it is what the file was at the start.
	State  ChangeState `json:"state"`
	Kind   string      `json:"kind,omitempty"`
	Hash   string      `json:"hash,omitempty"` // of what is in the checkout now
	Secret bool        `json:"secret,omitempty"`
	// Committed is set when the commit that is checked out differs here from the
	// one of the start, Uncommitted when the checkout differs from its commit.
	Committed   bool `json:"committed,omitempty"`
	Uncommitted bool `json:"uncommitted,omitempty"`
	// Before is set when the file was changed before the start already.
	Before bool `json:"before,omitempty"`
	// Unknown is set when it cannot be told whether such a file changed since,
	// because there is no hash to compare.
	Unknown bool `json:"unknown,omitempty"`
	// Kept is set when git has the file as deleted but it is still in the checkout,
	// where git ignores it. Hash is that of the file.
	Kept bool `json:"still_in_checkout,omitempty"`
	// Outside is set when the design does not allow this file to change.
	Outside bool `json:"outside,omitempty"`
}

// treeChange is how a file differs between two commits.
type treeChange struct {
	before, after, submodule bool // it exists
}

// treeChanges compares two commits, each "" before the first one. It reads trees
// only, so no file of the checkout and no filter is involved.
func treeChanges(ctx context.Context, top, base, head string) (map[string]treeChange, error) {
	changes := map[string]treeChange{}
	if base == head {
		return changes, nil
	}
	if base == "" || head == "" {
		out, _, err := gitQuery(ctx, top, "ls-tree", "-r", "-z", "--full-tree", base+head)
		for _, entry := range splitNames(out) {
			info, name, ok := strings.Cut(entry, "\t")
			if !ok {
				return nil, errors.New("git ls-tree: unexpected output")
			}
			changes[name] = treeChange{before: base != "", after: head != "", submodule: strings.HasPrefix(info, "160000 ")}
		}
		return changes, err
	}
	// An ignored submodule of the configuration would be left out.
	out, _, err := gitQuery(ctx, top, "diff-tree", "-r", "-z", "--raw", "--no-renames", "--no-ext-diff", "--ignore-submodules=none", base, head)
	if err != nil {
		return nil, err
	}
	parts := splitNames(out)
	for i := 0; i < len(parts); i += 2 { // ":mode mode hash hash status", name
		info := strings.Fields(strings.TrimPrefix(parts[i], ":"))
		if len(info) != 5 || i+1 == len(parts) {
			return nil, errors.New("git diff-tree: unexpected output")
		}
		changes[parts[i+1]] = treeChange{before: info[4] != "A", after: info[4] != "D", submodule: info[0] == "160000" || info[1] == "160000"}
	}
	return changes, nil
}

type hiddenFile struct {
	name   string
	sparse bool // skip-worktree
}

// hiddenFiles returns the files whose changes git does not report. It reads the
// index only. env is that of listChanges.
func hiddenFiles(ctx context.Context, top string, env []string) ([]hiddenFile, error) {
	out, _, err := gitRun(ctx, top, env, "ls-files", "-v", "-z", "--full-name")
	if err != nil {
		return nil, err
	}
	var files []hiddenFile
	for _, entry := range splitNames(out) { // "H name", in lower case for assume-unchanged
		if mark, name, ok := strings.Cut(entry, " "); ok && (mark == "S" || mark == strings.ToLower(mark)) {
			files = append(files, hiddenFile{name, strings.EqualFold(mark, "s")})
		}
	}
	return files, nil
}

// notSparse returns those of the names that a sparse checkout should have, which
// are all of them when it is off or when git is too old to tell.
func notSparse(ctx context.Context, top string, env, names []string) []string {
	if len(names) == 0 {
		return nil
	}
	if on, _, err := gitRun(ctx, top, env, "config", "--type=bool", "--get", "core.sparseCheckout"); err != nil || on != "true" {
		return names
	}
	out, ok, err := gitRunInput(ctx, top, env, strings.Join(names, "\x00")+"\x00", "sparse-checkout", "check-rules", "-z")
	if err != nil || !ok {
		return names
	}
	return splitNames(out)
}

// isGone reports whether an error says that there is no such file.
func isGone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

func splitNames(out string) []string {
	if out == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
}

// changedName is all that one list of changes says about a name. A file that was
// only removed from the index has two entries, one deleted and one untracked.
type changedName struct {
	ChangedFile
	exists   bool // now
	inCommit bool // in the commit that the list compares with
}

func (c changedName) with(f ChangedFile) changedName {
	if c.Path == "" || f.State != ChangeDeleted {
		c.ChangedFile = f
	}
	c.exists = c.exists || f.State != ChangeDeleted
	c.inCommit = c.inCommit || !f.newInIndex && f.State != ChangeUntracked
	return c
}

// resultFiles lists what is different in the checkout at top, on the commit head,
// from the start. paths are those of the design. A reason instead of a list says
// why there is none. The names and hashes take at most room bytes as JSON.
func resultFiles(ctx context.Context, top, head string, start Start, paths []string, room int) (*ResultFiles, string, error) {
	if start.Git == nil || start.Changes == nil {
		return nil, NoFilesOutsideGit, nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	base := start.Git.Commit
	if base != "" {
		known := false
		if commitPattern.MatchString(base) { // it comes from a record and must not be an option
			var err error
			if _, known, err = gitQuery(ctx, top, "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
				return nil, "", err
			}
		}
		if !known {
			return nil, NoFilesNoCommit, nil
		}
	}
	committed, err := treeChanges(ctx, top, base, head)
	if err != nil {
		return nil, "", err
	}
	status, env, filters, err := listChanges(ctx, top, head)
	if err != nil {
		return nil, "", err
	}
	now := map[string]changedName{}
	for _, f := range status {
		now[f.Path] = now[f.Path].with(f)
	}
	then := map[string]changedName{}
	for _, f := range start.Changes.Files {
		name := f.Path
		if f.Raw != nil {
			name = string(f.Raw)
		}
		f.Path = name
		then[name] = then[name].with(f)
	}
	hidden, err := hiddenFiles(ctx, top, env)
	if err != nil {
		return nil, "", err
	}
	names := map[string]bool{}
	for name := range committed {
		names[name] = true
	}
	for name := range now {
		names[name] = true
	}
	for name := range then {
		names[name] = true
	}
	root, err := os.OpenRoot(top)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	list := &ResultFiles{Base: base, EarlierUnknown: start.Changes.NotListed}
	left := maxHashed
	digest := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		tree, inTree := committed[name]
		dirty, isDirty := now[name]
		old, wasDirty := then[name]
		f := ChangedFile{Path: name, Kind: old.Kind}
		if isDirty {
			f.Kind = dirty.Kind
		}
		if f.Kind == "link" { // identify finds out what it is now
			f.Kind = ""
		}
		if tree.submodule {
			f.Kind = "submodule"
		}
		existed, exists := tree.before, tree.after
		switch {
		case wasDirty:
			// It may be ignored by now, which git does not tell.
			_, err := root.Lstat(name)
			existed, exists = old.exists, !isGone(err)
		case isDirty:
			exists = dirty.exists
			if !inTree {
				existed = dirty.inCommit
			}
		}
		// Git has the file as deleted. If it is still there, git ignores it.
		gone := inTree && !tree.after
		if isDirty {
			gone = !dirty.exists && dirty.State != ChangeConflict
		}
		if gone {
			_, err := root.Lstat(name)
			exists = !isGone(err)
		}
		kept := gone && exists
		if f.State = ChangeModified; !exists {
			f.State = ChangeDeleted // identify does not look for it
		}
		if err := f.identify(ctx, root, top, &left); err != nil {
			return nil, "", err
		}
		r := ResultFile{Kind: f.Kind, Hash: f.Hash, Secret: f.Secret, Committed: inTree, Uncommitted: isDirty, Before: wasDirty}
		r.Path, r.Raw = readableName(name)
		same := false // as at the start
		if wasDirty && existed == exists {
			r.Unknown = exists && (old.Hash == "" || f.Hash == "")
			same = r.Unknown || !exists || old.Hash == f.Hash && old.Kind == f.Kind
		}
		if kept && !inTree {
			// Without a commit, it may have been so at the start, which has no hash.
			same = wasDirty && !old.exists
			r.Unknown = same
		}
		r.Kept = kept
		if inTree && (isDirty || tree.after != exists) {
			// A commit has something else, whatever is in the checkout again.
			same, r.Unknown = false, false
		}
		switch {
		case same:
			r.State = old.State
		case kept:
			r.State = ChangeDeleted
		case dirty.State == ChangeConflict:
			r.State = ChangeConflict
		case !exists && !existed:
			r.State = ChangeDropped
		case !exists:
			r.State = ChangeDeleted
		case !existed:
			r.State = ChangeAdded
		default:
			r.State = ChangeModified
		}
		if !same || r.Unknown || r.Committed {
			r.Outside = len(OutsidePaths(paths, []string{name})) > 0
		}
		if r.Outside {
			list.Outside++
		}
		fmt.Fprintf(digest, "%q %t %q %q\n", name, r.exists(), r.Kind, r.Hash)
		if info, err := root.Lstat(name); err == nil && !same && info.ModTime().After(list.LastChange) {
			list.LastChange = info.ModTime().UTC()
		}
		if same {
			list.Earlier = append(list.Earlier, r)
		} else {
			list.Changed = append(list.Changed, r)
		}
	}
	list.Digest = hex.EncodeToString(digest.Sum(nil))
	slices.SortStableFunc(list.Changed, outsideFirst)
	slices.SortStableFunc(list.Earlier, outsideFirst)
	total := len(list.Changed) + len(list.Earlier)
	if list.Changed, room, err = fitting(list.Changed, room); err != nil {
		return nil, "", err
	}
	if list.Earlier, _, err = fitting(list.Earlier, room); err != nil {
		return nil, "", err
	}
	list.NotListed = total - len(list.Changed) - len(list.Earlier)
	var missing, looked []string
	for _, f := range hidden {
		if _, err := root.Lstat(f.name); f.sparse && isGone(err) {
			missing = append(missing, f.name)
		} else {
			looked = append(looked, f.name)
		}
	}
	looked = append(looked, notSparse(ctx, top, env, missing)...)
	slices.Sort(looked)
	hiddenDigest := sha256.New()
	for _, name := range looked {
		f := ChangedFile{Path: name}
		_, err := root.Lstat(name)
		if !isGone(err) {
			if err := f.identify(ctx, root, top, &left); err != nil {
				return nil, "", err
			}
			list.hiddenNoHash = list.hiddenNoHash || f.Hash == ""
		}
		fmt.Fprintf(hiddenDigest, "%s\x00%t\x00%s\x00%s\x00", name, !isGone(err), f.Kind, f.Hash)
	}
	if list.Hidden = len(looked); list.Hidden > 0 {
		list.HiddenDigest = hex.EncodeToString(hiddenDigest.Sum(nil))
	}
	var listed []ChangedFile
	for _, f := range slices.Concat(list.Changed, list.Earlier) {
		listed = append(listed, ChangedFile{Path: f.Path, Raw: f.Raw, Kind: f.Kind})
	}
	if list.Filters, err = anyFiltered(ctx, top, env, listed, filters); err != nil {
		return nil, "", err
	}
	return list, "", nil
}

func outsideFirst(a, b ResultFile) int {
	switch {
	case a.Outside && !b.Outside:
		return -1
	case b.Outside && !a.Outside:
		return 1
	}
	return 0
}

// fitting returns the first files that fit into room bytes as JSON, and the room
// that is left; none once a file did not fit.
func fitting(files []ResultFile, room int) ([]ResultFile, int, error) {
	out := []ResultFile{}
	for _, f := range files {
		data, err := encode(f)
		if err != nil {
			return nil, 0, err
		}
		if room -= len(data); room < 0 {
			return out, 0, nil
		}
		out = append(out, f)
	}
	return out, room, nil
}
