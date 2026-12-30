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

// ErrTooLarge says that no other grant can help: one publication needs more than a ticket may hold, or somebody more than
// a new grant would have.
var ErrTooLarge = errors.New("beyond what any storage grant has")

// Ticket is the room of one publication, set aside before anything is committed. It outlives its grant's deadline.
type Ticket struct {
	First *Account // for the first round of every step
	Retry *Account // for the later rounds
	whole *Account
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
	return &Ticket{first, later, whole}, errors.Join(err, err2)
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
