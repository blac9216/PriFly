package held

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

// stopped is before the ID of the first command in the condition of a stop's item.
const stopped = "saving stopped: "

// Stops records that saving stopped. Nothing can be published then, so each stop waits in a file, and the first
// publication after it records it, also after a restart.
type Stops struct {
	Path  string // of the file
	Desk  *attention.Desk
	Actor string // PriFly's own

	mu   sync.Mutex
	more chan struct{} // of capacity 1
}

// stop is one line of the file. Its commands are given out with it, so that no stop is recorded twice.
type stop struct {
	At          time.Time
	Why         string
	Raise, Done string
}

// told has a message after each note. Its caller has the lock.
func (s *Stops) told() chan struct{} {
	if s.more == nil {
		s.more = make(chan struct{}, 1)
	}
	return s.more
}

// Note keeps that saving stops now, before it returns. A note that a crash cut short is left out.
func (s *Stops) Note(why error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.Marshal(stop{time.Now().UTC(), why.Error(), newID("cmd"), newID("cmd")})
	if err != nil {
		return err
	}
	f, err := os.OpenFile(s.Path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(append([]byte("\n"), b...), '\n')) // after a line that was cut short, if there is one
	if err = errors.Join(err, f.Sync(), f.Close(), syncFolder(filepath.Dir(s.Path))); err == nil {
		select {
		case s.told() <- struct{}{}:
		default:
		}
	}
	return err
}

func syncFolder(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// Run records the stops that are noted, those from before a restart first, until ctx ends. It waits while nothing can be
// published, and onError hears what else fails, for the log.
func (s *Stops) Run(ctx context.Context, onError func(error)) {
	s.mu.Lock()
	more := s.told()
	s.mu.Unlock()
	for {
		var pause <-chan time.Time
		if err := s.record(ctx, onError); err != nil && ctx.Err() == nil {
			onError(err)
			pause = time.After(again)
		}
		select {
		case <-more:
		case <-pause:
		case <-ctx.Done():
			return
		}
	}
}

// record publishes every stop that is noted, and then forgets those. It passes over a note that nothing can record.
func (s *Stops) record(ctx context.Context, onError func(error)) error {
	s.mu.Lock()
	b, err := os.ReadFile(s.Path)
	s.mu.Unlock()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	for line := range bytes.Lines(b) {
		var one stop
		if json.Unmarshal(line, &one) != nil || one.Done == "" {
			continue
		}
		condition, at := stopped+one.Raise, one.At.Format(time.RFC3339)
		command := func(id string) store.Command { return store.Command{ID: id, Actor: s.Actor, Correlation: one.Raise} }
		a, err := s.Desk.Raise(ctx, command(one.Raise), "saving_stopped", map[string]string{"at": at, "why": one.Why}, nil, attention.Problem{
			Condition: condition, Scope: []attention.Ref{{Kind: "actor", ID: s.Actor}}, Urgency: "INFORMATIONAL", NextAction: "Nothing. Saving works again.", Answer: "NONE"})
		if errors.Is(err, publication.ErrConflict) { // an earlier version recorded it in other words, and it may still be open
			onError(fmt.Errorf("the stop at %s was recorded in other words: %w", at, err))
			a.Disposition, err = publication.Released, nil
		}
		if err == nil && a.Disposition == publication.Released {
			a, err = s.Desk.Close(ctx, command(one.Done), condition, "Saving works again.")
		}
		if errors.Is(err, attention.ErrBlank) || errors.Is(err, publication.ErrConflict) {
			onError(fmt.Errorf("the stop at %s can't be recorded: %w", at, err))
		} else if err != nil {
			return err
		} else if a.Disposition != publication.Released {
			return errors.New("a stop isn't recorded yet")
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now, err := os.ReadFile(s.Path)
	if err == nil && len(now) > len(b) { // another stop was noted meanwhile, and Run comes back for it
		return nil
	}
	return errors.Join(err, os.Remove(s.Path))
}
