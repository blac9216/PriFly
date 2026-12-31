//go:build linux

package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/attempts"
	"github.com/blac9216/PriFly/internal/attempts/arms"
	"github.com/blac9216/PriFly/internal/attempts/channel"
	"github.com/blac9216/PriFly/internal/attempts/saved"
)

// Attempts runs Worker Attempts: it launches them, looks after them, and answers their messages. It starts neither
// service, and leaves containers and panes alone when it stops.
type Attempts struct {
	Arms   *arms.Arms
	Keeper *saved.Keeper
	Services
	Every time.Duration // between two looks
	// Deliver is given each accepted message that is not a result, and Log what an operator may want to know.
	Deliver func(attempt string, m attempts.Message)
	Log     func(string)
	Bad     func() string                                 // why nothing may be launched: a Health's
	Hide    func(context.Context, string) (string, error) // takes secrets out of what is shown: a gittransport.Checker's
	Saving  func(attempt string) string                   // whether its work is saved, or why not. Nil if nobody knows

	mu        sync.Mutex
	stopped   bool
	launching sync.WaitGroup
	busy      map[string]bool // attempts whose launch goes on now
	sockets   map[string]net.Listener
	serving   sync.WaitGroup
	last      map[string]word // of each attempt with a socket
}

var (
	// ErrMissing refuses a launch before anything is claimed: a service, or a Linux user, is missing.
	ErrMissing = errors.New("no attempt can start now")
	// ErrStopping refuses it because the controller stops.
	ErrStopping = errors.New("the controller stops")
)

// The time that a message has to arrive, and its answer to be found. The Worker's command waits longer than both.
var (
	readFor  = 10 * time.Second
	answerIn = 30 * time.Second
)

// Missing names all that keeps attempts from starting now. It is empty if nothing does.
func (a *Attempts) Missing(ctx context.Context) (out []string) {
	out = a.Services.Missing(ctx)
	if why := a.Arms.Stopped(); why != "" {
		out = append(out, why)
	}
	if a.Bad != nil {
		if why := a.Bad(); why != "" {
			out = append(out, why)
		}
	}
	held, err := a.Keeper.Launches(ctx)
	if err != nil {
		return append(out, err.Error())
	}
	free, ended := a.Arms.Users.Last-a.Arms.Users.First+1, 0
	for _, h := range held {
		if h.User >= a.Arms.Users.First && h.User <= a.Arms.Users.Last {
			free--
			if h.Over() || h.Step == "ENDED" {
				ended++
			}
		}
	}
	if free <= 0 {
		out = append(out, fmt.Sprintf("attempts hold every Linux user from %d to %d; %d of them have ended and wait for their cleanup", a.Arms.Users.First, a.Arms.Users.Last, ended))
	}
	return out
}

// Launch launches one attempt, whose socket is there before its container is. Nothing is claimed if anything is missing.
func (a *Attempts) Launch(ctx context.Context, p arms.Plan) error {
	a.mu.Lock()
	if a.stopped {
		a.mu.Unlock()
		return ErrStopping
	}
	a.launching.Add(1)
	defer a.launching.Done()
	a.mu.Unlock()
	if missing := a.Missing(ctx); len(missing) > 0 {
		return fmt.Errorf("%w: %s", ErrMissing, strings.Join(missing, "; "))
	}
	a.mu.Lock()
	if a.busy == nil {
		a.busy = map[string]bool{}
	}
	mine := !a.busy[p.Attempt]
	a.busy[p.Attempt] = true
	err := a.listen(p.Attempt)
	a.mu.Unlock()
	if mine {
		defer func() { a.mu.Lock(); delete(a.busy, p.Attempt); a.mu.Unlock() }()
	}
	if err != nil {
		return err
	}
	return a.Arms.Launch(ctx, p)
}

// Cancel cancels an attempt. Nothing starts for it any more, and its messages are refused. Run cleans up after it.
func (a *Attempts) Cancel(ctx context.Context, attempt, reason string) error {
	return a.Arms.Cancel(ctx, attempt, reason)
}

// Run looks after the attempts until ctx ends, and ends those that can't go on. The sockets come before the look, which may
// wait for the lane. After an error the next round comes.
func (a *Attempts) Run(ctx context.Context) {
	var retiring sync.WaitGroup
	defer retiring.Wait()
	retiring.Go(func() { // apart from the looks, because one container can take 40 seconds
		a.repeat(ctx, func() string {
			if err := a.Arms.Retire(ctx); err != nil {
				return err.Error()
			}
			return ""
		})
	})
	a.repeat(ctx, func() string {
		err := errors.Join(a.serve(ctx), a.Arms.Look(ctx))
		say := a.Missing(ctx)
		if err != nil {
			say = append(say, err.Error())
		}
		if len(say) == 0 {
			say = []string{"attempts can start"}
		}
		return strings.Join(say, "\n")
	})
}

// repeat does a work at intervals until ctx ends, and logs what it says, but not the same again.
func (a *Attempts) repeat(ctx context.Context, work func() string) {
	for said := ""; ctx.Err() == nil; {
		if now := work(); now != said && ctx.Err() == nil {
			if said = now; now != "" {
				a.Log(now)
			}
		}
		select {
		case <-ctx.Done():
		case <-time.After(a.Every):
		}
	}
}

// Stop lets no launch begin, waits for those that go on and for the messages that came, and closes the sockets. When ctx
// ends first, the next controller finds out what became of them.
func (a *Attempts) Stop(ctx context.Context) error {
	a.mu.Lock()
	a.stopped = true
	a.mu.Unlock()
	done := make(chan struct{})
	go func() {
		a.launching.Wait()
		a.mu.Lock()
		for _, l := range a.sockets {
			l.Close()
		}
		a.mu.Unlock()
		a.serving.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// serve opens a socket for each attempt that was launched and isn't over, also after a restart, and closes the others.
func (a *Attempts) serve(ctx context.Context) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	held, err := a.Keeper.Launches(ctx)
	if err != nil || a.stopped {
		return err
	}
	open := map[string]bool{}
	for _, h := range held {
		if !h.Over() {
			open[h.Attempt.ID] = true
			err = errors.Join(err, a.listen(h.Attempt.ID))
		}
	}
	for attempt, l := range a.sockets {
		if !open[attempt] && !a.busy[attempt] {
			l.Close()
			delete(a.sockets, attempt)
			delete(a.last, attempt)
			err = errors.Join(err, channel.Forget(a.Arms.Given, attempt)) // the socket may be younger than the cleanup
		}
	}
	return err
}

// listen opens an attempt's socket, unless it is open. The caller holds mu.
func (a *Attempts) listen(attempt string) error {
	if a.sockets[attempt] != nil {
		return nil
	}
	l, err := channel.Listen(a.Arms.Given, attempt)
	if err != nil {
		return err
	}
	if a.sockets == nil {
		a.sockets = map[string]net.Listener{}
	}
	a.sockets[attempt] = l
	s := &channel.Server{Attempt: attempt, Generation: a.Keeper.Generation, Keeper: a.Keeper, Now: a.Keeper.Now,
		Running:  func(ctx context.Context) (bool, bool) { return a.Arms.Running(ctx, attempt) },
		Deliver:  func(m attempts.Message) { a.heard(attempt, m); a.Deliver(attempt, m) },
		Rejected: func(why attempts.Reason) { a.Log(fmt.Sprintf("a message of %s is rejected: %s", attempt, why)) }}
	a.serving.Go(func() { channel.Serve(l, readFor, answerIn, s.Answer) })
	return nil
}
