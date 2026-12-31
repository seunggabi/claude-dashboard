package handoff

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestCompareCheckout(t *testing.T) {
	s, l, in, task, r := submittedTask(t)
	compare := func() CheckoutDiff {
		t.Helper()
		got, err := s.CompareCheckout(context.Background(), r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	head := headOf(t, in.Dir)
	if got := compare(); got.Refused != "" || got.Head != "" || got.Changed != nil || got.Commit != head || got.Submitted != head || got.Time.IsZero() {
		t.Errorf("nothing changed: %+v", got)
	}
	write(t, "9", in.Dir, "late")
	if got := compare(); got.Refused == "" || got.Head != "" || !slices.Equal(got.Changed, []string{"late"}) {
		t.Errorf("a new file: %+v", got)
	}
	git(t, in.Dir, "add", "late")
	git(t, in.Dir, "commit", "-q", "-m", "late")
	head = headOf(t, in.Dir)
	if got := compare(); got.Refused != "" || got.Head != head || !slices.Equal(got.Committed, []string{"late"}) {
		t.Errorf("a new commit: %+v", got)
	}
	if got := mustState(t, s).Approved(task.ID); got != nil {
		t.Errorf("approved: %+v", got)
	}
	if _, err := approve(s, r.ID, l.Designer, head); err != nil {
		t.Fatal(err)
	}
	if got := compare(); got.Refused == "" {
		t.Errorf("after the end of the task: %+v", got)
	}
	if _, err := s.CompareCheckout(context.Background(), NewID()); !errors.Is(err, ErrNotFound) {
		t.Errorf("no result: %v", err)
	}
}

func TestComparisonEndsWithItsLimit(t *testing.T) {
	s, _, _, _, r := submittedTask(t)
	unlock, err := s.lock(syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	_, err = s.CompareCheckout(ctx, r.ID)
	unlock()
	if took := time.Since(started); !errors.Is(err, context.DeadlineExceeded) || took > 10*time.Second {
		t.Errorf("%v after %v", err, took)
	}
}

func TestAGitThatHangsIsNotCalledKilled(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, _, err := gitQuery(ctx, bin, "rev-parse", "HEAD"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
}
