package handoff

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"unicode/utf16"
)

func TestSecretNames(t *testing.T) {
	for _, name := range []string{
		".env", ".ENV", "app/.env.local", ".env.example", ".envrc", ".env~", "prod.env", "prod.env.bak", "id_rsa", "ID_RSA.bak", "k/id_ed25519",
		"id_ed25519_sk", "server.KEY", "cert.pem", "a.p12", "a.pfx", "a.p8", "a.ppk", "a.jks", ".npmrc", ".netrc", ".SSH/config", ".aws/credentials",
		"credentials.json", "Credentials.YAML", "client_secret_1.apps.json", "credentials", ".cargo/credentials.toml", "secrets.yml", "app/secret.txt",
		".pgpass", ".docker/config.json", "x/.docker/config.json", ".kube/config", "kubeconfig", "prod.kubeconfig", ".htpasswd", ".vault-token",
		"prod.tfvars", "prod.auto.tfvars.json", "terraform.tfstate", "terraform.tfstate.backup", "env.local", "env.prod.local", "env.production",
		".pypirc", ".git-credentials", "a.keystore", "a.kdbx", "credentials.json.bak", "server.key.old~", ".yarnrc.yml",
		".secrets", ".secret", ".credentials", ".secrets.bak", ".SECRETS", ".token", "api.token", ".secrets.yml", ".id_rsa", ".kubeconfig", ".pgpass.conf",
		".terraform.rc", ".key", ".pem", ".tfvars", ".credentials.json.swp",
	} {
		if !secretName(name) {
			t.Errorf("%s may be attached", name)
		}
	}
	for _, name := range []string{"env.go", "environment.md", "docs/env/a.md", "id_rsa.pub", "key.go", "keys.md", "pem.txt", "secrets.go", "credentials.md", "docker/config.json", ".docker/Dockerfile", "env.d.ts", "main.tf", "config.json", ".secrets.go", ".gitignore", ".id_rsa.pub", "token.go"} {
		if secretName(name) {
			t.Errorf("%s is excluded", name)
		}
	}
}

func TestSecretFilesAreNotAttached(t *testing.T) {
	s, dir := designStore(t)
	begin := "-----BEGIN "
	write(t, "내용\r\n", dir, "docs", "note.md")
	write(t, "TOKEN=hunter2\n", dir, ".Env.Local")
	write(t, "hunter2\n", dir, "id_rsa")
	write(t, "a\n"+strings.Repeat("x\n", 40000)+begin+"RSA PRIVATE KEY-----\nhunter2\n", dir, "notes.txt")
	write(t, begin+"openssh private key-----\nhunter2\n", dir, "lower.txt")
	write(t, begin+"PGP PRIVATE KEY BLOCK-----\nhunter2\n", dir, "pgp.asc")
	write(t, "---- BEGIN SSH2 ENCRYPTED PRIVATE KEY ----\nhunter2\n", dir, "ssh2")
	write(t, "PuTTY-User-Key-File-3: ssh-ed25519\nhunter2\n", dir, "putty.txt")
	write(t, begin+"PUBLIC KEY-----\nabc\n", dir, "public.txt")
	wide := []byte{0xff, 0xfe}
	for _, u := range utf16.Encode([]rune(begin + "PRIVATE KEY-----\nhunter2\n")) {
		wide = append(wide, byte(u), byte(u>>8))
	}
	write(t, string(wide), dir, "wide.txt")
	write(t, `{"type" : "service_account", "client_email": "hunter2"}`, dir, "account.json")
	if err := os.Symlink(".Env.Local", filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	secrets := []string{".Env.Local", "id_rsa", "notes.txt", "lower.txt", "pgp.asc", "ssh2", "putty.txt", "wide.txt", "account.json", "link.txt", "gone/.env"}
	v, err := s.SaveDesign(DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"c"}),
		Attach: append([]string{"docs/note.md", "./docs//note.md", "public.txt", "./id_rsa"}, secrets...)})
	if err != nil {
		t.Fatal(err)
	}
	if want := []Attachment{{"docs/note.md", "내용\r\n"}, {"public.txt", begin + "PUBLIC KEY-----\nabc\n"}}; !reflect.DeepEqual(v.Attachments, want) {
		t.Errorf("attached %+v", v.Attachments)
	}
	want := append([]string{"id_rsa", ".Env.Local"}, secrets[2:]...)
	if !reflect.DeepEqual(v.Excluded, want) {
		t.Errorf("excluded %q, want %q", v.Excluded, want)
	}
	data, err := os.ReadFile(logFile(t, s, v.ID))
	if err != nil || strings.Contains(string(data), "hunter2") {
		t.Errorf("a secret is in the record (%v)", err)
	}
}

