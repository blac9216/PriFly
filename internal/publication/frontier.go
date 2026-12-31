package publication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// CoordinationClient is the transport's client that reads and writes the coordination record.
const CoordinationClient = "coordination"

const samePace = 1100 * time.Millisecond // between two writes of one key (P4)

// ErrStopped says that another record is in place, so this generation publishes nothing until it is settled who may.
var ErrStopped = errors.New("this generation has stopped publishing")

// Proof proves a group from what the storage holds: *Prover.
type Proof interface {
	// Prove charges round, and a whole restore restores.
	Prove(ctx context.Context, g Group, round, restores *r2transport.Account) (*Receipt, error)
	Discard() // what it holds of the storage: the next proof reads the published position again
}

// Frontier is the published position, in the coordination record. It implements Port: a group is published by one update
// of the record, which carries the group's whole receipt. After a doubt the proof makes a new image itself.
type Frontier struct {
	key     string
	proof   Proof
	storage func(*r2transport.Account) storage.Transport

	mu  sync.Mutex
	now *Coordination // what is published
	tag string
	// opened is where the lineage of a takeover began. No record names it: until this generation publishes, the predecessor's position is what counts.
	opened *Receipt

	// Of the group that is being published. One call to Publish runs at a time.
	receipt *Receipt
	next    *Coordination
	update  *storage.Update
	proving bool // a round of the proof is over, and of the update
	sending bool
	unclear bool  // an update of this group was not simply answered
	refused error // another record is in place, and was not read yet
	stopped bool
	claim   *storage.Update // whose outcome isn't known
	claims  Claim           // what that one says
	sure    bool            // an update of this process was answered, so nothing of an earlier one is under way
	wrote   time.Time
}

// OpenFrontier reads the record. generation must be the one that it names.
func OpenFrontier(ctx context.Context, key string, generation int64, proof Proof, on func(*r2transport.Account) storage.Transport, a *r2transport.Account) (*Frontier, error) {
	f := &Frontier{key: key, proof: proof, storage: on, wrote: time.Now()} // an earlier process may have just written
	now, tag, err := ReadRecord(ctx, on(a), key)
	if err != nil {
		return nil, err
	} else if now.Generation != generation {
		return nil, fmt.Errorf("%w: the record is of generation %d, not %d", ErrStopped, now.Generation, generation)
	}
	f.now, f.tag = now, tag
	return f, nil
}

// ErrClaimed says that another adapter has the standby grant.
var ErrClaimed = errors.New("the standby grant is claimed already")

// Claim takes the standby grant for one adapter, by an update that changes nothing else of the record. So whoever read the
// record before can't write it any more. After storage.ErrLost or storage.ErrOvertaken the record has to be opened again.
// After any other error but ErrClaimed the same claim may be tried again, and no other one before its outcome is known.
func (f *Frontier) Claim(ctx context.Context, grant, adapter string, a *r2transport.Account) error {
	next := *f.now
	if next.Claim != nil && next.Claim.Grant == grant {
		return fmt.Errorf("%w: %s, by %s", ErrClaimed, grant, next.Claim.Adapter)
	}
	next.Claim = &Claim{grant, adapter}
	if f.claim != nil && f.claims != *next.Claim {
		return fmt.Errorf("the claim of %s by %s is still open", f.claims.Grant, f.claims.Adapter)
	} else if f.claim == nil {
		b, err := next.encode()
		if err != nil {
			return err
		}
		f.claim, f.claims = &storage.Update{Key: f.key, MediaType: recordType, Body: b, On: f.tag}, *next.Claim
	}
	if err := f.pace(ctx); err != nil {
		return err
	}
	tag, err := f.claim.Round(ctx, f.storage(a))
	f.wrote = time.Now() // also of what failed
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now, f.tag, f.claim, f.sure = &next, tag, nil, true
	return nil
}

// Now is the published record.
func (f *Frontier) Now() Coordination {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.now
}

// Proven is the published position, and the digest that its receipt records.
func (f *Frontier) Proven() (at uint64, image string, err error) {
	f.mu.Lock()
	r := f.now.Receipt
	if r == nil {
		r = f.opened
	}
	f.mu.Unlock()
	if r == nil {
		return 0, "", errors.New("the lineage is not open: nothing is recorded for it")
	}
	at, err = strconv.ParseUint(r.TXID, 16, 64)
	return at, r.Image, err
}

