package publication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// ErrStillOpen says that something sent under an old grant might still arrive, so the grant keeps counting in full.
var ErrStillOpen = errors.New("an old grant's requests may still arrive")

// ErrNotNamed says that the live grant names too few prefixes for an inventory, so it fails until another one is issued.
var ErrNotNamed = errors.New("the live grant doesn't name every prefix that an earlier one had")

// Gone is what is known of the adapters before this one.
type Gone struct {
	// Ended says when the process that used a grant was proved to have ended. No proof is an error, and so is no time. A
	// standby grant names no adapter: only its claim says who used it. The one that nobody claimed yet isn't asked for.
	Ended func(grant, adapter string) (time.Time, error)
	// SignedFor is how long the storage takes a request after the date in it, and Ahead how far the clock that wrote the
	// date may have been ahead. Zero means that nobody knows, and then no grant is over.
	SignedFor, Ahead time.Duration
	// Stored is the size of everything stored under a prefix. It fails unless it saw everything. It sends as InventoryClient.
	Stored func(ctx context.Context, prefix string) (int64, error)
}

// InventoryClient is who asks for an inventory, and inventoryRoom is set aside for it: a request for each 1,000 objects.
const InventoryClient = "inventory"

var inventoryRoom = r2transport.Room{Requests: 2000}

// inventory is what the storage holds, taken once nothing sent under the grants of gone can arrive any more.
type inventory struct {
	gone        []*grant
	sum, stored int64 // stored is what the retired grants counted for when it was begun
}

// Inventory looks for open grants that this adapter didn't open, and takes an inventory of the storage in place of those
// that are proved to be over. It waits for its room, and asks for a renewal if need be, so Run must be going. The next
// renewal retires them by it, or none if another grant was retired meanwhile: call it again then. The others keep
// counting in full beside it, and kept says why. It lists nothing if no grant can be retired.
//
// It lists every prefix that any grant ever had, under the live grant, which refuses a prefix that it doesn't name. So
// whoever issues a grant has to name all earlier prefixes in it. If one is missing, that is ErrNotNamed, before anything
// is asked for or sent.
func (g *Grants) Inventory(ctx context.Context, l *Lane, gone Gone) (kept []error, err error) {
	g.counting.Lock()
	defer g.counting.Unlock()
	g.mu.Lock()
	g.found = nil
	g.mu.Unlock()
	var found inventory
	var prefixes []string // a grant that is opened later counts in full, whatever it names
	if err := l.snapshot.Read(func(v *store.View) error {
		open, err := v.OpenGrants(ctx)
		stands, err2 := newest(open, r2transport.Standby)
		if err = errors.Join(err, err2); err != nil {
			return err
		}
		for _, b := range open {
			s := &grant{record: b}
			if err := json.Unmarshal(b, &s.Grant); err != nil {
				return err
			}
			if s.Adapter == g.Adapter.Name || s.ID == g.claimed || stands != nil && s.ID == stands.ID {
				continue
			}
			ended, err := gone.Ended(s.ID, s.Adapter)
			since := time.Since(ended) // below zero for a time to come. The other two aren't added: a sum may pass an int64
			if err == nil && (ended.IsZero() || gone.SignedFor <= 0 || gone.Ahead <= 0 || since <= gone.SignedFor || since-gone.SignedFor <= gone.Ahead) {
				err = fmt.Errorf("its process ended at %s, and the storage takes a signed request for %s, by a clock up to %s ahead", ended, gone.SignedFor, gone.Ahead)
			}
			switch {
			case err != nil:
				kept = append(kept, fmt.Errorf("%w: %s: %w", ErrStillOpen, s.ID, err))
			case len(found.gone) == mostRetired:
				kept = append(kept, fmt.Errorf("%s is left for the next inventory", s.ID))
			default:
				found.gone = append(found.gone, s)
			}
		}
		prefixes, err = v.GrantPrefixes(ctx)
		return err
	}); err != nil || len(found.gone) == 0 {
		return kept, err
	}
	if live := g.live.Load(); live != nil {
		for _, old := range prefixes {
			if !slices.ContainsFunc(live.Prefixes, func(named string) bool { return strings.HasPrefix(old, named) }) {
				return kept, fmt.Errorf("%w: %s has no %q", ErrNotNamed, live.ID, old)
			}
		}
	}
	part, err := g.room(ctx, inventoryRoom)
	if err != nil {
		return kept, err
	}
	defer func() { part.Release(); g.Meter.Wake() }()
	g.Meter.Use(InventoryClient, part)
	if err := l.snapshot.Read(func(v *store.View) (err error) { found.stored, _, err = v.Storage(ctx); return err }); err != nil {
		return kept, err
	}
	for _, p := range prefixes {
		n, err := gone.Stored(ctx, p)
		if err != nil {
			return kept, err
		} else if n < 0 || n > math.MaxInt64-found.sum {
			return kept, fmt.Errorf("%w: %d bytes under %s", r2transport.ErrNoInventory, n, p)
		}
		found.sum += n
	}
	full := l.snapshot.Read(func(v *store.View) error { return g.refuses(ctx, v, g.live.Load()) })
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.found = &found; full != nil { // there may be room for all work again
		g.ask(g.live.Load())
	}
	return kept, nil
}

// room waits until the live grant has r.
func (g *Grants) room(ctx context.Context, r r2transport.Room) (*r2transport.Account, error) {
	for {
		wait, live := g.Meter.More(), g.live.Load()
		if live == nil {
			return nil, r2transport.ErrNoGrant
		}
		part, err := live.Reserve(r, 0)
		if !errors.Is(err, r2transport.ErrNoRoom) || errors.Is(err, r2transport.ErrTooLarge) {
			return part, err
		}
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// fresh forgets an inventory if a grant was retired since it was begun, which may have stored more.
func (g *Grants) fresh(ctx context.Context, v *store.View) error {
	if g.found == nil {
		return nil
	}
	stored, _, err := v.Storage(ctx)
	stale := stored != g.found.stored
	for _, o := range g.found.gone {
		_, retired, err2 := saved(ctx, v, o.ID)
		stale, err = stale || retired, errors.Join(err, err2)
	}
	if err == nil && stale {
		g.found = nil
	}
	return err
}
