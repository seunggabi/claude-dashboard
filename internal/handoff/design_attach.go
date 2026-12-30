package handoff

import (
	"bytes"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Attachment is a text file that goes along with a design version, as it was
// when the version was saved.
type Attachment struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// maxAttached is the room for all attachments of a version, as JSON. The rest of
// MaxData is for the other data of the version, which stays far below it.
const maxAttached = MaxData - 16*1024

// Names that are never attached, in lower case. An environment file is
// recognised by any name around ".env", examples included.
var (
	secretFiles = []string{
		".env*", "*.env", "*.env.*",
		"id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*",
		"*.pem", "*.key", "*.p8", "*.p12", "*.pfx", "*.ppk", "*.jks", "*.keystore", "*.kdbx",
		".netrc", ".npmrc", ".pypirc", ".git-credentials",
	}
	secretDirs = []string{".ssh", ".gnupg", ".aws"}
)

// privateKey finds the first line of a private key: PEM, OpenSSH, PGP, SSH2 and
// PuTTY.
var privateKey = regexp.MustCompile(`(?i)-----?\s?BEGIN [A-Z0-9 ]*PRIVATE KEY|PuTTY-User-Key-File-`)

// secretName reports whether a clean path is excluded by its name.
func secretName(p string) bool {
	parts := strings.Split(strings.ToLower(p), "/")
	base := parts[len(parts)-1]
	for _, dir := range parts {
		if slices.Contains(secretDirs, dir) {
			return true
		}
	}
	// The public half of a key pair may be attached.
	return slices.ContainsFunc(secretFiles, func(pattern string) bool {
		ok, _ := path.Match(pattern, base)
		return ok
	}) && !(strings.HasPrefix(base, "id_") && strings.HasSuffix(base, ".pub"))
}

// attach reads the files to attach below top. Private keys and environment
// files are left out, and only their paths are returned: one that is known by
// its name is not even opened.
func attach(top string, names []string) (attached []Attachment, excluded []string, problems []Problem) {
	room := maxAttached
	fits := func(name string, v any) bool {
		data, err := encode(v)
		if err != nil || len(data) > room {
			problems = append(problems, Problem{Reason: fmt.Sprintf("attachment %q: too large, all attachments together have room for %d bytes", name, maxAttached)})
			return false
		}
		room -= len(data)
		return true
	}
	for _, name := range names {
		content, secret, err := readAttachment(top, name)
		clean, _ := cleanPath(name)
		switch {
		case err != nil:
			// The name comes from the command line, not from the design.
			problems = append(problems, Problem{Reason: fmt.Sprintf("attachment %q: %v", name, err)})
		case secret && !slices.Contains(excluded, clean):
			if fits(name, clean) {
				excluded = append(excluded, clean)
			}
		case !secret && !slices.ContainsFunc(attached, func(a Attachment) bool { return a.Path == clean }):
			if a := (Attachment{clean, content}); fits(name, a) {
				attached = append(attached, a)
			}
		}
	}
	return attached, excluded, problems
}

func readAttachment(top, name string) (content string, secret bool, err error) {
	clean, err := cleanPath(name)
	if err != nil {
		return "", false, err
	}
	if clean == "" {
		return "", false, errors.New("not a file")
	}
	if secretName(clean) {
		return "", true, nil
	}
	real, err := resolveInside(top, clean)
	if err != nil {
		return "", false, err
	}
	// A harmless name may be a link to a secret file.
	if rel, err := filepath.Rel(top, real); err != nil || secretName(rel) {
		return "", true, nil
	}
	content, err = readSmall(real)
	switch {
	case errors.Is(err, ErrTooLarge):
		return "", false, errors.New("the file is too large")
	case err != nil:
		return "", false, errors.New("not a file that can be read")
	}
	// Without the zero bytes a key in UTF-16 is found as well.
	if privateKey.Match(bytes.ReplaceAll([]byte(content), []byte{0}, nil)) {
		return "", true, nil
	}
	if !utf8.ValidString(content) {
		return "", false, errors.New("not a UTF-8 text file")
	}
	return content, false, nil
}
