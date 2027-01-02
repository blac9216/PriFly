//go:build linux

package workerdocker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"
)

var (
	// ErrDirty refuses new work on the engine (PRD 13.6).
	ErrDirty = errors.New("the Workers' engine still has something that is not proved gone, so new Docker work waits")
	// ErrReplaced refuses an attempt whose engine isn't there any more. What it had there is gone.
	ErrReplaced = errors.New("another engine took the place of the one that this attempt used")
)

// Patience is how long the engine may fail to prove a cleanup, over all tries, before it is DIRTY.
const Patience = 5 * time.Minute

var now = time.Now // Only a test changes it.

// state is what is known of the engine, also after a restart of this process.
type state struct {
	Engines map[string]string        // by attempt: the engine that it uses
	Failed  map[string]time.Duration // by attempt: for how long its cleanup was tried in vain
	Why     map[string]string        // by attempt: how the last try failed
	Dirty   bool                     // one failed for too long. It ends when all are proved
}

func (s *Doors) file() string { return filepath.Join(s.Given, "engine.json") }

// known reads the state once. s.mu is held.
func (s *Doors) known() (*state, error) {
	if s.state == nil {
		got := &state{map[string]string{}, map[string]time.Duration{}, map[string]string{}, false}
		b, err := os.ReadFile(s.file())
		if err == nil {
			err = json.Unmarshal(b, got)
		}
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		s.state, s.tried = got, map[string]time.Time{}
	}
	return s.state, nil
}

// save writes the state. If it can't, what this process knows still counts.
func (s *Doors) save() error {
	b, _ := json.Marshal(s.state) // texts and numbers never fail
	f, err := os.Create(s.file() + ".new")
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), s.file())
	}
	dir, err2 := os.Open(s.Given)
	if err := errors.Join(err, err2); err != nil {
		return err
	}
	return errors.Join(dir.Sync(), dir.Close())
}

// Clean returns ErrDirty, or why nothing is known, unless new work may begin on the engine.
func (s *Doors) Clean() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clean()
}

func (s *Doors) clean() error {
	st, err := s.known()
	if err == nil && len(st.Failed) > 0 {
		err = ErrDirty
	}
	return err
}

// Dirty is a sentence for the owner: why no new Docker work begins for longer, and what helps. It is empty otherwise.
func (s *Doors) Dirty() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st, err := s.known(); err != nil {
		return "it isn't known what is left on the Workers' engine: " + err.Error() + ". New Docker work waits until no attempt is left, which comes sooner if none begins. Then PriFly writes that file anew by itself"
	} else if st.Dirty { // the one that was tried for the longest time, of those that aren't proved
		one := slices.MaxFunc(slices.Sorted(maps.Keys(st.Failed)), func(a, b string) int { return cmp.Compare(st.Failed[a], st.Failed[b]) })
		return fmt.Sprintf("the Workers' engine is DIRTY: what %s had there can't be proved gone, after %s of tries: %s", one, st.Failed[one].Round(time.Second), st.Why[one]) + ". PriFly goes on trying. If that doesn't help, stop the engine's service, remove its two volumes and start it: nothing of value is there"
	}
	return ""
}

// use notes which engine the attempt uses, once. After that only the same one will do.
func (s *Doors) use(attempt, engine string) error {
	was := s.state.Engines[attempt]
	if was == engine {
		return nil
	} else if was != "" {
		return ErrReplaced
	}
	s.state.Engines[attempt] = engine
	err := s.save()
	if err != nil {
		delete(s.state.Engines, attempt)
	}
	return err
}

// proved notes whether the engine proved an attempt's cleanup, or how it failed. Time in which PriFly was off doesn't
// count, so the first try of this process only begins to.
func (s *Doors) proved(attempt string, failed error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	at := now()
	last, tried := s.tried[attempt]
	st, err := s.known()
	switch {
	case err != nil:
		return failed // new work waits already, and an attempt of which nothing is left may still end
	case failed == nil:
		delete(s.tried, attempt)
		delete(st.Engines, attempt)
		delete(st.Failed, attempt)
		delete(st.Why, attempt)
		st.Dirty = st.Dirty && len(st.Failed) > 0
		return s.save()
	case !tried:
		last = at
	}
	// A long time without a try says little, so it takes three at least.
	s.tried[attempt], st.Why[attempt], st.Failed[attempt] = at, failed.Error(), st.Failed[attempt]+min(at.Sub(last), Patience/2)
	st.Dirty = st.Dirty || st.Failed[attempt] >= Patience
	return errors.Join(failed, s.save())
}

// anew begins the state again if it can't be read. The engine has just shown that it has nothing, and no attempt is held.
func (s *Doors) anew() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.known(); err == nil {
		return nil
	}
	s.state, s.tried = &state{map[string]string{}, map[string]time.Duration{}, map[string]string{}, false}, map[string]time.Time{}
	return s.save()
}

// Affected are the attempts that can't go on: all that use the engine once it is DIRTY, and those whose engine isn't
// there any more. One that doesn't answer may come back.
func (s *Doors) Affected(ctx context.Context) (out []string, err error) {
	is, silent := s.Engine.ID(ctx)
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.known()
	if err == nil && !st.Dirty && len(st.Engines) > 0 {
		err = silent
	}
	if err != nil {
		return nil, err
	}
	for attempt, engine := range st.Engines {
		if st.Dirty || engine != is {
			out = append(out, attempt)
		}
	}
	slices.Sort(out)
	return out, nil
}
