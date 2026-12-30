package handoff

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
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

// maxScan bounds how much of a file is read to look for a key.
const maxScan = 1 << 20

// Names that are never attached, in lower case. They are a safety net: a secret
// in a file with a harmless name is only found if it looks like one of
// secretContent. docs/handoff.md lists the rules.
var (
	secretFiles = []string{
		// environment files, examples included
		".env*", "*.env", "*.env.*", "env", "env.local", "env.*.local", "env.dev*", "env.prod*", "env.stag*", "env.test",
		// keys and key stores
		"id_rsa*", "id_dsa*", "id_ecdsa*", "id_ed25519*",
		"*.pem", "*.key", "*.p8", "*.p12", "*.pfx", "*.ppk", "*.jks", "*.keystore", "*.kdbx",
		// logins of tools
		".netrc", "_netrc", ".npmrc", ".yarnrc.yml", ".pypirc", ".git-credentials", ".pgpass", "pgpass.conf", ".my.cnf",
		".mylogin.cnf", ".htpasswd", ".vault-token", ".dockercfg", ".dockerconfigjson", ".s3cfg", ".boto", "*.token",
		"kubeconfig*", "*.kubeconfig",
		// Terraform keeps secrets in clear text
		"*.tfvars", "*.tfvars.json", "*.tfstate", "*.tfstate.*", ".terraformrc", "terraform.rc",
	}
	secretDirs  = []string{".ssh", ".gnupg", ".aws", ".kube", ".azure"}
	secretPaths = []string{".docker/config.json", ".config/gh/hosts.yml"} // the end of the path

	// A data file named after credentials or secrets, such as secrets.yml, is
	// excluded; source code and documents of that name are not.
	secretWords = []string{"credential", "secret"}
	dataFiles   = []string{"", ".json", ".yml", ".yaml", ".toml", ".ini", ".cfg", ".conf", ".properties", ".xml", ".csv", ".txt"}

	backupEnds = []string{"~", ".bak", ".old", ".orig", ".save", ".swp"}
)

// secretContent finds the first line of a private key (PEM, OpenSSH, PGP, SSH2
// and PuTTY) and the key file of a Google service account.
var secretContent = regexp.MustCompile(`(?i)-----?\s?BEGIN [A-Z0-9 ]*PRIVATE KEY|PuTTY-User-Key-File-|"type"\s*:\s*"service_account"`)

// secretName reports whether a clean path is excluded by its name.
func secretName(p string) bool {
	p = strings.ToLower(p)
	for again := true; again; {
		again = false
		for _, end := range backupEnds {
			if rest, ok := strings.CutSuffix(p, end); ok {
				p, again = rest, true
			}
		}
	}
	dirs := strings.Split(p, "/")
	base := dirs[len(dirs)-1]
	if slices.ContainsFunc(dirs, func(dir string) bool { return slices.Contains(secretDirs, dir) }) ||
		slices.ContainsFunc(secretPaths, func(end string) bool { return strings.HasSuffix("/"+p, "/"+end) }) {
		return true
	}
	// ".secrets" is a name and not an ending, and ".id_rsa" is still a key.
	plain := strings.TrimPrefix(base, ".")
	if slices.Contains(dataFiles, path.Ext(plain)) &&
		slices.ContainsFunc(secretWords, func(word string) bool { return strings.Contains(base, word) }) {
		return true
	}
	// The public half of a key pair may be attached.
	return slices.ContainsFunc(secretFiles, func(pattern string) bool {
		ok, _ := path.Match(pattern, base)
		hidden, _ := path.Match(pattern, plain)
		return ok || hidden
	}) && !(strings.HasPrefix(plain, "id_") && strings.HasSuffix(base, ".pub"))
}

// readInside reads the file at real, which resolveInside returned. The file is
// opened first. Then the path must still lead to that very file without any
// symbolic link, so a link that was put there meanwhile is not followed out of
// top or past the rules for names.
func readInside(top, real string) (string, error) {
	f, err := os.OpenFile(real, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(top, real)
	if err != nil {
		return "", err
	}
	again, err := resolveInside(top, rel)
	if err != nil {
		return "", err
	}
	named, err := os.Lstat(real)
	if err != nil {
		return "", err
	}
	if !opened.Mode().IsRegular() || again != real || !os.SameFile(opened, named) {
		return "", ErrUnsafePath
	}
	data, err := io.ReadAll(io.LimitReader(f, maxScan+1))
	if err == nil && len(data) > maxScan {
		err = ErrTooLarge
	}
	return string(data), err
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
	content, err = readInside(top, real)
	switch {
	case errors.Is(err, ErrTooLarge):
		return "", false, errors.New("the file is too large")
	case err != nil:
		return "", false, errors.New("not a file that can be read")
	}
	// Without the zero bytes a key in UTF-16 is found as well.
	if secretContent.Match(bytes.ReplaceAll([]byte(content), []byte{0}, nil)) {
		return "", true, nil
	}
	if !utf8.ValidString(content) {
		return "", false, errors.New("not a UTF-8 text file")
	}
	return content, false, nil
}
