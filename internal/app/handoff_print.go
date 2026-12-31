package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

// printAge is how old the files of a log must be before their times are trusted.
// Two changes within one tick of the clock of the file system leave the same
// time, and the coarsest ones tick every two seconds.
const printAge = 3 * time.Second

// logPrint tells whether a mailbox has changed without reading a record: it is
// the same as before only if no file came, went or was written to. It is "" when
// that cannot be told, and never equal then.
//
// Take it before the log is read. What is added in between is then in the state
// but not in the print, which costs one more read and hides nothing.
func logPrint(project string, now time.Time) string {
	hash := sha256.New()
	add := func(name string, info fs.FileInfo) bool {
		age := now.Sub(info.ModTime())
		var inode uint64
		if st, ok := info.Sys().(*syscall.Stat_t); ok {
			inode = st.Ino
		}
		fmt.Fprintf(hash, "%q %d %d %d %d\n", name, info.Size(), info.Mode(), info.ModTime().UnixNano(), inode)
		return age.Abs() > printAge
	}
	// While this file is there, the records it names do not count.
	switch info, err := os.Lstat(filepath.Join(project, "pruning")); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil || !add("pruning", info):
		return ""
	}
	entries, err := os.ReadDir(filepath.Join(project, "log"))
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if info, err := e.Info(); err != nil || !add(e.Name(), info) {
			return ""
		}
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// allOff reports whether collaboration is certainly turned off in every project
// that has a mailbox. Then there is no need to find the project of each session.
func allOff(root string) bool {
	entries, err := os.ReadDir(root)
	if err != nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	for _, e := range entries {
		file := filepath.Join(root, e.Name(), "project.json")
		info, err := os.Lstat(file)
		if errors.Is(err, fs.ErrNotExist) && e.IsDir() {
			continue // never finished "enable"
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return false
		}
		var p struct {
			V       int
			Enabled bool
		}
		data, err := os.ReadFile(file)
		if err != nil || json.Unmarshal(data, &p) != nil || p.V != 1 || p.Enabled {
			return false
		}
	}
	return true
}
