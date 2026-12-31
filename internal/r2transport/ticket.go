package r2transport

import (
	"errors"
	"fmt"
)

// ticketMost is the most that one publication may reserve (P12b), and retry the part of it that only the later rounds of
// a failed step may use: 24 rounds of 8 requests (D4 amendment 1).
var (
	ticketMost = Room{256 << 20, 1024, 8192}
	retry      = Room{64 << 20, 192, 192}
)

// A ticket has rounds later rounds for all steps together, and each sends at most requests, and one file once.
const rounds, requests = 24, 8

// ErrTooLarge says that no other grant can help: one publication needs more than a ticket may hold, or somebody more than
// a new grant would have.
var ErrTooLarge = errors.New("beyond what any storage grant has")

// Ticket is the room of one publication, set aside before anything is committed. It outlives its grant's deadline.
type Ticket struct {
	First *Account // for the first round of every step
	Retry *Account // for the later rounds
	whole *Account
	later int // rounds that sent something
}

// Whole is what a publication's ticket takes from a grant: its bound, and the reserve for its later rounds.
func Whole(bound Room) Room {
	return Room{bound.Bytes + retry.Bytes, bound.Writes + retry.Writes, bound.Requests + retry.Requests}
}

// Ticket sets aside what a publication needs at most, and the reserve for its later rounds, or nothing.
func (a *Account) Ticket(bound Room) (*Ticket, error) {
	if bound.negative() || !ticketMost.Holds(retry, bound) {
		return nil, fmt.Errorf("%w: %+v", ErrTooLarge, bound)
	}
	whole, err := a.Reserve(Whole(bound), 0)
	if err != nil {
		return nil, err
	}
	first, err := whole.Reserve(bound, 0)
	later, err2 := whole.Reserve(retry, 0)
	return &Ticket{First: first, Retry: later, whole: whole}, errors.Join(err, err2)
}

// Class is what the grant that pays for the ticket is for.
func (t *Ticket) Class() Class {
	a := t.First
	for a.from != nil {
		a = a.from
	}
	return a.Class
}

// LargestTicket sets aside the room of the largest ticket, for one whose bound isn't known yet.
func (a *Account) LargestTicket() (*Account, error) { return a.Reserve(ticketMost, 0) }

// Round is the ticket for one round: Retry is its own, and nobody else uses the reserve until it ended. End says why no
// other round can follow, if none can.
func (t *Ticket) Round() (round *Ticket, end func() error, err error) {
	t.Retry.mu.Lock()
	bytes := t.Retry.left.Bytes
	clear(t.First.unsent) // what an earlier round left may be stored by now
	t.Retry.mu.Unlock()
	part, err := t.Retry.Reserve(Room{bytes, requests, requests}, 1)
	if err != nil {
		return nil, nil, err
	}
	part.unsent = t.First.unsent // a round pays with either
	return &Ticket{First: t.First, Retry: part}, func() error {
		part.Release()
		part.mu.Lock()
		defer part.mu.Unlock()
		if part.left != part.all { // what fails here, and not at the storage, uses up no round
			t.later++
		}
		for _, size := range part.unsent {
			if size > t.Retry.left.Bytes {
				return fmt.Errorf("%w: a file is larger than what the later rounds have left", ErrNoRoom)
			}
		}
		if t.later >= rounds {
			return fmt.Errorf("%w: all %d later rounds were used", ErrNoRoom, rounds)
		}
		return nil
	}, nil
}

// Refused says whether the storage's last answer to any of the ticket's requests was that it may not do this.
func (t *Ticket) Refused() bool {
	for _, a := range []*Account{t.First, t.Retry} {
		for _, end := range a.Ends() {
			if end == Refused {
				return true
			}
		}
	}
	return false
}

// Over ends the ticket. It refuses each later write of key, and says whether an earlier one may be stored, also in doubt.
func (t *Ticket) Over(key string) bool {
	t.whole.mu.Lock()
	defer t.whole.mu.Unlock()
	sent, end := t.whole.written[key], t.First.ends[Asked{Method: "PUT", Key: key}]
	t.whole.each, t.whole.written[key] = 1, 1
	return sent > 1 || sent == 1 && end != Refused && end != "404" && end != "412"
}

// Grow makes the ticket large enough for bound. Nothing may be charged to it yet. After an error it is as it was.
func (t *Ticket) Grow(bound Room) error {
	if bound.negative() || !ticketMost.Holds(retry, bound) {
		return fmt.Errorf("%w: %+v", ErrTooLarge, bound)
	}
	t.whole.mu.Lock()
	defer t.whole.mu.Unlock()
	from, had := t.whole.from, t.First.all
	more := Room{max(0, bound.Bytes-had.Bytes), max(0, bound.Writes-had.Writes), max(0, bound.Requests-had.Requests)}
	if err := from.open(); err != nil {
		return err
	}
	left := from.left.less(more)
	if left.negative() {
		return fmt.Errorf("%w: %+v more is asked for, and %+v is left", ErrNoRoom, more, from.left)
	}
	from.left = left
	for _, a := range []*Account{t.First, t.whole} {
		a.all = Room{a.all.Bytes + more.Bytes, a.all.Writes + more.Writes, a.all.Requests + more.Requests}
	}
	t.First.left = Room{t.First.left.Bytes + more.Bytes, t.First.left.Writes + more.Writes, t.First.left.Requests + more.Requests}
	return nil
}

// From reports whether the ticket was taken from a.
func (t *Ticket) From(a *Account) bool { return t.whole.from == a }

// Holds reports whether what is left is enough for a publication that needs bound, with the whole reserve beside it.
func (t *Ticket) Holds(bound Room) bool {
	t.First.mu.Lock()
	defer t.First.mu.Unlock()
	return t.First.left.Holds(bound) && t.Retry.left.Holds(retry)
}

// Release gives back what was not used.
func (t *Ticket) Release() {
	for _, a := range []*Account{t.First, t.Retry, t.whole} {
		a.Release()
	}
}
