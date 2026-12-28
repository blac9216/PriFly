//go:build linux

package herdr

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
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

const textLimit = 64 << 10 // bytes

// Untrusted is text a program wrote. It is for people to read: nothing in it says what the program did.
type Untrusted string

// ReadPane returns the end of what p's pane shows, without control characters, and whether anything before it was
// cut. It gives no text unless p, looked at after the reading, is running: a lost pane may show a shell.
func (c *Client) ReadPane(ctx context.Context, p Program) (text Untrusted, cut bool, err error) {
	var got struct {
		Read struct {
			ID   string `json:"pane_id"`
			Text *string
			Cut  *bool `json:"truncated"`
		}
	}
	params := object{"format": "text", "lines": 1000, "pane_id": p.PaneID, "source": "recent"}
	_, e := c.call(ctx, "pane.read", params, &got, func() bool {
		return got.Read.ID == p.PaneID && got.Read.Text != nil && got.Read.Cut != nil
	})
	if e != nil {
		return "", false, e
	}
	// The server, terminal and process that are still there were there before the reading.
	if o := c.Observe(ctx, p); o.State != StateRunning {
		return "", false, &Error{Call: "pane.read", Outcome: Unknown, Err: errors.New("the program is " + string(o.State) + ": " + o.Reason)}
	}
	all := strings.Map(func(r rune) rune {
		if r == '\n' || unicode.IsGraphic(r) {
			return r
		}
		return -1
	}, *got.Read.Text)
	if len(all) <= textLimit {
		return Untrusted(all), *got.Read.Cut, nil
	}
	all = all[len(all)-textLimit:]
	for !utf8.RuneStart(all[0]) {
		all = all[1:]
	}
	return Untrusted(all), true, nil
}
