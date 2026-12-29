package r2transport

import (
	"context"
	"errors"
	"sync"
)

// Places are the writes that may be under way at a time, whoever sends them: two (P12b). A writer waits for one with
// Place. Enter is the bound itself: it never waits, and refuses a third write, also one whose sender asked for no place.
type Places struct{ free, sending chan struct{} }

// NewPlaces returns two free places.
func NewPlaces() Places { return Places{make(chan struct{}, 2), make(chan struct{}, 2)} }

// ErrNoPlace says that two writes are under way already, and that nothing was sent.
var ErrNoPlace = errors.New("two writes to the storage are under way already")

// Place waits for a free place, and leave gives it back, once.
func (p Places) Place(ctx context.Context) (leave func(), err error) {
	select {
	case p.free <- struct{}{}:
		return sync.OnceFunc(func() { <-p.free }), nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Enter counts a request that is sent now, until leave is called. Only a write counts.
func (p Places) Enter(write bool) (leave func(), err error) {
	if !write {
		return func() {}, nil
	}
	select {
	case p.sending <- struct{}{}:
		return sync.OnceFunc(func() { <-p.sending }), nil
	default:
		return nil, ErrNoPlace
	}
}
