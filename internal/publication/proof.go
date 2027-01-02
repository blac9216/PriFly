package publication

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// Replica copies the database to the storage: *replica.Litestream.
type Replica interface {
	Sync(ctx context.Context) (at uint64, err error)
	Digests() (program, config string)
	Restore(ctx context.Context, client string, at uint64, path string) error
}

// The transport's clients of a proof: Litestream itself, and the reader of new files. Each is charged to the round that
// runs, and to none between two.
const LitestreamClient, ReaderClient = "litestream", "reader"

// CompactionClient is who the rest of Litestream's requests are charged as: its compaction and its snapshots, and all
// that it sends between two rounds. No proof needs them, and one file may be as large as the database, so they are the
// open ordinary grant's.
const CompactionClient = "compaction"

// LitestreamClients are those that Grants.Clients must have for Litestream.
var LitestreamClients = []string{CompactionClient}

// Prover proves that the storage holds a group, by what it reads back from there. One proof runs at a time.
type Prover struct {
	Local   Local
	Factory string
	Replica Replica
	Reader  storage.Transport // for ReaderClient
	Meter   *r2transport.Meter
	Image   *replica.Image // at the published position, or none yet
	// Published is the published position, with the digest that was recorded for it.
	Published func() (at uint64, image string, err error)
	// Whole is what one restore needs: a Planner's. Without it, no restore is refused for lack of room before it begins.
	Whole func() r2transport.Room
	// Restored is told how each restore of the published position ended: an Auditor's. It may be nil.
	Restored func(at uint64, image string, err error)
	Lineage  string // the replica's prefix. It ends in "/"

	synced int64  // the last sequence that was copied
	at     uint64 // the position that this left. No new image goes on with it, because it may be the reason for the doubt
}

// Silence refuses every request that is charged through the Meter, as long as this process runs: Litestream's own, a plan's
// and an upload's too. The lane's OnStop calls it.
func (p *Prover) Silence() { p.Meter.Silence() }

// Charge is the transport's Charge, in place of the Meter's. A proof's sync sends new files of level 0, and lists.
func (p *Prover) Charge(client string, r r2transport.Request) (func(r2transport.Record), error) {
	if client != LitestreamClient {
		return p.Meter.Charge(client, r)
	}
	if r.Key == "" || r.Method == "PUT" && strings.HasPrefix(r.Key, p.Lineage+"0000/") {
		if ended, err := p.Meter.Charge(client, r); !errors.Is(err, r2transport.ErrNoGrant) {
			return ended, err
		}
	}
	return p.Meter.Charge(CompactionClient, r)
}

// Prove proves that g, which is everything that is committed and not published, is stored, and charges round. A
// restore of the published position is charged to restores, in a later round too. After
// an error it may be called again with g, and does not repeat what was reached. The group stays unresolved then, and
// after ErrDamaged and replica.ErrMismatch that may need more than another round.
func (p *Prover) Prove(ctx context.Context, g Group, round, restores *r2transport.Account) (*Receipt, error) {
	program, config := p.Replica.Digests()
	r := &Receipt{Kind: "INCREMENTAL", Lineage: p.Lineage, First: g.First, Last: g.Last, Tools: Tools{program, config, reader()}}
	if int64(len(g.Commands)) != g.Last-g.First+1 {
		return nil, fmt.Errorf("sequences %d to %d with %d commands are no group", g.First, g.Last, len(g.Commands))
	}
	var want [][]byte
	for i, c := range g.Commands {
		s, found, err := p.Local.Result(ctx, c)
		if err != nil {
			return nil, err
		} else if !found || s.Sequence != g.First+int64(i) {
			return nil, fmt.Errorf("command %s is not committed as sequence %d", c, g.First+int64(i))
		}
		sum := sha256.Sum256(s.Result)
		want, r.Members = append(want, s.Result), append(r.Members, Member{c, hex.EncodeToString(sum[:])})
	}
	for _, c := range []string{LitestreamClient, ReaderClient} {
		p.Meter.Use(c, round)
		defer p.Meter.Use(c, nil)
	}
	advance := func() error {
		if p.at == 0 || p.synced != g.Last {
			at, err := p.Replica.Sync(ctx)
			if err != nil {
				return err
			}
			p.synced, p.at = g.Last, at
		}
		err := p.Image.Advance(ctx, p.Reader, p.Lineage, p.at, func(v *store.View) error {
			if v.Factory() != p.Factory || v.Sequence() != g.Last {
				return fmt.Errorf("it is Factory %s at sequence %d, not %s at %d", v.Factory(), v.Sequence(), p.Factory, g.Last)
			}
			for i, c := range g.Commands { // a caller who gives up now is no doubt about the image
				if s, _, err := v.Result(context.WithoutCancel(ctx), c); err != nil || s.Sequence != g.First+int64(i) || !bytes.Equal(s.Result, want[i]) {
					return fmt.Errorf("the result of command %s is not the committed one (%v)", c, err)
				}
			}
			return nil
		})
		if errors.Is(err, replica.ErrDoubt) {
			p.Discard()
		} else if errors.Is(err, replica.ErrMismatch) { // the image from before is back
			p.at = 0
		}
		return err
	}
	seeded := p.Image.At == 0
	err := error(nil)
	if !seeded {
		err = advance()
	}
	if seeded || errors.Is(err, replica.ErrDoubt) { // only an image of the published position may take its place, and once in a round
		if err = p.seed(ctx, restores); err != nil {
			return nil, err
		}
		if err = advance(); errors.Is(err, replica.ErrDoubt) {
			err = fmt.Errorf("%w: %w", ErrDamaged, err)
		}
	}
	if errors.Is(err, replica.ErrMismatch) && p.Restored != nil { // the stored file is wrong, or the local one that it was made of
		if at, recorded, e := p.Published(); e == nil {
			p.Restored(at, recorded, err)
		}
	}
	if err != nil {
		return nil, err
	}
	r.TXID, r.Image = fmt.Sprintf("%016x", p.at), p.Image.SHA256
	return r, nil
}

// reader is the library that reads the replica's files, or empty if it isn't the released one.
func reader() string {
	const path = "github.com/superfly/ltx"
	info, _ := debug.ReadBuildInfo()
	for _, m := range info.Deps {
		if m.Path == path && m.Replace == nil {
			return path + " " + m.Version
		}
	}
	return ""
}
