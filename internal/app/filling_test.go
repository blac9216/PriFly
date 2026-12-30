package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/blac9216/PriFly/internal/admission"
	"github.com/blac9216/PriFly/internal/attempts/attempttest"
	"github.com/blac9216/PriFly/internal/attempts/saved"
	"github.com/blac9216/PriFly/internal/attention"
	"github.com/blac9216/PriFly/internal/providerops"
	"github.com/blac9216/PriFly/internal/publication"
	"github.com/blac9216/PriFly/internal/store"
)

func TestTheOwnerHearsBeforeALimit(t *testing.T) {
	d, ctx, tid, n := attempttest.Begin(t, attention.Types()), t.Context(), attempttest.ID, 1000
	d.Port.Full.Store(true) // the owner hears of it all the same
	pad := 0                // so many bytes more are in the published database than in the local file
	items := func() (all []attention.Item) {
		if err := d.Published.Read(func(v *store.View) error {
			raw, err := v.List(ctx, "attention_item", "", "", 100)
			for _, b := range raw {
				var i attention.Item
				err = errors.Join(err, json.Unmarshal(b, &i))
				all = append(all, i)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return all
	}
	look := func() error { // each could follow a restart
		n++
		f := &Filling{Desk: &attention.Desk{Lane: d.Lane, Now: time.Now}, Actor: tid("act", 1), Read: d.Published.Read}
		if pad > 0 {
			path := filepath.Join(d.Dir, fmt.Sprint("padded", n))
			raw, err := sql.Open("sqlite", path)
			if err := errors.Join(err, d.Store.Copy(ctx, path)); err != nil {
				t.Fatal(err)
			}
			var page, pages int
			err = raw.QueryRow("SELECT page_size, page_count FROM pragma_page_size, pragma_page_count").Scan(&page, &pages)
			_, e := raw.Exec("CREATE TABLE pad (b BLOB)")
			for e == nil && pages < pad/page { // one page after another
				_, e = raw.Exec("INSERT INTO pad VALUES (zeroblob(?))", max(1, (pad/page-pages-20)*page))
				err = errors.Join(err, raw.QueryRow("SELECT page_count FROM pragma_page_count").Scan(&pages))
			}
			_, e3 := raw.Exec("DROP TABLE pad") // its pages stay
			v, e2 := store.OpenView(ctx, path)
			if err := errors.Join(err, e, e3, e2, raw.Close()); err != nil || pages != pad/page {
				t.Fatal(err, pages)
			}
			defer v.Discard()
			f.Read = func(read func(*store.View) error) error { return read(v) }
		}
		return f.Look(ctx)
	}
	is := func(when string, all, open int, says string) {
		t.Helper()
		for range 2 {
			err, got, still := look(), items(), 0
			for _, i := range got {
				if i.State == "OPEN" {
					still += int(i.Revision) // one that is raised again counts twice
				}
			}
			if err != nil || len(got) != all || still != open || open > 0 && !strings.Contains(got[0].Parts["what_happened"].Facts, says) {
				t.Errorf("%s: %v, %d open of %+v", when, err, still, got)
			}
		}
	}
	if err := look(); !errors.Is(err, store.ErrNoGrants) || len(items()) != 0 {
		t.Error("nobody knows:", err)
	}
	grant := func(id, revision int, bytes int64, retired any) {
		t.Helper()
		n++
		rec := attempttest.Fixture(t, "storage_grant", 0, tid("stg", id), map[string]any{"revision": revision, "bytes": bytes, "retired": retired})
		if a, err := d.Lane.Submit(ctx, store.Command{ID: tid("cmd", n), Type: "test.import", TypeVersion: 1, Actor: tid("act", 1), Correlation: "x", RequestDigest: strings.Repeat("a", 64)}, func(*store.View) (store.Write, error) {
			return store.Write{Records: []map[string]any{rec}, Events: []store.Event{{ID: tid("evt", n), Type: "test.saved", TypeVersion: 1, Subject: store.Ref{Kind: "storage_grant", ID: tid("stg", id), Revision: int64(revision)}}}}, nil
		}); err != nil || a.Disposition != publication.Released {
			t.Fatal(a, err)
		}
	}
	d.Port.Full.Store(false)
	grant(1, 1, 20<<30, nil)
	grant(1, 2, 20<<30, map[string]any{"by": "FINAL_SUM", "bytes": 20 << 30})
	grant(2, 1, 4<<30-1, nil)
	is("one byte below", 0, 0, "")
	grant(3, 1, 1, nil)
	d.Port.Full.Store(true)
	is("at 24 GiB", 1, 1, "24576 MiB count against the storage's limit of 40 GiB: at most 20480 MiB are stored, and 4096 MiB are granted")
	desk, by := attention.Desk{Lane: d.Lane, Now: time.Now}, attention.Author{Sender: attention.Ref{Kind: "actor", ID: tid("act", 1)}}
	for i, says := range []func(store.Command) (publication.Answer, error){ // of the one item
		func(c store.Command) (publication.Answer, error) { return desk.NotClear(ctx, c, "which limit?") },
		func(c store.Command) (publication.Answer, error) {
			return desk.Reword(ctx, c, attention.Parts{"why_it_matters": {Author: by, Text: "PriFly may store 40 GiB."}})
		},
	} {
		c := store.Command{ID: tid("cmd", 900+i), Actor: tid("act", 1), Correlation: "x", Target: &store.Ref{Kind: "attention_item", ID: items()[0].ID, Revision: int64(1 + i)}}
		if a, err := says(c); err != nil || a.Disposition != publication.Released {
			t.Error("the owner and Pilot at the limit:", a, err)
		}
	}
	d.Port.Full.Store(false)
	grant(2, 2, 4<<30-1, map[string]any{"by": "FINAL_SUM", "bytes": 0})
	is("below again", 1, 0, "")
	pad = 64<<20 - 4096
	is("one page below 64 MiB", 1, 0, "")
	pad = 64 << 20
	d.Port.Full.Store(true)
	is("at 64 MiB", 2, 1, "The published database has 64 MiB")
	pad = 0
	is("it shrank", 2, 0, "")
	short, leave := context.WithCancel(ctx)
	d.Port.Fail.Store(&leave) // the storage fails, and then the caller goes
	pad, ctx = 64<<20, short
	if err := look(); err == nil || !strings.Contains(err.Error(), "the database fills: the owner's item is OUTCOME_UNRESOLVED") {
		t.Error("nobody hears that it isn't published:", err)
	}
}

func TestWhatGoesOnAtTheStorageLimit(t *testing.T) {
	got := []string{}
	for _, types := range []map[string]publication.Type{saved.Types(), providerops.Types(), attention.Types(), admission.Types()} {
		for name, is := range types {
			if is.Control {
				got = append(got, name)
			}
		}
	}
	slices.Sort(got)
	if want := []string{saved.CancelType, saved.EndType, saved.StepType, attention.CloseType, attention.NotClearType, attention.RaiseType, attention.RewordType, providerops.StepType}; !slices.Equal(got, want) {
		t.Errorf("%q, not %q", got, want)
	}
}