func TestAttachmentsThatCannotBeRead(t *testing.T) {
	s, dir := designStore(t)
	out := t.TempDir()
	write(t, "x", out, "x.txt")
	if err := os.Symlink(filepath.Join(out, "x.txt"), filepath.Join(dir, "out.txt")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	write(t, "\xff\x00", dir, "binary")
	write(t, strings.Repeat("x", 1<<20+1), dir, "huge")
	mkdir(t, dir, "folder")
	names := []string{"out.txt", "fifo", "binary", "huge", "folder", "gone.txt", "../x", "/etc/hosts", ".git/config", "."}
	in := DesignInput{From: designer, Dir: dir, Body: "", Attach: names}
	_, err := s.SaveDesign(in)
	p := problemsOf(t, err)
	if len(p) != len(designSections)+len(names) {
		t.Errorf("got %v", err)
	}
	for _, name := range names {
		if !strings.Contains(err.Error(), `attachment "`+name+`"`) {
			t.Errorf("%s is not reported", name)
		}
	}
	if n := len(mustState(t, s).Records); n != 0 {
		t.Errorf("%d records", n)
	}
}

// resolveInside has done its work, and then the path changes.
func TestPathThatChangesBeforeItIsRead(t *testing.T) {
	top, err := realPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	write(t, "hunter2", out, "a.txt")
	write(t, "hunter2", top, "secrets", "a.txt")
	write(t, "fine", top, "real", "a.txt")
	for name, target := range map[string]string{"out": out, "in": "secrets"} {
		if err := os.Symlink(target, filepath.Join(top, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("real/a.txt", filepath.Join(top, "last.txt")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"out/a.txt", "in/a.txt", "last.txt", "real"} {
		if got, err := readInside(top, filepath.Join(top, path)); err == nil {
			t.Errorf("%s: read %q", path, got)
		}
	}
	if got, err := readInside(top, filepath.Join(top, "real/a.txt")); err != nil || got != "fine" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestAttachmentsThatDoNotFit(t *testing.T) {
	s, dir := designStore(t)
	write(t, strings.Repeat("x", MaxData), dir, "big.txt")
	write(t, strings.Repeat("\x01", MaxData/6), dir, "escaped.txt") // six bytes each as JSON
	write(t, strings.Repeat("x", maxAttached/2), dir, "half.txt")
	write(t, strings.Repeat("x", maxAttached/2), dir, "other.txt")
	in := DesignInput{From: designer, Dir: dir, Body: designBody("g", []string{"a"}, []string{"c"}), Attach: []string{"big.txt", "half.txt", "other.txt", "escaped.txt"}}
	_, err := s.SaveDesign(in)
	if p := problemsOf(t, err); len(p) != 3 {
		t.Errorf("got %v", p)
	}
	for _, name := range []string{"big.txt", "other.txt", "escaped.txt"} {
		if !strings.Contains(err.Error(), `attachment "`+name+`": too large`) {
			t.Errorf("%s is not reported: %v", name, err)
		}
	}

	// What fills the room exactly is stored together with the largest other data.
	name := "full.txt"
	empty, _ := encode(Attachment{Path: name})
	write(t, strings.Repeat("x", maxAttached-len(empty)), dir, name)
	var conditions []string
	for i := range maxConditions {
		conditions = append(conditions, fmt.Sprint("condition ", i))
	}
	in.Attach, in.Body = []string{name}, designBody("g", []string{"a"}, conditions)
	if v := mustSave(t, s, in); len(v.Attachments) != 1 {
		t.Errorf("%d attachments", len(v.Attachments))
	}
}
