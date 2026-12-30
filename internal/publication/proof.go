package publication

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"runtime/debug"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
	"github.com/blac9216/PriFly/internal/storage"
	"github.com/blac9216/PriFly/internal/store"
)

// Replica copies the database to the storage: *replica.Litestream.
type Replica interface {
	Sync(ctx context.Context) (at uint64, err error)
	Digests() (program, config string)
}

// The transport's clients of a proof: Litestream itself, and the reader of new files. Each is charged to the round that
// runs, and to none between two.
const LitestreamClient, ReaderClient = "litestream", "reader"

// Prover proves that the storage holds a group, by what it reads back from there. One proof runs at a time.
type Prover struct {
	Local   Local
	Factory string
	Replica Replica
	Reader  storage.Transport // for ReaderClient
	Meter   *r2transport.Meter
	Image   *replica.Image // at the published position
	Lineage string         // the replica's prefix. It ends in "/"
}

// Prove proves that g, which is everything that is committed and not published, is stored, and charges round. After
// an error it may be called again with g. The group stays unresolved then, and replica.ErrDoubt and replica.ErrWhole
// need more than another round.
func (p *Prover) Prove(ctx context.Context, g Group, round *r2transport.Account) (*Receipt, error) {
	program, config := p.Replica.Digests()
	r := &Receipt{Kind: "INCREMENTAL", Lineage: p.Lineage, First: g.First, Last: g.Last, Tools: Tools{program, config, reader()}}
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
	at, err := p.Replica.Sync(ctx)
	if err != nil {
		return nil, err
	}
	if err := p.Image.Advance(ctx, p.Reader, p.Lineage, at, func(v *store.View) error {
		if v.Factory() != p.Factory || v.Sequence() != g.Last {
			return fmt.Errorf("it is Factory %s at sequence %d, not %s at %d", v.Factory(), v.Sequence(), p.Factory, g.Last)
		}
		for i, c := range g.Commands { // a caller who gives up now is no doubt about the image
			if s, _, err := v.Result(context.WithoutCancel(ctx), c); err != nil || s.Sequence != g.First+int64(i) || !bytes.Equal(s.Result, want[i]) {
				return fmt.Errorf("the result of command %s is not the committed one (%v)", c, err)
			}
		}
		return nil
	}); err != nil {
		return nil, err
	}
	r.TXID, r.Image = fmt.Sprintf("%016x", at), p.Image.SHA256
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
