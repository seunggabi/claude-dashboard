package tmux

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The tmux in PATH may be a wrapper. Its child holds the pipe after the limit.
func TestLimitHoldsForAWrapperWithAChild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tmux")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nsleep 20\necho late\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Client{tmuxPath: path}
	for name, call := range map[string]func(context.Context) bool{
		"query":             func(ctx context.Context) bool { _, err := c.RawSessions(ctx); return err != nil },
		"CaptureTarget":     func(ctx context.Context) bool { _, err := c.CaptureTarget(ctx, "$0", 20); return err != nil },
		"HasClaudeProcess":  func(ctx context.Context) bool { _, err := c.HasClaudeProcess(ctx, "$0", nil); return err != nil },
		"SetStatusInterval": func(ctx context.Context) bool { return c.SetStatusInterval(ctx, 5) != nil },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			defer cancel()
			started := time.Now()
			if !call(ctx) {
				t.Error("no failure")
			}
			if took := time.Since(started); took > 10*time.Second {
				t.Errorf("it took %v", took)
			}
		})
	}
}
