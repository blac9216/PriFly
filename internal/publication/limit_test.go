package publication

import (
	"errors"
	"strings"
	"testing"

	"github.com/blac9216/PriFly/internal/store"
)

func TestTheStorageLimitHolds(t *testing.T) {
	const gib = 1 << 30
	r := start(t)
	admit := func(more int64) (err error) {
		return errors.Join(r.snap.Read(func(v *store.View) error { err = Admit(bg, v, more); return nil }), err)
	}
	// save publishes a grant as command n, and then what retires it, if anything.
	save := func(n int, bytes int64, retired ...map[string]any) {
		t.Helper()
		rec := map[string]any{"kind": "storage_grant", "schema_version": 1, "id": tid("stg", n), "revision": int64(1), "generation": 7, "adapter": "x",
			"class": "ORDINARY", "prefixes": []any{"a/"}, "bytes": bytes, "writes": 1, "requests": 1, "seconds": 600}
		for i := range 1 + len(retired) {
			if i > 0 {
				rec["revision"], rec["retired"] = int64(2), retired[0]
			}
			w := store.Write{Command: command(2*n+i, "grant", "a"), Records: []map[string]any{rec}, Events: []store.Event{{ID: tid("evt", 2*n+i), Type: "grant.saved", TypeVersion: 1,
				Subject: store.Ref{Kind: "storage_grant", ID: tid("stg", n), Revision: rec["revision"].(int64)}}}}
			_, err := r.db.Write(bg, w)
			g, err2 := r.pub.committed(bg)
			if err := errors.Join(err, err2, r.pub.publish(bg, g, nil)); err != nil {
				t.Fatal(err)
			}
		}
	}
	most := func(more int64) {
		t.Helper()
		if err := admit(more); err != nil {
			t.Error(err)
		}
		for _, over := range []int64{more + 1, 1<<63 - 1, -1} {
			if err := admit(over); !errors.Is(err, ErrStorageFull) || strings.Contains(err.Error(), "%!") {
				t.Errorf("%d more: %v", over, err)
			}
		}
	}
	if err := admit(0); !errors.Is(err, ErrStorageFull) || !errors.Is(err, store.ErrNoGrants) {
		t.Errorf("with nothing known: %v", err)
	}
	save(1, gib)
	most(31 * gib) // 40 less the 8 that are kept back, and the open grant
	save(2, gib, map[string]any{"by": "FINAL_SUM", "bytes": 5})
	most(31*gib - 5)
	save(3, gib, map[string]any{"by": "INVENTORY", "bytes": int64(31 * gib)})
	most(0)
	save(4, 1)
	if err := admit(0); !errors.Is(err, ErrStorageFull) {
		t.Errorf("one byte over: %v", err)
	}
}
