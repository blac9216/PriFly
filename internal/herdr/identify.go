//go:build linux

package herdr

import (
	"bytes"
	"context"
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

// State is what is known about a started program. No state says that its work is complete.
type State string

const (
	StateRunning State = "running" // the server that started it still shows it in the same terminal
	StateEnded   State = "ended"   // that server still runs, and the program's process is gone. What it started may run on.
	StateLost    State = "lost"    // what HerdR shows is not the program
	StateUnknown State = "unknown" // it could not be read, or two looks at it disagree
)

// Observation is a State and why.
type Observation struct {
	State  State
	Reason string
	// ClosePane: the program is lost, but its pane is there. It may be a shell that runs as HerdR's user,
	// so it must be closed, and nothing may be typed into it. This package does neither.
	ClosePane bool
}

// terminal asks which terminal the pane has now, and says which server answered.
func (c *Client) terminal(ctx context.Context, pane string) (string, Process, *Error) {
	var at struct {
		Pane struct {
			ID       string `json:"pane_id"`
			Terminal string `json:"terminal_id"`
		}
	}
	server, e := c.call(ctx, "pane.get", object{"pane_id": pane}, &at, func() bool {
		return at.Pane.ID == pane && at.Pane.Terminal != ""
	})
	return at.Pane.Terminal, server, e
}

// look asks what the pane shows now. gone means that HerdR has no such pane; now then holds only the server.
func (c *Client) look(ctx context.Context, pane string) (now Program, gone bool, err error) {
	terminal, server, e := c.terminal(ctx, pane)
	if e != nil {
		return Program{Server: server}, e.code == "pane_not_found", e
	}
	var runs struct {
		Info struct {
			ID  string `json:"pane_id"`
			PID int    `json:"shell_pid"`
		} `json:"process_info"`
	}
	_, e = c.call(ctx, "pane.process_info", object{"pane_id": pane}, &runs, func() bool {
		return runs.Info.ID == pane && runs.Info.PID > 0
	})
	if e != nil {
		return Program{}, false, e // no pane any more is a second answer that disagrees with the first
	}
	process, argv, err := c.inspect(runs.Info.PID)
	return Program{pane, terminal, server, process, argv}, false, err
}

// Recognize takes the first reading after a start. It records the program only if two looks agree that the server
// that started it still answers and that the pane's process has exactly the argument list that was started. If not,
// ok is false, and the program is lost or unknown: it may have ended, still run, or never have run. An unknown one
// can be read again: just after a start, Linux may not show the argument list yet.
func (c *Client) Recognize(ctx context.Context, started Started) (p Program, o Observation, ok bool) {
	now, gone, err := c.look(ctx, started.PaneID)
	if gone {
		return Program{}, Observation{StateLost, "the pane is gone", false}, false
	}
	if err != nil {
		return Program{}, Observation{StateUnknown, err.Error(), false}, false
	}
	again, _, err := c.look(ctx, started.PaneID)
	if err != nil {
		return Program{}, Observation{StateUnknown, "the second look failed: " + err.Error(), false}, false
	}
	if why := now.differs(again); why != "" {
		return Program{}, Observation{StateUnknown, "at the second look, " + why, false}, false
	}
	want := now
	want.Server, want.Argv = started.Server, started.Argv
	if why := want.differs(now); why != "" {
		return Program{}, Observation{StateLost, why, true}, false
	}
	return now, Observation{}, true
}
