package monitor

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// ProcessInfo holds CPU and memory usage for a process.
type ProcessInfo struct {
	PID    string
	CPU    float64
	Memory float64
}

// ProcessTableEntry holds a single row from the process table.
type ProcessTableEntry struct {
	PID  string
	PPID string
	TTY  string
	CPU  float64
	Mem  float64
	Args string
}

// ProcessTable is a map from PID to ProcessTableEntry.
type ProcessTable map[string]ProcessTableEntry

// psTimeout bounds the wait for ps. It may be slow on a busy machine.
var psTimeout = 15 * time.Second

// GetProcessTable runs ps once and returns a full process table, empty when ps
// fails.
func GetProcessTable(ctx context.Context) ProcessTable {
	table, err := ReadProcessTable(ctx)
	if err != nil {
		return ProcessTable{}
	}
	return table
}

// ReadProcessTable is GetProcessTable for callers that must not take a failed
// ps for a machine without processes. When ps took too long, the error is that of
// the context.
func ReadProcessTable(ctx context.Context) (ProcessTable, error) {
	ctx, cancel := context.WithTimeout(ctx, psTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ps", "-eo", "pid,ppid,tty,%cpu,%mem,args")
	cmd.WaitDelay = time.Second // a child of ps could keep the pipe open
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("ps did not answer: %w", ctx.Err())
	}
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}

	table := make(ProcessTable)
	lines := strings.Split(string(out), "\n")
	for _, line := range lines[1:] { // skip header
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		cpu, _ := strconv.ParseFloat(fields[3], 64)
		mem, _ := strconv.ParseFloat(fields[4], 64)
		entry := ProcessTableEntry{
			PID:  fields[0],
			PPID: fields[1],
			TTY:  fields[2],
			CPU:  cpu,
			Mem:  mem,
			Args: strings.Join(fields[5:], " "),
		}
		table[entry.PID] = entry
	}
	return table, nil
}

// GetChildProcessInfo returns aggregated CPU/memory for a PID and all children
// using a pre-built process table to avoid spawning multiple ps calls.
func GetChildProcessInfo(pid string, table ProcessTable) ProcessInfo {
	info := ProcessInfo{PID: pid}
	if pid == "" {
		return info
	}

	// Build children map from the process table.
	childrenOf := make(map[string][]string)
	for _, entry := range table {
		childrenOf[entry.PPID] = append(childrenOf[entry.PPID], entry.PID)
	}

	// BFS to aggregate CPU and memory for pid and all descendants.
	queue := []string{pid}
	visited := make(map[string]bool)
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if visited[current] {
			continue
		}
		visited[current] = true

		if entry, ok := table[current]; ok {
			info.CPU += entry.CPU
			info.Memory += entry.Mem
		}
		queue = append(queue, childrenOf[current]...)
	}

	return info
}
