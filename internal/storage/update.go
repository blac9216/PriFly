package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"
)

var (
	// ErrLost says that another object was in place before anything of an update could have been stored.
	ErrLost = errors.New("another update was first")
	// ErrOvertaken says that another object is in place, and that this update may have been there before it. Only
	// published history can tell. Nothing more is sent for it.
	ErrOvertaken = errors.New("another object is in place, and this update may have been before it")
)

// Update replaces the object at Key whose tag is On, and no other. Its body is of this update alone, so that a read
// which shows it proves it. It never goes on from another tag.
type Update struct {
	Key       string
	MediaType string
	Body      []byte
	On        string
	// Sent says that something of it may have gone out. An update that is taken up after a restart begins with it set.
	Sent bool

	started time.Time // the last turn
}

// Round tries to make u, and returns the tag of what is stored then. ErrLost and ErrOvertaken are for good. After any
// other error the outcome is unknown, and only another round may settle it. The first round sends up to Sends times,
// with a read before each repeat, and a later one reads first and sends once. Both end with a read if that is open.
func (u *Update) Round(ctx context.Context, t Transport) (tag string, err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("update %s: %w", u.Key, err)
		}
	}()
	if u.On == "" {
		return "", errors.New("it names no tag to replace")
	}
	sends, within, last := Sends, ctx, time.Time{}
	if u.Sent {
		a, err := round(ctx, t, u.read(), Sends)
		if err != nil {
			return "", err
		} else if tag, open, err := u.shown(a); !open || err != nil {
			return tag, err
		}
		sends = 1
	}
	for n := range sends {
		free := true
		u.started = time.Now()
		if n > 0 {
			tag, open, err := u.look(ctx, t)
			if !open {
				return tag, err
			}
			free = err == nil // a read that failed takes the turn of the send
		}
		if free {
			if tag, open, err := u.send(ctx, within, t, n > 0); !open {
				return tag, err
			}
		}
		if n+1 == sends {
			break
		} else if n == 0 {
			var stop func()
			last = u.started.Add(repeatWindow)
			within, stop = context.WithDeadline(ctx, last)
			defer stop()
		}
		next := u.started.Add(repeatAfter[n] + rand.N(repeatJitter))
		if next.After(last) || !time.Now().Before(last) {
			break
		}
		select {
		case <-time.After(time.Until(next)):
		case <-ctx.Done(): // look says so
		}
	}
	tag, open, err := u.look(ctx, t)
	if open && err == nil {
		err = fmt.Errorf("%w: it is not stored so far", ErrRanOut)
	}
	return tag, err
}

func (u *Update) read() Request { return Request{Key: u.Key, Limit: int64(len(u.Body)) + 1} }

// send sends u once. It leaves the outcome open after a temporary failure.
func (u *Update) send(ctx, within context.Context, t Transport, repeat bool) (tag string, open bool, err error) {
	r := Request{Key: u.Key, MediaType: u.MediaType, Body: u.Body, On: u.On}
	leave, err := t.Place(within)
	if err == nil && within.Err() != nil { // the place came too late
		leave()
		err = within.Err()
	}
	if err != nil {
		return "", repeat && ctx.Err() == nil, err // the round's time is over, unless the caller gave up
	}
	first := !u.Sent
	u.Sent, u.started = true, time.Now()
	a, err := t.Send(ctx, r)
	leave()
	switch {
	case err != nil:
		u.Sent = !first // nothing went out
		return "", false, fmt.Errorf("%w: %w", ErrRefused, err)
	case a.temporary() || a.Status == 200 && a.Tag == "": // a read gives the tag
		return "", true, nil
	case a.Status == 200:
		return a.Tag, false, nil
	case a.Status == 412 && first:
		return "", false, ErrLost
	case a.Status != 412:
		return "", false, a.as(ErrFinal, "send")
	}
	// One read settles it, and is the round's last request. If it fails too, the next round begins with reads.
	tag, open, err = u.look(ctx, t)
	if open && err == nil { // the store refused its own tag, so something else was there meanwhile
		err = ErrOvertaken
	}
	return tag, false, err
}

func (u *Update) look(ctx context.Context, t Transport) (tag string, open bool, err error) {
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	a, err := t.Send(ctx, u.read())
	if err != nil {
		return "", false, fmt.Errorf("%w: %w", ErrRefused, err)
	}
	return u.shown(a)
}

// shown is what a read says of u. It leaves the outcome open, with an error, if the read failed for a moment, and
// without one if the object that u replaces is still there.
func (u *Update) shown(a Answer) (tag string, open bool, err error) {
	switch {
	case a.temporary():
		return "", true, a.as(ErrRanOut, "read")
	case a.Status == 200 && a.Tag == "": // it could be the one that u replaces
		return "", false, a.as(ErrFinal, "read, without a tag")
	case a.Status == 200 && bytes.Equal(a.Body, u.Body):
		return a.Tag, false, nil
	case a.Status == 200 && a.Tag == u.On:
		return "", true, nil
	case a.Status == 200 || a.Status == 404:
		return "", false, ErrOvertaken
	}
	return "", false, a.as(ErrFinal, "read")
}
