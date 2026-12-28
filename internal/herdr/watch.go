//go:build linux

package herdr

import (
	"context"
	"time"
)

// Watched is what one look at a recorded program shows.
type Watched struct {
	Observation
	StillRuns bool // the recorded process runs, whatever the State. False can also mean that it could not be read.
}

// Observe says what is known about p now. It sends nothing to the pane.
func (c *Client) Observe(ctx context.Context, p Program) Watched {
	now, gone, err := c.look(ctx, p.PaneID)
	process, _, processErr := c.inspect(p.Process.PID)
	server, _, _ := c.inspect(p.Server.PID) // last, so that a program is not called ended because its server was
	runs, why := process == p.Process, p.differs(now)
	say := func(s State, reason string, closePane bool) Watched {
		return Watched{Observation{s, reason, closePane}, runs}
	}
	switch {
	case err != nil && !gone:
		return say(StateUnknown, err.Error(), false)
	case now.Server != p.Server || !gone && now.TerminalID != p.TerminalID:
		return say(StateLost, why, !gone)
	case processErr != nil:
		return say(StateUnknown, processErr.Error(), false)
	case !runs && server != p.Server:
		return say(StateUnknown, "the program and its server are both gone", false)
	case !runs:
		return say(StateEnded, "its process is gone and its server still runs", false)
	case gone:
		return say(StateLost, "the pane is gone, but the process still runs", false)
	case why != "":
		return say(StateLost, why, true)
	}
	return say(StateRunning, "its server, terminal and process are the recorded ones", false)
}

// Watch observes p at once and then after every pause, and reports each result, until p has ended or is lost or
// ctx ends. It does not use HerdR's events, because HerdR can drop them.
func (c *Client) Watch(ctx context.Context, p Program, pause time.Duration, report func(Watched)) {
	for {
		o := c.Observe(ctx, p)
		if ctx.Err() != nil {
			return
		}
		report(o)
		if o.State == StateEnded || o.State == StateLost {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(pause):
		}
	}
}
