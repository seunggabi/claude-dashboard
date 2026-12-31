package handoff

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

const (
	dirMode  = 0o700
	fileMode = 0o600
)

// lockTimeout bounds the wait for a process that holds the lock and hangs.
var lockTimeout = 30 * time.Second

// openPrivate opens a file or directory below the root. The last part of the
// path is never followed when it is a symbolic link, and a FIFO does not block.
// Modes that let other users in are tightened: the directories may have been
// made by hand or restored from a backup. When that is not possible, the open
// fails.
func openPrivate(path string, flag int, dir bool) (*os.File, error) {
	f, err := os.OpenFile(path, flag|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, fileMode)
	if errors.Is(err, syscall.ELOOP) {
		return nil, fmt.Errorf("%w: %s is a symbolic link", ErrUnsafePath, path)
	}
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err == nil && (dir != info.IsDir() || !dir && !info.Mode().IsRegular()) {
		err = fmt.Errorf("%w: %s", ErrUnsafePath, path)
	}
	if err == nil && info.Mode().Perm()&0o077 != 0 {
		mode := fs.FileMode(fileMode)
		if dir {
			mode = dirMode
		}
		err = f.Chmod(mode)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// checkDir makes sure that path is a real, private directory.
func checkDir(path string) error {
	f, err := openPrivate(path, os.O_RDONLY, true)
	if err != nil {
		return err
	}
	return f.Close()
}

// makeDir creates path if needed and makes its entry durable. An entry that
// exists is synced as well: an earlier call may have failed on that.
func (s *Store) makeDir(path string) error {
	if err := os.Mkdir(path, dirMode); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := checkDir(path); err != nil {
		return err
	}
	return s.syncDir(filepath.Dir(path))
}

func (s *Store) syncDir(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return s.sync(f)
}

// readPrivate reads a whole file below the root.
func readPrivate(path string) ([]byte, error) {
	f, err := openPrivate(path, os.O_RDONLY, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(maxFile)+1))
	if err == nil && len(data) > maxFile {
		err = fmt.Errorf("%w: %s", ErrTooLarge, path)
	}
	return data, err
}

func writeAll(f *os.File, data []byte) error {
	_, err := f.Write(data)
	return err
}

// writeFile puts data at path in one step: a reader sees the old state or the
// whole new file. It returns only after the data and the name are on disk. The
// caller holds the lock.
func (s *Store) writeFile(path string, data []byte) error {
	if len(data) > maxFile { // readPrivate would refuse it
		return fmt.Errorf("%w: %s", ErrTooLarge, path)
	}
	tmp := s.path("tmp", NewID())
	f, err := openPrivate(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, false)
	if err != nil {
		return err
	}
	err = s.write(f, data)
	if err == nil {
		err = s.sync(f)
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp) // if this fails too, the next writer removes it
		return err
	}
	return s.syncDir(filepath.Dir(path))
}

// cleanTmp removes what a killed writer left behind. The caller holds the lock,
// so nobody is writing there now.
func (s *Store) cleanTmp() error {
	entries, err := os.ReadDir(s.path("tmp"))
	if err != nil {
		return err
	}
	for _, e := range entries {
		os.Remove(s.path("tmp", e.Name())) // harmless if it stays
	}
	return nil
}

// lock takes the project lock, shared for reading and exclusive for writing,
// and returns the function that releases it. The kernel releases it as well
// when the process dies.
func (s *Store) lock(how int) (func(), error) { return s.lockWithin(context.Background(), how) }

// lockWithin is lock that also gives up when ctx is done.
func (s *Store) lockWithin(ctx context.Context, how int) (func(), error) {
	f, err := openPrivate(s.path("lock"), os.O_RDWR|os.O_CREATE, false)
	if err != nil {
		return nil, err
	}
	for deadline := time.Now().Add(lockTimeout); ; time.Sleep(3 * time.Millisecond) {
		err := syscall.Flock(int(f.Fd()), how|syscall.LOCK_NB)
		if err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			f.Close()
			return nil, fmt.Errorf("lock %s: %w", s.path("lock"), err)
		}
		if err := ctx.Err(); err != nil {
			f.Close()
			return nil, fmt.Errorf("%w: %w", ErrBusy, err)
		}
		if time.Now().After(deadline) {
			f.Close()
			return nil, ErrBusy
		}
	}
}
