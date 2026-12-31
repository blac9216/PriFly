package publication

import (
	"context"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/store"
)

// So the first grant decides whether a recovery root can ever be stored.
func TestARenewalTakesOverTheFolders(t *testing.T) {
	for n, folders := range map[int][]any{1: {"a/"}, 2: {"a/", "roots/"}} {
		funded(t, func(t *testing.T, ctx context.Context, p *funds) {
			w := issue(2, 1<<30)
			w.Records[0]["prefixes"] = folders
			p.submit(t, ctx, w.Command, func(*store.View) (store.Write, error) { return store.Write{Records: w.Records, Events: w.Events}, nil })
			if err := p.opens(p.Grants, 2); err != nil {
				t.Fatal(err)
			}
			go p.Run(ctx, p.lane)
			for range 2 {
				p.renews(t)
			}
			ended, err := p.Meter.Charge("factory", r2transport.Request{Method: "PUT", Key: "roots/x"})
			if err == nil {
				ended(r2transport.Record{})
			}
			if (err == nil) != (n == 2) || err != nil && !strings.Contains(err.Error(), `"roots/x" is outside`) {
				t.Errorf("%v: %v", folders, err)
			}
		})
	}
}
