// Package storage makes Factory's own requests to its storage, and sends one again only after a temporary failure
// (persistence-and-durability.md, "Repeating a storage request"; the bounds are P4's). It has no request that deletes.
package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"
)

// A round is all the sends of one request. The next send starts at least repeatAfter later, plus up to repeatJitter,
// and none starts more than repeatWindow after the round's first.
var repeatAfter = []time.Duration{1100 * time.Millisecond, 2200 * time.Millisecond, 4400 * time.Millisecond}

const (
	repeatJitter = 500 * time.Millisecond
	repeatWindow = 10 * time.Second

	// Sends is the most that one round sends.
	Sends = 4
)

// Request is one request, sent once. Create says that it stores Body at Key, and only if nothing is there. On, unless it
// is empty, says that it does so only if the object there has this tag. Any other request is a read.
type Request struct {
	Create    bool
	Key       string
	MediaType string
	Body      []byte
	On        string
	Limit     int64 // of a read: the answer is 200 with the object's first Limit bytes, also if it has more
}

// Answer is what one send got back: a status with its whole body, or Err. A send ends after 60 s without progress.
type Answer struct {
	Status int
	Tag    string // of the object that was read or stored
	Body   []byte
	Err    error // no answer, or one cut short
}

// Transport sends one request to the storage, once, and charges it first. An error is the accounting's: nothing went out.
// Send never waits before it sends, because a round's times count from there. Place waits, until a write may start: P12b
// allows two at a time, whoever sends them. leave gives the place back. A read needs none.
type Transport interface {
	Place(ctx context.Context) (leave func(), err error)
	Send(ctx context.Context, r Request) (Answer, error)
}

var (
	// ErrRanOut says that a round ended without an outcome. The request may have been applied.
	ErrRanOut = errors.New("the storage kept failing for a moment")
	// ErrFinal says that the storage gave an answer that repeating won't change. A send before it may have been
	// applied.
	ErrFinal = errors.New("the storage gave a final answer")
	// ErrMissing says that nothing is stored under a name. It is final too.
	ErrMissing = fmt.Errorf("%w: nothing is stored there", ErrFinal)
	// ErrOtherBytes says that other bytes are at an object's place. They are never replaced.
	ErrOtherBytes = errors.New("other bytes are stored under this name")
	// ErrRefused says that Factory's own accounting refused a send. Those before it may have been applied.
	ErrRefused = errors.New("the request does not fit its reservation")
)

func (a Answer) temporary() bool {
	return a.Err != nil || a.Status == 408 || a.Status == 429 || a.Status >= 500
}

func (a Answer) as(kind error, what string) error {
	if a.Err != nil {
		return fmt.Errorf("%s: %w: %w", what, kind, a.Err)
	}
	return fmt.Errorf("%s: %w: status %d", what, kind, a.Status)
}

// round sends r until an answer isn't temporary, or none of its sends is left. It sends at least once, and fails only
// if the caller gives up, Place fails or the accounting refuses. A write holds a place only while it is sent. The round's time
// starts when its first send does, and a later one waits for its place no longer than the round lasts.
func round(ctx context.Context, t Transport, r Request, sends int) (Answer, error) {
	var a Answer
	var last time.Time
	within := ctx
	for n := 0; ; n++ {
		if err := ctx.Err(); err != nil {
			return a, err
		}
		leave, err := func() {}, error(nil)
		if r.Create {
			leave, err = t.Place(within)
		}
		start := time.Now()
		if n > 0 && !start.Before(last) { // the place came too late, if at all
			if err == nil {
				leave()
			}
			return a, ctx.Err()
		}
		if err != nil {
			return a, err
		}
		if n == 0 {
			last = start.Add(repeatWindow)
			var stop func()
			within, stop = context.WithDeadline(ctx, last)
			defer stop()
		}
		a, err = t.Send(ctx, r)
		leave()
		if err != nil {
			return a, fmt.Errorf("%w: %w", ErrRefused, err)
		}
		if !a.temporary() || n+1 >= min(sends, Sends) {
			return a, ctx.Err()
		}
		next := start.Add(repeatAfter[n] + rand.N(repeatJitter))
		if next.After(last) {
			return a, ctx.Err()
		}
		select {
		case <-time.After(time.Until(next)):
		case <-ctx.Done():
		}
	}
}

// Read returns the object at key, or its first limit bytes. It fails with ErrMissing if there is none.
func Read(ctx context.Context, t Transport, key string, limit int64) ([]byte, error) {
	b, _, err := ReadTagged(ctx, t, key, limit)
	return b, err
}

// ReadTagged is Read, with the object's tag, which an update of it names.
func ReadTagged(ctx context.Context, t Transport, key string, limit int64) (b []byte, tag string, err error) {
	a, err := round(ctx, t, Request{Key: key, Limit: limit}, Sends)
	switch what := "read " + key; {
	case err != nil:
		return nil, "", fmt.Errorf("%s: %w", what, err)
	case a.temporary():
		return nil, "", a.as(ErrRanOut, what)
	case a.Status == 404:
		return nil, "", a.as(ErrMissing, what)
	case a.Status != 200:
		return nil, "", a.as(ErrFinal, what)
	}
	return a.Body, a.Tag, nil
}

// Create stores body at key, with one to sends sends, and succeeds only once a read has given exactly those bytes. An
// object that is there already counts if it has them, whoever stored it. It reads one byte more than body has, to see a
// longer object.
func Create(ctx context.Context, t Transport, key, mediaType string, body []byte, sends int) error {
	what := "create " + key
	a, err := round(ctx, t, Request{Create: true, Key: key, MediaType: mediaType, Body: body}, sends)
	if err != nil {
		return fmt.Errorf("%s: %w", what, err)
	}
	var back []byte
	switch {
	case a.temporary(): // no send is left, but one may have arrived: look once
		b, err := t.Send(ctx, Request{Key: key, Limit: int64(len(body)) + 1})
		if ctx.Err() != nil {
			return fmt.Errorf("%s: %w", what, ctx.Err())
		}
		if err != nil || b.temporary() || b.Status != 200 {
			return a.as(ErrRanOut, what)
		}
		back = b.Body
	case a.Status == 200 || a.Status == 412:
		if back, err = Read(ctx, t, key, int64(len(body))+1); err != nil {
			return fmt.Errorf("%s: %w", what, err)
		}
	default:
		return a.as(ErrFinal, what)
	}
	if !bytes.Equal(back, body) {
		return fmt.Errorf("%s: %w", what, ErrOtherBytes)
	}
	return nil
}
