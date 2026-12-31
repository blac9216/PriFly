package publication

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/storage"
)

// ErrNotShown says that the record is not of the Factory and generation that the owner was shown, so nothing was taken over.
var ErrNotShown = errors.New("the published record is no longer the one that was shown")

// Takeover makes the owner's next generation of a Factory. It never goes on by itself, and has no part in who should. A
// takeover that failed is over: the next one is another generation, and begins at the same published position.
//
// Nothing may use it yet: a claimed generation can't publish.
type Takeover struct {
	*Grants
	Key      string
	Shown    *Coordination // to the owner. The Adapter is of the generation after it
	Lineages string        // the folder with every generation's lineage
	Prefixes []string      // what every generation uses beside its lineage
	On       func(*r2transport.Account) storage.Transport
	Proof    Proof

	Room    *r2transport.Account // what all of this may use
	control *grant
}

// Claim makes this the only generation that may publish, by one update of the record. The publications of the old
// generation race with it, and one that was first is taken over with the rest. After any error this takeover is over.
func (t *Takeover) Claim(ctx context.Context) (*Frontier, error) {
	var err error
	t.control = t.controls(Taken{t.Generation(), name("stg"), t.Adapter.Name})
	t.control.Until = time.Now().Add(10 * time.Minute)
	if t.control.Account, err = t.Adapter.Open(t.control.Grant); err != nil {
		return nil, err
	}
	if t.Room, err = t.control.Reserve(t.control.Room, 0); err != nil { // it outlasts the grant's time
		return nil, err
	}
	f := &Frontier{key: t.Key, proof: t.Proof, storage: t.On, wrote: time.Now()} // an earlier process may have just written
	for {
		if err := f.pace(ctx); err != nil { // before the read, so that little is published between it and the update
			return nil, err
		}
		now, tag, err := ReadRecord(ctx, t.On(t.Room), t.Key)
		if err != nil {
			return nil, err
		} else if now.Factory != t.Shown.Factory || now.Generation != t.Shown.Generation {
			return nil, fmt.Errorf("%w: it is of generation %d of Factory %s", ErrNotShown, now.Generation, now.Factory)
		}
		next := now.succeeded(t.Lineage(t.Generation()), Taken{t.Generation(), t.control.ID, t.Adapter.Name})
		b, err := next.encode()
		if err != nil {
			return nil, err
		}
		u := storage.Update{Key: t.Key, MediaType: recordType, Body: b, On: tag}
		tag, err = u.Round(ctx, t.On(t.Room))
		f.wrote = time.Now()
		if errors.Is(err, storage.ErrLost) || errors.Is(err, storage.ErrOvertaken) {
			continue // the old generation published, or another takeover was first
		} else if err != nil {
			return nil, err
		}
		f.now, f.tag, f.sure = next, tag, true
		return f, nil
	}
}

// Generation is the one that this makes.
func (t *Takeover) Generation() int64 { return t.Shown.Generation + 1 }

// Lineage is a generation's. No generation is ever used again, because each is made by an update that only one wins. So no
// lineage is, and those of takeovers that failed are known.
func (t *Takeover) Lineage(generation int64) string {
	return fmt.Sprintf("%s%d/", t.Lineages, generation)
}

// Taken says which grant a takeover used, and which process that was.
type Taken struct {
	Generation int64  `json:"generation"`
	Grant      string `json:"grant"`
	Adapter    string `json:"adapter"`
}

// controls is a takeover's grant. Nobody can publish it before its first use, so the owner's command is what allows it,
// the claim names it in the record, and the first publication afterwards saves it.
func (t *Takeover) controls(by Taken) *grant {
	g := r2transport.Grant{ID: by.Grant, Generation: by.Generation, Adapter: by.Adapter, Class: r2transport.Control, Prefixes: append([]string{t.Shown.last().Prefix, t.Lineage(by.Generation)}, t.Prefixes...), Room: r2transport.Most(r2transport.Control)}
	return &grant{Grant: g}
}

// last is the last position that was published, by whichever generation.
func (c *Coordination) last() *Predecessor {
	if c.Receipt == nil {
		return c.Predecessor
	}
	return &Predecessor{c.Update, c.Generation, c.Sequence, c.TXID, c.Lineage, c.Prefix, c.Receipt}
}

// succeeded is the record of the generation after c, which by makes. The last receipt of all stays in it, until that one
// publishes. Who took the last standby grant stays too: nothing else says so.
func (c *Coordination) succeeded(lineage string, by Taken) *Coordination {
	from := c.last()
	return &Coordination{Kind: c.Kind, Version: c.Version, Factory: c.Factory, Generation: c.Generation + 1, Lifecycle: "INITIALIZING", Sequence: from.Sequence, TXID: from.TXID,
		Lineage: lineage, Prefix: lineage, Update: newUpdateID(), Replaces: &c.Update, Predecessor: from, Claim: c.Claim, Takeovers: append(slices.Clone(c.Takeovers), by)}
}
