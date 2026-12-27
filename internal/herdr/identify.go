//go:build linux

package herdr

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"syscall"
)

// Process is one run of a program. Linux gives an ended process's ID to a later one, so an ID alone names neither.
type Process struct {
	PID   int
	Start string // the machine's boot ID, then the clock ticks from that boot to the start
}

// inspect reads a process and its argument list. A zero Process without an error means that it is gone.
func inspect(pid int) (Process, []string, error) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return Process{}, nil, err
	}
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	var argv []byte
	if err == nil {
		argv, err = os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	}
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
		return Process{}, nil, nil
	} else if err != nil {
		return Process{}, nil, err
	}
	if len(argv) == 0 { // the kernel is still loading it, or it has exited and its parent has not collected it
		return Process{}, nil, fmt.Errorf("process %d shows no argument list", pid)
	}
	// The second field, a name in parentheses, can hold any byte. The third is the state, the 22nd the start.
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	start := strings.TrimSpace(string(boot)) + " " + fields[19]
	return Process{pid, start}, strings.Split(strings.TrimSuffix(string(argv), "\x00"), "\x00"), nil
}

// Program is one started program. Its pane ID only says where to ask: after a restart, HerdR gives the same ID
// and label to a fresh shell. A script never matches the list it was started with: Linux puts its interpreter first.
type Program struct {
	PaneID, TerminalID string
	Server, Process    Process
	Argv               []string
}

// differs says why now, a later reading of p's pane, does not show p. It is empty if it does.
func (p Program) differs(now Program) string {
	switch {
	case now.Server != p.Server:
		return "another server answers"
	case now.TerminalID != p.TerminalID:
		return "the pane has another terminal"
	case now.Process != p.Process || !slices.Equal(now.Argv, p.Argv):
		return "the pane does not run the program"
	}
	return ""
}