// Replaced is the receipt that the next update replaces: the last one, or the predecessor's after a takeover.
func (f *Frontier) Replaced() (*store.Receipt, error) {
	c := f.Now()
	p := &store.Receipt{Update: c.Update, Generation: c.Generation, Sequence: c.Sequence}
	r := c.Receipt
	if r == nil {
		p.Update, p.Generation, p.Sequence, r = c.Predecessor.Update, c.Predecessor.Generation, c.Predecessor.Sequence, c.Predecessor.Receipt
	}
	var err error
	p.Body, err = json.Marshal(r)
	return p, err
}

// Publish implements Port. Its first call for a group is the first round of each step, and every later call is one more
// round of the step that is not done. What is proved is not proved again.
func (f *Frontier) Publish(ctx context.Context, g Group, t *r2transport.Ticket) (err error) {
	round := func(before *bool) *r2transport.Account {
		if *before {
			return t.Retry
		}
		*before = true
		return t.First
	}
	if f.receipt != nil && (f.receipt.Last != g.Last || !slices.EqualFunc(f.receipt.Members, g.Commands, func(m Member, c string) bool { return m.Command == c })) {
		return fmt.Errorf("sequences %d to %d are not published yet", f.receipt.First, f.receipt.Last)
	}
	if f.now.Sequence != g.First-1 && f.now.Sequence != g.Last {
		return fmt.Errorf("sequence %d is published, and the group begins at %d", f.now.Sequence, g.First)
	}
	if f.receipt == nil {
		if f.receipt, err = f.proof.Prove(ctx, g, round(&f.proving), t.First); err != nil {
			f.receipt = nil
			return err
		}
	}
	if len(g.Commands) == 0 { // after a restart: what is stored is proved, and nothing is published
		f.receipt, f.proving = nil, false
		return nil
	}
	if f.refused != nil {
		if err := f.other(ctx, t.Retry); f.receipt == nil || err != nil {
			return err
		}
	}
	if f.stopped {
		return ErrStopped
	}
	if f.now.Sequence == g.Last { // by an update of an earlier process
		if !f.now.holds(f.now.Generation, f.receipt) {
			return fmt.Errorf("%w: sequence %d is published with another group", ErrStopped, g.Last)
		}
		f.unclear = true
		f.done(f.now, f.tag)
		return nil
	}
	if f.update == nil {
		next := f.now.after(f.receipt)
		b, err := next.encode()
		if err != nil {
			return err
		}
		f.next, f.update = next, &storage.Update{Key: f.key, MediaType: recordType, Body: b, On: f.tag, Sent: !f.sure}
	}
	if err := f.pace(ctx); err != nil {
		return err
	}
	tag, err := f.update.Round(ctx, f.storage(round(&f.sending)))
	f.wrote = time.Now()
	f.unclear = f.unclear || tag == ""
	switch {
	case errors.Is(err, storage.ErrLost) || errors.Is(err, storage.ErrOvertaken):
		f.refused = err // the next round reads what is there, so that no round sends more than it may
		return err
	case err != nil:
		return err
	}
	f.done(f.next, tag)
	return nil
}

// pace waits until the record may be written again.
func (f *Frontier) pace(ctx context.Context) error {
	select {
	case <-time.After(time.Until(f.wrote.Add(samePace))):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// other reads the record that is in place of an update. An update of an earlier process of this generation may have
// published the same group.
func (f *Frontier) other(ctx context.Context, a *r2transport.Account) error {
	now, tag, err := ReadRecord(ctx, f.storage(a), f.key)
	if err != nil && tag == "" {
		return errors.Join(f.refused, err)
	}
	f.refused = nil
	// With a tag, the error is of what is there. After another adapter's claim this one is over, also if that one has published
	// the same group.
	if f.stopped = err != nil || !now.holds(f.now.Generation, f.receipt) || !reflect.DeepEqual(now.Claim, f.now.Claim); !f.stopped {
		f.done(now, tag)
	}
	return nil
}

func (f *Frontier) done(now *Coordination, tag string) {
	if f.unclear {
		f.proof.Discard()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now, f.tag = now, tag
	f.receipt, f.next, f.update, f.proving, f.sending, f.unclear, f.sure = nil, nil, nil, false, false, false, true
}
