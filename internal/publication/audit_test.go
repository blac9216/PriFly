package publication

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/blac9216/PriFly/internal/r2transport"
	"github.com/blac9216/PriFly/internal/replica"
)

// keeper is a replica that gives back what was recorded, unless fails says why not.
type keeper struct {
	began []time.Duration // since the start
	start time.Time
	at    []uint64
	takes time.Duration
	fails func() error
	other bool
	runs  int
}

func (k *keeper) Restore(ctx context.Context, client string, at uint64, path string) error {
	if k.runs++; k.runs > 1 || client != AuditClient {
		panic("two audits at once, or another client")
	}
	defer func() { k.runs-- }()
	k.began, k.at = append(k.began, time.Since(k.start)), append(k.at, at)
	if err := os.WriteFile(path+".tmp", []byte("half"), 0o600); err != nil { // Litestream's, until it ends
		return err
	}
	select {
	case <-time.After(k.takes):
	case <-ctx.Done():
		return ctx.Err()
	}
	if k.fails != nil {
		if err := k.fails(); err != nil {
			return err
		}
	}
	if k.other {
		at++
	}
	return errors.Join(os.WriteFile(path+".tmp", fmt.Append(nil, at), 0o600), os.Rename(path+".tmp", path))
}

// A restore that isn't what was recorded, or that ends too late, is no audit. Its room is given back.
func TestOneAudit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		k, away, ctx := &keeper{start: time.Now()}, errors.New("away"), t.Context()
		grant, err := (&r2transport.Adapter{Name: "x", Generation: 1, Short: func(*r2transport.Account, r2transport.Room) bool { return true }}).Open(r2transport.Grant{ID: "g", Generation: 1, Adapter: "x", Class: r2transport.Ordinary, Prefixes: []string{"db/1/"}, Room: r2transport.Room{Requests: 100}, Until: time.Now().Add(auditWait)})
		if err != nil {
			t.Fatal(err)
		}
		at := func() (uint64, string, error) { return 5, digest("5"), nil }
		sixty := func() int { return 60 }
		if got := (&Planner{at: 7, files: 7, lists: 2, Position: func() uint64 { return 9 }}).Audit(); got != 2*(7+2+2*2) {
			t.Errorf("room for %d requests", got)
		}
		a := &Auditor{Replica: k, Meter: &r2transport.Meter{}, Dir: t.TempDir(), Published: at, Reads: sixty} // so each needs what the one before gave back
		a.Meter.Use(CompactionClient, grant)
		for _, c := range []struct {
			what string
			set  func()
			err  error
		}{
			{"it matches", func() {}, nil},
			{"another image", func() { k.other = true }, replica.ErrMismatch},
			{"no storage", func() { k.fails = func() error { return away } }, away},
			{"none published", func() { a.Published = func() (uint64, string, error) { return 0, "", away } }, away},
			{"no room", func() { a.Reads = func() int { return 101 } }, context.DeadlineExceeded},
			{"no grant can have the room", func() { a.Reads = func() int { return 1 << 20 } }, r2transport.ErrTooLarge},
			{"it hangs", func() { k.takes = time.Hour }, context.DeadlineExceeded},
		} {
			k.takes, k.other, k.fails, a.Published, a.result, a.Reads = time.Second, false, nil, at, nil, sixty
			c.set()
			start, more := time.Now(), make(chan error, 1)
			go func() { // somebody else waits for the room meanwhile
				time.Sleep(time.Millisecond)
				ctx, stop := context.WithTimeout(ctx, auditWait)
				defer stop()
				part, err := a.Meter.Reserve(ctx, CompactionClient, r2transport.Room{Requests: 60})
				if err == nil {
					part.Release()
				}
				more <- err
			}()
			ctx, stop := context.WithTimeout(ctx, map[bool]time.Duration{true: time.Second, false: time.Hour}[c.what == "no room"])
			err := a.Audit(ctx)
			if stop(); !errors.Is(err, c.err) || time.Since(start) > auditWait || c.err == r2transport.ErrTooLarge && time.Since(start) > 0 {
				t.Errorf("%s: %v after %s", c.what, err, time.Since(start))
			}
			if err := <-more; err != nil && c.what != "it hangs" { // the grant is over by then
				t.Errorf("%s: its room isn't given back: %v", c.what, err)
			}
			if left, _ := filepath.Glob(filepath.Join(a.Dir, "audit*")); len(left) != 0 {
				t.Errorf("%s: %v stays", c.what, left)
			}
			if _, err := a.Meter.Charge(AuditClient, r2transport.Request{Method: "GET"}); !errors.Is(err, r2transport.ErrNoGrant) {
				t.Errorf("%s: the audit's account stays open: %v", c.what, err)
			}
			if got := a.Result(); (got != nil) != (c.err == nil) || got != nil && (got.Position != 5 || got.Image != digest("5") || !got.At.Equal(start.Add(time.Second)) || !got.Held.IsZero()) {
				t.Errorf("%s: %+v", c.what, got)
			}
		}
	})
}
