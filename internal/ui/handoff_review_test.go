package ui

import (
	"testing"

	"github.com/seunggabi/claude-dashboard/internal/handoff"
)

func TestFileNameShowsTheExactBytes(t *testing.T) {
	if got := fileName("a?b", nil, &handoff.ResultFile{Raw: []byte("a\xff\x1b[2Jb")}); got != `a\xff\x1b[2Jb` {
		t.Errorf("%q", got)
	}
}
