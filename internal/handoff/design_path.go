package handoff

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

var (
	errOutside = errors.New("the path leaves the repository")
	errGitDir  = errors.New("the path is inside .git")
)

// cleanPath checks a path that a design names and returns it without "." and
// empty parts; "" is the top of the repository. Its errors do not quote the
// path.
func cleanPath(path string) (string, error) {
	switch {
	case path == "":
		return "", errors.New("the path is empty")
	case len(path) > 1024:
		return "", errors.New("the path is too long")
	case strings.Contains(path, `\`):
		return "", errors.New("the path has a backslash; use /")
	case strings.ContainsFunc(path, unicode.IsControl):
		return "", errors.New("the path has a control character")
	case path[0] == '/' || path[0] == '~':
		return "", errors.New("the path is not relative to the top of the repository")
	}
	var parts []string
	for _, part := range strings.Split(path, "/") {
		switch {
		case part == "" || part == ".":
			continue
		case part == "..":
			return "", errOutside
		case strings.EqualFold(part, ".git"):
			return "", errGitDir
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, "/"), nil
}

// resolveInside follows the symbolic links in a clean path below top, which is
// resolved itself, and returns where it leads. It refuses a link that leads out
// of top, into .git, or nowhere. The end of the path need not exist.
func resolveInside(top, path string) (string, error) {
	at := top
	parts := strings.Split(path, "/")
	for i, part := range parts {
		next := filepath.Join(at, part)
		info, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			return filepath.Join(append([]string{at}, parts[i:]...)...), nil
		}
		if err != nil {
			return "", errors.New("the path cannot be checked")
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			if next, err = realPath(next); err != nil {
				return "", errors.New("a symbolic link in the path leads nowhere")
			}
			rel, err := filepath.Rel(top, next)
			if err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
				return "", errOutside
			}
			if _, err := cleanPath(rel); err == errGitDir {
				return "", errGitDir
			}
		}
		at = next
	}
	return at, nil
}

// checkPaths tests the paths of a design against the files of the checkout. Of
// a pattern, the part before the first wildcard is tested.
func (d designText) checkPaths(top string) []Problem {
	var problems []Problem
	for i, path := range d.paths {
		if at := strings.IndexAny(path, "*?"); at >= 0 {
			path = path[:strings.LastIndex(path[:at], "/")+1]
			path = strings.TrimSuffix(path, "/")
		}
		if path == "" {
			continue
		}
		if _, err := resolveInside(top, path); err != nil {
			problems = append(problems, Problem{d.pathLines[i], SectionFiles, err.Error()})
		}
	}
	return problems
}

// OutsidePaths returns the files that a design with these paths does not allow
// to change. Files are relative to the top of the repository with slashes, as
// git prints them.
//
// A path allows itself and everything below it. In a path, * stands for any
// characters of one name, ? for one of them, and a name that is only ** for any
// number of directories, also none. Everything else, brackets included, stands
// for itself. Upper and lower case differ.
func OutsidePaths(paths, files []string) []string {
	patterns := make([]*regexp.Regexp, len(paths))
	for i, p := range paths {
		patterns[i] = pathPattern(p)
	}
	var out []string
	for _, file := range files {
		// Git never prints a name that is not local and clean.
		if !filepath.IsLocal(file) || path.Clean(file) != file || file == "." ||
			!slices.ContainsFunc(patterns, func(re *regexp.Regexp) bool { return re.MatchString(file) }) {
			out = append(out, file)
		}
	}
	return out
}

func pathPattern(path string) *regexp.Regexp {
	var b strings.Builder
	parts := strings.Split(path, "/")
	for i, part := range parts {
		last := i == len(parts)-1
		switch {
		case part == "**" && last:
			b.WriteString(`.+`)
			continue
		case part == "**":
			b.WriteString(`(?:[^/]+/)*`)
			continue
		}
		part = regexp.QuoteMeta(part)
		part = strings.ReplaceAll(part, `\*`, `[^/]*`)
		b.WriteString(strings.ReplaceAll(part, `\?`, `[^/]`))
		if !last {
			b.WriteByte('/')
		}
	}
	return regexp.MustCompile(`^(?s:` + b.String() + `(?:/.*)?)$`)
}
