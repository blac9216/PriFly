package r2transport

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sync"
)

// Asked is what makes two requests the same. A listing has no key.
type Asked struct{ Method, Key, Query, Range string }

// End is what the storage answered to a request in the end.
type End string

// The ends. Any other final answer is its status, such as "404": the object is missing, or "412": it has changed.
const (
	Succeeded End = "succeeded"
	Failed    End = "failed for a moment"
	Refused   End = "refused"
	UnderWay  End = "under way"
)

func endOf(r Record) End {
	switch s := r.Status; {
	case r.Err != nil || s < 200 || s == 408 || s == 429 || s >= 500:
		return Failed
	case s < 300:
		return Succeeded
	case s < 400 || s == 404 || s == 412:
		return End(fmt.Sprint(s))
	}
	return Refused
}

func (a *Account) end(asked Asked, rec Record) {
	a.mu.Lock()
	defer a.mu.Unlock()
	*a.out--
	if endOf(rec) == Succeeded {
		delete(a.unsent, asked.Key)
	}
	if a.from != nil {
		a.asking[asked]--
		a.ends[asked] = endOf(rec)
	}
}

// Ends says what became of each request that was charged to this part of a grant. A request that was sent again counts
// once, by its last answer, and is under way as long as one of its sends is. A success of another one hides nothing.
func (a *Account) Ends() map[Asked]End {
	a.mu.Lock()
	defer a.mu.Unlock()
	ends := maps.Clone(a.ends)
	for asked, n := range a.asking {
		if n > 0 {
			ends[asked] = UnderWay
		}
	}
	return ends
}

// ErrNoGrant says that no account is open for a client, and nothing was sent.
var ErrNoGrant = errors.New("no storage grant is open")

// Meter charges each client to the account that is open for it.
type Meter struct {
	mu     sync.Mutex
	now    map[string]*Account
	more   chan struct{} // closed when there may be more room
	silent bool
}

// More returns a channel that is closed when there may be more room. Get it before you ask for room.
func (m *Meter) More() <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.more == nil {
		m.more = make(chan struct{})
	}
	return m.more
}

// Wake lets those who wait for room ask again. Call it after room was given back, or another account was opened.
func (m *Meter) Wake() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.more != nil {
		close(m.more)
		m.more = nil
	}
}

// Use charges the client's requests to a from now on, or refuses them all if a is nil. A request that is under way stays
// with the account that it was charged to.
func (m *Meter) Use(client string, a *Account) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.now == nil {
		m.now = map[string]*Account{}
	}
	m.now[client] = a
}

func (m *Meter) of(client string) *Account {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.now[client]
}

// Reserve takes room out of the account that is open for a client. It waits until a live grant has it, or fails if none
// can: somebody gives some back, or a renewal comes.
func (m *Meter) Reserve(ctx context.Context, client string, r Room) (*Account, error) {
	for {
		more := m.More()
		if a := m.of(client); a != nil {
			if part, err := a.Reserve(r, 0); err == nil || errors.Is(err, ErrTooLarge) {
				return part, err
			}
		}
		select {
		case <-more:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Charge is a Transport's. Once Use has returned, nothing more is charged to the account before.
func (m *Meter) Charge(client string, r Request) (func(Record), error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.charge(m.now[client], r)
}

func (m *Meter) charge(a *Account, r Request) (func(Record), error) {
	if a == nil || m.silent {
		return nil, ErrNoGrant
	}
	return a.Charge(r)
}

// Silence refuses every request from now on, whatever Use opens later, and also what an upload has reserved.
func (m *Meter) Silence() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.silent = true
}
